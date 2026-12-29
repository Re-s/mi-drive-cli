package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	drive "github.com/Guyuepp/xiaomi-drive-go"
	"github.com/hanwen/go-fuse/v2/fs"
)

type fakeMountAPI struct {
	mu                     sync.Mutex
	files                  map[string]drive.File
	data                   map[string][]byte
	trash                  map[string]drive.File
	next                   int
	uploads                int
	renameFail             func(string, string) bool
	uploadFail, removeFail bool
}

func newFakeMountAPI() *fakeMountAPI {
	f := &fakeMountAPI{files: map[string]drive.File{}, data: map[string][]byte{}, trash: map[string]drive.File{}, next: 10}
	f.files["0"] = *drive.Root()
	f.add("0", "existing.txt", []byte("original content"))
	return f
}

func (f *fakeMountAPI) Quota(context.Context) (*drive.Quota, error) {
	return &drive.Quota{Total: 1 << 40, Used: 1 << 20}, nil
}
func (f *fakeMountAPI) add(parent, name string, data []byte) *drive.File {
	f.next++
	id := fmt.Sprint(f.next)
	sum := sha1.Sum(data)
	file := drive.File{ID: id, ParentID: parent, Name: name, Type: drive.TypeOther, Size: int64(len(data)), SHA1: fmt.Sprintf("%x", sum), Modified: time.Unix(int64(f.next), 0)}
	f.files[id] = file
	f.data[id] = append([]byte(nil), data...)
	return &file
}
func (f *fakeMountAPI) List(ctx context.Context, dir *drive.File) ([]*drive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*drive.File
	for _, file := range f.files {
		if file.ID != "0" && file.ParentID == dir.ID {
			copy := file
			out = append(out, &copy)
		}
	}
	return out, nil
}
func (f *fakeMountAPI) Get(ctx context.Context, id string) (*drive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok {
		return nil, drive.ErrNotFound
	}
	return &file, nil
}
func (f *fakeMountAPI) Open(ctx context.Context, id string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.data[id]
	if !ok {
		return nil, drive.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
func (f *fakeMountAPI) UploadReaderAt(ctx context.Context, parent, name string, r io.ReaderAt, size int64, opts drive.UploadOptions) (*drive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads++
	if f.uploadFail {
		return nil, syscall.EIO
	}
	data, err := io.ReadAll(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	return f.add(parent, name, data), nil
}
func (f *fakeMountAPI) MakeDir(ctx context.Context, parent, name string) (*drive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file := f.add(parent, name, nil)
	file.Type = drive.TypeFolder
	f.files[file.ID] = *file
	return file, nil
}
func (f *fakeMountAPI) Rename(ctx context.Context, id, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.renameFail != nil && f.renameFail(id, name) {
		return syscall.EIO
	}
	file, ok := f.files[id]
	if !ok {
		return drive.ErrNotFound
	}
	for _, other := range f.files {
		if other.ID != id && other.ParentID == file.ParentID && strings.EqualFold(other.Name, name) {
			return drive.ErrExist
		}
	}
	file.Name = name
	f.files[id] = file
	return nil
}
func (f *fakeMountAPI) Move(ctx context.Context, items []*drive.File, parent string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, item := range items {
		file := f.files[item.ID]
		file.ParentID = parent
		f.files[item.ID] = file
	}
	return nil
}
func (f *fakeMountAPI) Remove(ctx context.Context, items []*drive.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeFail {
		return syscall.EIO
	}
	for _, item := range items {
		f.trash[item.ID] = f.files[item.ID]
		delete(f.files, item.ID)
		delete(f.data, item.ID)
	}
	return nil
}

func mountTestState(t *testing.T) (*mountState, *mountEntry, *fakeMountAPI) {
	t.Helper()
	api := newFakeMountAPI()
	m, err := newMountState(api, filepath.Join(t.TempDir(), "cache"), 1<<20, false, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	root := m.entry(drive.Root(), nil)
	t.Cleanup(m.close)
	return m, root, api
}

func TestMountWritebackAndConflict(t *testing.T) {
	for _, scenario := range []string{"success", "conflict", "upload failure", "publish failure", "empty", "cleanup failure"} {
		t.Run(scenario, func(t *testing.T) {
			m, root, api := mountTestState(t)
			e, errno := m.lookup(context.Background(), root, "existing.txt")
			if errno != 0 {
				t.Fatal(errno)
			}
			originalID := e.f.ID
			n := &mountNode{m: m, e: e}
			fh, _, errno := n.Open(context.Background(), syscall.O_RDWR|syscall.O_TRUNC)
			if errno != 0 {
				t.Fatal(errno)
			}
			h := fh.(*mountHandle)
			if scenario != "empty" {
				if _, errno = h.Write(context.Background(), []byte("new contents"), 0); errno != 0 {
					t.Fatal(errno)
				}
			}
			switch scenario {
			case "conflict":
				api.files[originalID] = drive.File{ID: originalID, ParentID: "0", Name: "existing.txt", Size: 999, Type: drive.TypeOther}
			case "upload failure":
				api.uploadFail = true
			case "publish failure":
				api.renameFail = func(id, name string) bool { return id != originalID && name == "existing.txt" }
			case "cleanup failure":
				api.removeFail = true
			}
			errno = h.Flush(context.Background())
			if scenario == "success" || scenario == "cleanup failure" {
				if errno != 0 || e.dirty || string(api.data[e.f.ID]) != "new contents" || e.f.ID == originalID {
					t.Fatal(errno, e)
				}
				if scenario == "success" {
					if _, ok := api.trash[originalID]; !ok {
						t.Fatal("old version not recycled")
					}
				}
				if errno = h.Flush(context.Background()); errno != 0 || api.uploads != 1 {
					t.Fatal("duplicate flush reuploaded", errno)
				}
			} else {
				if errno == 0 || !e.dirty {
					t.Fatal("failure reported success")
				}
				if _, err := os.Stat(e.cachePath + ".json"); err != nil {
					t.Fatal("missing recovery", err)
				}
				count := api.uploads
				_ = h.Flush(context.Background())
				if api.uploads != count {
					t.Fatal("unsafe automatic retry")
				}
				if scenario != "conflict" && string(api.data[originalID]) != "original content" {
					t.Fatal("original lost")
				}
				if scenario == "publish failure" && api.files[originalID].Name != "existing.txt" {
					t.Fatal("backup not restored")
				}
			}
			cache := e.cachePath
			h.Release(context.Background())
			if scenario == "success" {
				if _, err := os.Stat(cache); !os.IsNotExist(err) {
					t.Fatal("clean cache not removed")
				}
			}
		})
	}
}

func TestMountBudgetReadonlyAndBusy(t *testing.T) {
	m, root, _ := mountTestState(t)
	e, errno := m.lookup(context.Background(), root, "existing.txt")
	if errno != 0 {
		t.Fatal(errno)
	}
	n := &mountNode{m: m, e: e}
	m.readonly = true
	if _, _, errno = n.Open(context.Background(), syscall.O_WRONLY); errno != syscall.EROFS {
		t.Fatal(errno)
	}
	m.readonly = false
	m.limit = 1
	if _, _, errno = n.Open(context.Background(), syscall.O_RDONLY); errno != syscall.ENOSPC {
		t.Fatal(errno)
	}
	m.limit = 1 << 20
	fh, _, errno := n.Open(context.Background(), syscall.O_RDWR)
	if errno != 0 {
		t.Fatal(errno)
	}
	reader, _, errno := n.Open(context.Background(), syscall.O_RDONLY)
	if errno != 0 {
		t.Fatal(errno)
	}
	reader.(*mountHandle).Release(context.Background())
	h := fh.(*mountHandle)
	if _, errno = h.Write(context.Background(), []byte("x"), m.limit); errno != syscall.ENOSPC {
		t.Fatal(errno)
	}
	h.Release(context.Background())
	if m.used != 0 {
		t.Fatal("cache budget leaked", m.used)
	}
}

func TestMountClientRejectsEncrypted(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			bodyRequests := 0
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				if r.URL.Hostname() == "i.mi.com" {
					data := result{"id": "7", "storage": result{"downloadUrl": "https://example.invalid/private"}}
					if encrypted {
						data["encryptInfo"] = result{"marker": "private"}
					}
					return response(result{"code": 0, "data": data})
				}
				bodyRequests++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("abc"))}
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			r, err := (mountClient{c}).Open(context.Background(), "7")
			if encrypted {
				if err != syscall.EACCES || bodyRequests != 0 {
					t.Fatal(err, bodyRequests)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(r)
				r.Close()
				if err != nil || string(data) != "abc" {
					t.Fatal(err)
				}
			}
		})
	}
}

// Explicit opt-in: exercises actual Linux FUSE against the in-memory cloud API.
// No real credentials, network requests or cloud-drive changes.
func TestMountKernel(t *testing.T) {
	if os.Getenv("MI_DRIVE_FUSE_TEST") != "1" {
		t.Skip("set MI_DRIVE_FUSE_TEST=1 for offline kernel FUSE test")
	}
	m, root, api := mountTestState(t)
	point := t.TempDir()
	n := &mountNode{m: m, e: root}
	server, err := fs.Mount(point, n, mountFSOptions(false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Unmount(); err != nil {
			t.Error(err)
		}
		server.Wait()
	})
	file := filepath.Join(point, "existing.txt")
	var statfs syscall.Statfs_t
	if err = syscall.Statfs(point, &statfs); err != nil || statfs.Blocks == 0 {
		t.Fatal("statfs", err)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "original content" {
		t.Fatal(string(data), err)
	}
	if err = os.WriteFile(file, []byte("changed via kernel"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(file)
	if err != nil || string(data) != "changed via kernel" {
		t.Fatal(string(data), err)
	}
	newfile := filepath.Join(point, "new 中文.txt")
	f, err := os.OpenFile(newfile, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("new data")); err != nil {
		t.Fatal(err)
	}
	if err = f.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("X"), 1); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err = os.ReadFile(newfile); err != nil || string(data) != "nXw data" {
		t.Fatal(string(data), err)
	}
	if err = os.Rename(newfile, file); !os.IsExist(err) {
		t.Fatal("rename overwrote occupied target", err)
	}
	if err = os.Symlink(file, filepath.Join(point, "symlink")); err == nil {
		t.Fatal("symlink unexpectedly accepted")
	}
	if cp, err := exec.LookPath("cp"); err == nil {
		copyPath := filepath.Join(point, "copied.txt")
		if out, err := exec.Command(cp, file, copyPath).CombinedOutput(); err != nil {
			t.Fatalf("cp: %s %v", out, err)
		}
		if data, err = os.ReadFile(copyPath); err != nil || string(data) != "changed via kernel" {
			t.Fatal(string(data), err)
		}
		if err = os.Remove(copyPath); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(point, "folder")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(newfile, filepath.Join(dir, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(dir); err == nil {
		t.Fatal("removed nonempty directory")
	}
	if err = os.Remove(filepath.Join(dir, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(file, filepath.Join(point, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(point, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	trashCount := len(api.trash)
	api.mu.Unlock()
	if trashCount < 3 {
		t.Fatal("expected recycle-bin versions", trashCount)
	}
}

func TestMountKernelReadonlyAndFailure(t *testing.T) {
	if os.Getenv("MI_DRIVE_FUSE_TEST") != "1" {
		t.Skip("opt-in offline FUSE test")
	}
	for _, readonly := range []bool{true, false} {
		t.Run(fmt.Sprint(readonly), func(t *testing.T) {
			m, root, api := mountTestState(t)
			m.readonly = readonly
			point := t.TempDir()
			server, err := fs.Mount(point, &mountNode{m: m, e: root}, mountFSOptions(readonly))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := server.Unmount(); err != nil {
					t.Error(err)
				}
				server.Wait()
			})
			file := filepath.Join(point, "existing.txt")
			if readonly {
				if _, err = os.ReadFile(file); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(file, []byte("no"), 0600); err == nil {
					t.Fatal("read-only write accepted")
				}
				if err = os.Remove(file); err == nil {
					t.Fatal("read-only delete accepted")
				}
			} else {
				api.mu.Lock()
				api.uploadFail = true
				api.mu.Unlock()
				f, err := os.OpenFile(file, os.O_WRONLY|os.O_TRUNC, 0600)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.Write([]byte("recover me")); err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err == nil {
					t.Fatal("upload failure not propagated by close")
				}
				m.mu.Lock()
				var dirty *mountEntry
				for _, entry := range m.entries {
					if entry.dirty {
						dirty = entry
						break
					}
				}
				if dirty == nil {
					m.mu.Unlock()
					t.Fatal("missing dirty entry")
				}
				data, err := os.ReadFile(dirty.cachePath)
				_, journalErr := os.Stat(dirty.cachePath + ".json")
				m.mu.Unlock()
				if err != nil || journalErr != nil || string(data) != "recover me" {
					t.Fatal(string(data), err, journalErr)
				}
			}
		})
	}
}

var _ fs.NodeLookuper = (*mountNode)(nil)
var _ fs.NodeSetattrer = (*mountNode)(nil)
var _ fs.NodeRenamer = (*mountNode)(nil)
var _ fs.FileFlusher = (*mountHandle)(nil)
var _ fs.FileFsyncer = (*mountHandle)(nil)

func TestMountOptions(t *testing.T) {
	for _, a := range [][]string{{"mount", "/", "/mnt/test", "--read-only"}, {"mount", "/", "/mnt/test", "--cache-max-size", "1024"}} {
		if _, _, err := parse(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := parse([]string{"ls", "--read-only"}); err == nil {
		t.Fatal("mount flag accepted for ls")
	}
	if _, err := safeMountpoint(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	bad := t.TempDir()
	os.WriteFile(filepath.Join(bad, "existing"), nil, 0600)
	if _, err := safeMountpoint(bad); err != syscall.ENOTEMPTY {
		t.Fatal(err)
	}
}
