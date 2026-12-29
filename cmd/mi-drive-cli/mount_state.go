package main

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

// All state and remote namespace mutations are serialized. This deliberately
// favors conservative, recoverable behavior over throughput in this first RW FS.
type mountState struct {
	mu          sync.Mutex
	api         mountAPI
	cache       string
	source      string
	limit, used int64
	readonly    bool
	log         *log.Logger
	entries     []*mountEntry
	nextIno     uint64
}

type mountEntry struct {
	f                       drive.File // baseline version; never changed by local writes
	parent                  *mountEntry
	children                map[string]*mountEntry
	ino                     uint64
	disk                    *os.File
	cachePath               string
	dirty, created, deleted bool
	opens, active           int
	failed                  syscall.Errno
	stage, backup           *drive.File
}

func mountErr(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}
	switch {
	case errors.Is(err, drive.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return syscall.ENOENT
	case errors.Is(err, drive.ErrExist), errors.Is(err, os.ErrExist):
		return syscall.EEXIST
	case errors.Is(err, drive.ErrUnauthorized), errors.Is(err, os.ErrPermission):
		return syscall.EACCES
	case errors.Is(err, context.Canceled):
		return syscall.EINTR
	case errors.Is(err, context.DeadlineExceeded):
		return syscall.ETIMEDOUT
	case errors.Is(err, drive.ErrEmptyFile):
		return syscall.EOPNOTSUPP
	}
	return syscall.EIO
}

func mountToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("random source unavailable")
	}
	return hex.EncodeToString(b[:])
}

func (m *mountState) entry(f *drive.File, parent *mountEntry) *mountEntry {
	m.nextIno++
	e := &mountEntry{f: *f, parent: parent, ino: m.nextIno, children: map[string]*mountEntry{}}
	m.entries = append(m.entries, e)
	return e
}

func mountPath(e *mountEntry) string {
	if e.parent == nil {
		return "/"
	}
	return path.Join(mountPath(e.parent), e.f.Name)
}

func sameMountVersion(a, b *drive.File) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Size == b.Size && strings.EqualFold(a.SHA1, b.SHA1) && a.Modified.Equal(b.Modified)
}

func (m *mountState) list(ctx context.Context, e *mountEntry) ([]*mountEntry, syscall.Errno) {
	if e.deleted {
		return nil, syscall.ENOENT
	}
	if !e.f.IsDir() {
		return nil, syscall.ENOTDIR
	}
	files, err := m.api.List(ctx, &e.f)
	if err != nil {
		return nil, mountErr(err)
	}
	seen := map[string]bool{}
	folded := map[string]bool{}
	for _, f := range files {
		if f.ID == "" || drive.ValidateName(f.Name) != nil || strings.ContainsAny(f.Name, "/\x00") {
			return nil, syscall.EIO
		}
		fold := strings.ToLower(f.Name)
		if folded[fold] {
			return nil, syscall.EIO
		}
		folded[fold] = true
		seen[f.Name] = true
		old := e.children[f.Name]
		if old != nil && (old.dirty || old.created || old.opens > 0) {
			continue
		}
		if old == nil || old.f.ID != f.ID {
			e.children[f.Name] = m.entry(f, e)
		} else {
			old.f = *f
		}
	}
	for name, child := range e.children {
		if !seen[name] && !child.created && !child.dirty {
			delete(e.children, name)
		}
	}
	out := make([]*mountEntry, 0, len(e.children))
	for _, child := range e.children {
		if !child.deleted {
			out = append(out, child)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].f.Name < out[j].f.Name })
	return out, 0
}

func (m *mountState) lookup(ctx context.Context, parent *mountEntry, name string) (*mountEntry, syscall.Errno) {
	items, errno := m.list(ctx, parent)
	if errno != 0 {
		return nil, errno
	}
	for _, e := range items {
		if strings.EqualFold(e.f.Name, name) {
			return e, 0
		}
	}
	return nil, syscall.ENOENT
}

// Recovery descriptions contain only file metadata and local paths, never URLs
// or credentials. Replace atomically and fsync before changing cloud objects.
func writeMountJSON(file string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".journal-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), file); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (m *mountState) journal(e *mountEntry) error {
	return writeMountJSON(e.cachePath+".json", result{
		"mount_relative_path": mountPath(e), "mount_source": m.source, "remote_parent_id": e.parent.f.ID, "cache_file": e.cachePath, "original": e.f,
		"created": e.created, "staged": e.stage, "backup": e.backup, "error_errno": int(e.failed),
		"warning": "No automatic replay. Inspect remote IDs before manual recovery.",
	})
}

func (m *mountState) capacity(extra int64) syscall.Errno {
	if extra <= 0 {
		return 0
	}
	if extra > m.limit-m.used {
		return syscall.ENOSPC
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(m.cache, &st); err != nil {
		return mountErr(err)
	}
	if uint64(extra)+(64<<20) > st.Bavail*uint64(st.Bsize) {
		return syscall.ENOSPC
	}
	return 0
}

func (m *mountState) prepare(ctx context.Context, e *mountEntry, truncate bool) syscall.Errno {
	if e.deleted {
		return syscall.ENOENT
	}
	if e.disk != nil {
		return 0
	}
	if !e.created {
		f, err := m.api.Get(ctx, e.f.ID)
		if err != nil {
			return mountErr(err)
		}
		if !sameMountVersion(&e.f, f) {
			return syscall.ESTALE
		}
	}
	size := e.f.Size
	if truncate {
		size = 0
	}
	if errno := m.capacity(size); errno != 0 {
		return errno
	}
	f, err := os.CreateTemp(m.cache, "data-")
	if err != nil {
		return mountErr(err)
	}
	good := false
	defer func() {
		if !good {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if !e.created && !truncate {
		reader, err := m.api.Open(ctx, e.f.ID)
		if err != nil {
			return mountErr(err)
		}
		h := sha1.New()
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(reader, e.f.Size+1))
		ce := reader.Close()
		if err != nil {
			return mountErr(err)
		}
		if ce != nil {
			return mountErr(ce)
		}
		if n != e.f.Size || (e.f.SHA1 != "" && !strings.EqualFold(e.f.SHA1, hex.EncodeToString(h.Sum(nil)))) {
			return syscall.EIO
		}
	}
	e.disk, e.cachePath = f, f.Name()
	m.used += size
	good = true
	return 0
}

func (m *mountState) markDirty(e *mountEntry) syscall.Errno {
	if m.readonly {
		return syscall.EROFS
	}
	if e.failed != 0 {
		return e.failed
	}
	if e.dirty {
		return 0
	}
	if err := m.journal(e); err != nil {
		return mountErr(err)
	}
	e.dirty = true
	return 0
}

func (m *mountState) resize(ctx context.Context, e *mountEntry, size int64) syscall.Errno {
	if size < 0 {
		return syscall.EINVAL
	}
	if m.readonly {
		return syscall.EROFS
	}
	if errno := m.prepare(ctx, e, size == 0); errno != 0 {
		return errno
	}
	st, err := e.disk.Stat()
	if err != nil {
		return mountErr(err)
	}
	if errno := m.capacity(size - st.Size()); errno != 0 {
		return errno
	}
	if errno := m.markDirty(e); errno != 0 {
		return errno
	}
	if err = e.disk.Truncate(size); err != nil {
		return mountErr(err)
	}
	m.used += size - st.Size()
	return 0
}

func (m *mountState) checkTarget(ctx context.Context, e *mountEntry) syscall.Errno {
	files, err := m.api.List(ctx, &e.parent.f)
	if err != nil {
		return mountErr(err)
	}
	var match *drive.File
	for _, f := range files {
		if strings.EqualFold(f.Name, e.f.Name) {
			if match != nil {
				return syscall.ESTALE
			}
			match = f
		}
	}
	if e.created {
		if match != nil {
			return syscall.EEXIST
		}
		return 0
	}
	if match == nil || !sameMountVersion(&e.f, match) {
		return syscall.ESTALE
	}
	// Check encryption even when a cached file was opened with O_TRUNC.
	f, err := m.api.Get(ctx, e.f.ID)
	if err != nil {
		return mountErr(err)
	}
	if !sameMountVersion(&e.f, f) {
		return syscall.ESTALE
	}
	return 0
}

func (m *mountState) commit(ctx context.Context, e *mountEntry) (errno syscall.Errno) {
	if !e.dirty {
		return 0
	}
	if e.failed != 0 {
		return e.failed
	}
	defer func() {
		if errno != 0 {
			e.failed = errno
			_ = e.disk.Sync()
			_ = m.journal(e)
			m.log.Printf("挂载写回失败 errno=%d；本地内容及恢复记录保留在 %s", errno, m.cache)
		}
	}()
	if err := e.disk.Sync(); err != nil {
		return mountErr(err)
	}
	st, err := e.disk.Stat()
	if err != nil {
		return mountErr(err)
	}
	if st.Size() == 0 {
		return syscall.EOPNOTSUPP
	}
	if errno = m.checkTarget(ctx, e); errno != 0 {
		return errno
	}
	stageName := ".mi-drive-stage-" + mountToken()
	e.stage = &drive.File{Name: stageName, ParentID: e.parent.f.ID}
	if err = m.journal(e); err != nil {
		return mountErr(err)
	}
	staged, err := m.api.UploadReaderAt(ctx, e.parent.f.ID, stageName, e.disk, st.Size(), drive.UploadOptions{})
	if err != nil {
		return mountErr(err)
	}
	e.stage = staged
	if err = m.journal(e); err != nil {
		return mountErr(err)
	}
	h := sha1.New()
	if _, err = io.Copy(h, io.NewSectionReader(e.disk, 0, st.Size())); err != nil {
		return mountErr(err)
	}
	if staged.ID == "" || staged.Name != stageName || staged.ParentID != e.parent.f.ID || staged.Size != st.Size() || !strings.EqualFold(staged.SHA1, fmt.Sprintf("%x", h.Sum(nil))) {
		return syscall.EIO
	}
	if errno = m.checkTarget(ctx, e); errno != 0 {
		return errno
	}
	if !e.created {
		backup := e.f
		backup.Name = ".mi-drive-backup-" + mountToken()
		e.backup = &backup
		if err = m.journal(e); err != nil {
			return mountErr(err)
		}
		if err = m.api.Rename(ctx, e.f.ID, backup.Name); err != nil {
			return mountErr(err)
		}
	}
	if err = m.api.Rename(ctx, staged.ID, e.f.Name); err != nil {
		if e.backup != nil {
			_ = m.api.Rename(ctx, e.backup.ID, e.f.Name)
		}
		return mountErr(err)
	}
	published, err := m.api.Get(ctx, staged.ID)
	if err != nil {
		return mountErr(err)
	}
	if published.Name != e.f.Name || published.ParentID != e.parent.f.ID || published.Size != st.Size() || !strings.EqualFold(published.SHA1, staged.SHA1) {
		return syscall.EIO
	}
	if e.backup != nil {
		if err = m.api.Remove(ctx, []*drive.File{e.backup}); err != nil {
			// The new content is published. Do not turn a cleanup failure into
			// a second upload; keep an explicit record of the old cloud copy.
			_ = writeMountJSON(filepath.Join(m.cache, "retained-"+mountToken()+".json"), result{"backup": e.backup, "published": published})
			m.log.Print("挂载替换已完成，但旧副本清理失败；请查看恢复目录")
		}
	}
	e.f = *published
	e.created = false
	e.dirty = false
	e.stage = nil
	e.backup = nil
	_ = os.Remove(e.cachePath + ".json")
	return 0
}

func (m *mountState) discardClean(e *mountEntry) {
	if e.disk == nil || e.dirty {
		return
	}
	if st, err := e.disk.Stat(); err == nil {
		m.used -= st.Size()
	}
	e.disk.Close()
	os.Remove(e.cachePath)
	e.disk = nil
	e.cachePath = ""
}

func (m *mountState) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.disk == nil {
			continue
		}
		if e.dirty {
			e.disk.Sync()
			_ = m.journal(e)
			e.disk.Close()
		} else {
			m.discardClean(e)
		}
	}
	// Only remove an empty session directory; never recursively erase recovery.
	if err := os.Remove(m.cache); err != nil {
		m.log.Printf("挂载恢复文件保留在 %s", m.cache)
	}
}

func mountBusy(e *mountEntry) bool {
	if e.active > 0 || e.dirty {
		return true
	}
	for _, child := range e.children {
		if mountBusy(child) {
			return true
		}
	}
	return false
}

func mountFileMode(e *mountEntry, readonly bool) uint32 {
	if e.f.IsDir() {
		if readonly {
			return syscall.S_IFDIR | 0500
		}
		return syscall.S_IFDIR | 0700
	}
	if readonly {
		return syscall.S_IFREG | 0400
	}
	return syscall.S_IFREG | 0600
}

func mountModTime(e *mountEntry) time.Time {
	if e.disk != nil {
		if st, err := e.disk.Stat(); err == nil {
			return st.ModTime()
		}
	}
	return e.f.Modified
}
