package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	drive "github.com/Guyuepp/xiaomi-drive-go"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type mountNode struct {
	fs.Inode
	m *mountState
	e *mountEntry
}
type mountHandle struct {
	n                                   *mountNode
	write, appendMode, released, active bool
}

func (n *mountNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	quota, err := n.m.api.Quota(ctx)
	if err != nil {
		return mountErr(err)
	}
	if quota.Total < 0 || quota.Used < 0 {
		return syscall.EIO
	}
	out.Bsize = 4096
	out.Frsize = 4096
	out.NameLen = 255
	out.Blocks = uint64(quota.Total) / 4096
	out.Bfree = uint64(quota.Free()) / 4096
	out.Bavail = out.Bfree
	return 0
}

func (n *mountNode) attr(out *fuse.Attr) {
	e := n.e
	out.Mode = mountFileMode(e, n.m.readonly)
	out.Owner = fuse.Owner{Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid())}
	out.Nlink = 1
	if e.f.IsDir() {
		out.Nlink = 2
	} else if e.f.Size > 0 {
		out.Size = uint64(e.f.Size)
	}
	if e.disk != nil {
		if st, err := e.disk.Stat(); err == nil {
			out.Size = uint64(st.Size())
		}
	}
	t := mountModTime(e)
	if !t.IsZero() {
		out.Mtime = uint64(t.Unix())
		out.Mtimensec = uint32(t.Nanosecond())
		out.Ctime = out.Mtime
		out.Atime = out.Mtime
	}
	out.Blksize = 4096
	out.Blocks = (out.Size + 511) / 512
}

func (n *mountNode) inode(ctx context.Context, e *mountEntry, out *fuse.EntryOut) *fs.Inode {
	child := &mountNode{m: n.m, e: e}
	child.attr(&out.Attr)
	return n.NewInode(ctx, child, fs.StableAttr{Mode: mountFileMode(e, n.m.readonly) & syscall.S_IFMT, Ino: e.ino})
}

func (n *mountNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	e, errno := n.m.lookup(ctx, n.e, name)
	if errno != 0 {
		return nil, errno
	}
	return n.inode(ctx, e, out), 0
}

func (n *mountNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	entries, errno := n.m.list(ctx, n.e)
	if errno != 0 {
		return nil, errno
	}
	items := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, fuse.DirEntry{Name: e.f.Name, Mode: mountFileMode(e, n.m.readonly) & syscall.S_IFMT, Ino: e.ino})
	}
	return fs.NewListDirStream(items), 0
}

func (n *mountNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	if n.e.deleted {
		return syscall.ENOENT
	}
	n.attr(&out.Attr)
	return 0
}

func (n *mountNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	if n.e.f.IsDir() {
		return nil, 0, syscall.EISDIR
	}
	write := flags&syscall.O_ACCMODE != syscall.O_RDONLY
	if (write || flags&syscall.O_TRUNC != 0) && n.m.readonly {
		return nil, 0, syscall.EROFS
	}
	if n.e.failed != 0 {
		return nil, 0, n.e.failed
	}
	if errno := n.m.prepare(ctx, n.e, write && flags&syscall.O_TRUNC != 0); errno != 0 {
		return nil, 0, errno
	}
	if write && flags&syscall.O_TRUNC != 0 {
		if errno := n.m.resize(ctx, n.e, 0); errno != 0 {
			return nil, 0, errno
		}
	}
	n.e.opens++
	n.e.active++
	return &mountHandle{n: n, write: write, appendMode: flags&syscall.O_APPEND != 0, active: true}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *mountNode) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	if n.m.readonly {
		return nil, nil, 0, syscall.EROFS
	}
	if drive.ValidateName(name) != nil {
		return nil, nil, 0, syscall.EINVAL
	}
	if _, errno := n.m.lookup(ctx, n.e, name); errno != syscall.ENOENT {
		if errno == 0 {
			errno = syscall.EEXIST
		}
		return nil, nil, 0, errno
	}
	e := n.m.entry(&drive.File{Name: name, ParentID: n.e.f.ID, Type: drive.TypeOther}, n.e)
	e.created = true
	if errno := n.m.prepare(ctx, e, true); errno != 0 {
		return nil, nil, 0, errno
	}
	if errno := n.m.markDirty(e); errno != 0 {
		n.m.discardClean(e)
		return nil, nil, 0, errno
	}
	n.e.children[name] = e
	e.opens = 1
	e.active = 1
	inode := n.inode(ctx, e, out)
	child := inode.Operations().(*mountNode)
	return inode, &mountHandle{n: child, write: true, appendMode: flags&syscall.O_APPEND != 0, active: true}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *mountNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	if n.m.readonly {
		return syscall.EROFS
	}
	if size, ok := in.GetSize(); ok {
		if n.e.f.IsDir() {
			return syscall.EISDIR
		}
		if size > uint64(n.m.limit) {
			return syscall.ENOSPC
		}
		if errno := n.m.resize(ctx, n.e, int64(size)); errno != 0 {
			return errno
		}
		// Linux may send truncate(0) before Open(O_TRUNC), with no handle.
		// Keep this transient empty version locally until data is written.
		if f == nil && size > 0 {
			if errno := n.m.commit(ctx, n.e); errno != 0 {
				return errno
			}
			if n.e.opens == 0 {
				n.m.discardClean(n.e)
			}
		}
	} else {
		return syscall.EOPNOTSUPP
	}
	n.attr(&out.Attr)
	return 0
}

func (h *mountHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	m, e := h.n.m, h.n.e
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.released || off < 0 {
		return nil, syscall.EBADF
	}
	if !h.active {
		h.active = true
		e.active++
	}
	n, err := e.disk.ReadAt(dest, off)
	if err != nil && err != io.EOF {
		return nil, mountErr(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *mountHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	m, e := h.n.m, h.n.e
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.released || !h.write {
		return 0, syscall.EBADF
	}
	if !h.active {
		h.active = true
		e.active++
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	st, err := e.disk.Stat()
	if err != nil {
		return 0, mountErr(err)
	}
	if h.appendMode {
		off = st.Size()
	}
	if off > m.limit || int64(len(data)) > m.limit-off {
		return 0, syscall.ENOSPC
	}
	if errno := m.capacity(off + int64(len(data)) - st.Size()); errno != 0 {
		return 0, errno
	}
	if errno := m.markDirty(e); errno != 0 {
		return 0, errno
	}
	n, err := e.disk.WriteAt(data, off)
	if after, statErr := e.disk.Stat(); statErr == nil {
		m.used += after.Size() - st.Size()
	}
	return uint32(n), mountErr(err)
}

func (h *mountHandle) Flush(ctx context.Context) syscall.Errno {
	m := h.n.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.released {
		return syscall.EBADF
	}
	defer func() {
		if h.active {
			h.active = false
			h.n.e.active--
		}
	}()
	if !h.write {
		return 0
	}
	return m.commit(ctx, h.n.e)
}
func (h *mountHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	m := h.n.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.released {
		return syscall.EBADF
	}
	if !h.write {
		return 0
	}
	return m.commit(ctx, h.n.e)
}

func (h *mountHandle) Release(ctx context.Context) syscall.Errno {
	m, e := h.n.m, h.n.e
	m.mu.Lock()
	defer m.mu.Unlock()
	if !h.released {
		h.released = true
		e.opens--
		if h.active {
			h.active = false
			e.active--
		}
		if e.opens == 0 {
			m.discardClean(e)
		}
	}
	return 0
}

func (n *mountNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	if n.m.readonly {
		return nil, syscall.EROFS
	}
	if drive.ValidateName(name) != nil {
		return nil, syscall.EINVAL
	}
	if _, errno := n.m.lookup(ctx, n.e, name); errno != syscall.ENOENT {
		if errno == 0 {
			errno = syscall.EEXIST
		}
		return nil, errno
	}
	f, err := n.m.api.MakeDir(ctx, n.e.f.ID, name)
	if err != nil {
		return nil, mountErr(err)
	}
	if !f.IsDir() || f.Name != name || f.ID == "" {
		return nil, syscall.EIO
	}
	e := n.m.entry(f, n.e)
	n.e.children[name] = e
	return n.inode(ctx, e, out), 0
}

func (n *mountNode) remove(ctx context.Context, name string, directory bool) syscall.Errno {
	m := n.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readonly {
		return syscall.EROFS
	}
	e, errno := m.lookup(ctx, n.e, name)
	if errno != 0 {
		return errno
	}
	if e.f.IsDir() != directory {
		if directory {
			return syscall.ENOTDIR
		}
		return syscall.EISDIR
	}
	if mountBusy(e) {
		return syscall.EBUSY
	}
	if directory {
		items, errno := m.list(ctx, e)
		if errno != 0 {
			return errno
		}
		if len(items) > 0 {
			return syscall.ENOTEMPTY
		}
	}
	if err := m.api.Remove(ctx, []*drive.File{&e.f}); err != nil {
		return mountErr(err)
	}
	e.deleted = true
	delete(n.e.children, e.f.Name)
	return 0
}
func (n *mountNode) Unlink(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, false)
}
func (n *mountNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, true)
}

// The service has no atomic rename-and-replace API. Refuse an occupied target
// rather than silently delete it. Normal file-content overwrites use the staged
// transaction in commit instead. Cross-directory renames use a unique staging
// name to avoid the service's automatic name-clash renaming.
func (n *mountNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	m := n.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readonly {
		return syscall.EROFS
	}
	if flags & ^uint32(1) != 0 {
		return syscall.EOPNOTSUPP
	} // RENAME_NOREPLACE only
	dst, ok := newParent.(*mountNode)
	if !ok || dst.m != m {
		return syscall.EXDEV
	}
	if drive.ValidateName(newName) != nil {
		return syscall.EINVAL
	}
	e, errno := m.lookup(ctx, n.e, name)
	if errno != 0 {
		return errno
	}
	if n.e == dst.e && name == newName {
		return 0
	}
	if mountBusy(e) {
		return syscall.EBUSY
	}
	for p := dst.e; p != nil; p = p.parent {
		if p == e {
			return syscall.EINVAL
		}
	}
	if _, errno := m.lookup(ctx, dst.e, newName); errno != syscall.ENOENT {
		if errno == 0 {
			errno = syscall.EEXIST
		}
		return errno
	}
	journal := filepath.Join(m.cache, "rename-"+mountToken()+".json")
	if err := writeMountJSON(journal, result{"source": e.f, "destination_parent": dst.e.f, "destination_name": newName}); err != nil {
		return mountErr(err)
	}
	if n.e == dst.e {
		if err := m.api.Rename(ctx, e.f.ID, newName); err != nil {
			return mountErr(err)
		}
	} else {
		stageName := ".mi-drive-move-" + mountToken()
		if err := m.api.Rename(ctx, e.f.ID, stageName); err != nil {
			return mountErr(err)
		}
		if err := m.api.Move(ctx, []*drive.File{&e.f}, dst.e.f.ID); err != nil {
			_ = m.api.Rename(ctx, e.f.ID, name)
			return mountErr(err)
		}
		if err := m.api.Rename(ctx, e.f.ID, newName); err != nil {
			if m.api.Move(ctx, []*drive.File{&e.f}, n.e.f.ID) == nil {
				_ = m.api.Rename(ctx, e.f.ID, name)
			}
			return mountErr(err)
		}
	}
	// Verify by listing (the file-detail endpoint does not support directories).
	files, err := m.api.List(ctx, &dst.e.f)
	if err != nil {
		return mountErr(err)
	}
	var actual *drive.File
	for _, f := range files {
		if f.ID == e.f.ID && f.Name == newName {
			actual = f
			break
		}
	}
	if actual == nil {
		return syscall.EIO
	}
	delete(n.e.children, e.f.Name)
	e.parent = dst.e
	e.f = *actual
	dst.e.children[newName] = e
	_ = os.Remove(journal)
	return 0
}

func safeMountpoint(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(abs, "\n\x00") {
		return "", syscall.EINVAL
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", syscall.ENOTDIR
	}
	items, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	if len(items) != 0 {
		return "", syscall.ENOTEMPTY
	}
	return abs, nil
}
