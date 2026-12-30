package main

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestParallelRecursiveUpload(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("test")
	for _, name := range []string{"a", "nested/b"} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var creates atomic.Int32
	use(t, mockHTTP(func(r *http.Request) *http.Response {
		var data result
		switch endpoint(r.URL.Path) {
		case "folders/create":
			id := creates.Add(1)
			data = result{"id": fmt.Sprint(100 + id), "name": r.FormValue("name"), "type": "folder", "parentId": r.FormValue("parentId")}
		case "files/create":
			var meta struct {
				FileName string `json:"fileName"`
				ParentID string `json:"parentId"`
			}
			if err := json.Unmarshal([]byte(r.FormValue("data")), &meta); err != nil {
				t.Error(err)
			}
			id := "201"
			wantParent := "101"
			if meta.FileName == "b" {
				id = "202"
				wantParent = "102"
			}
			if meta.ParentID != wantParent {
				t.Errorf("parent=%s want=%s", meta.ParentID, wantParent)
			}
			data = result{"exists": true, "id": id}
		default:
			id := "201"
			parent := "101"
			name := "a"
			if r.URL.Path == "/drive/v2/user/files/202" {
				id = "202"
				parent = "102"
				name = "b"
			} else if r.URL.Path != "/drive/v2/user/files/201" {
				t.Errorf("unexpected request %s", r.URL.Path)
			}
			data = result{"id": id, "parentId": parent, "name": name, "size": len(content), "sha1": fmt.Sprintf("%x", sha1.Sum(content))}
		}
		return response(result{"code": 0, "data": data})
	}))
	c := drive.NewClient(drive.WithStore(store{offline: true}))
	defer c.Close()
	b := app{ctx: context.Background(), c: c, o: options{recursive: true, uploadWorkers: 2, to: "/", json: true}, l: log.New(io.Discard, "", 0)}
	if err := b.transfer("upload", []string{dir}); err != nil {
		t.Fatal(err)
	}
	if len(b.rows) != 4 || creates.Load() != 2 {
		t.Fatal(b.rows, creates.Load())
	}
}

func TestUploadJobsLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	jobs := make([]uploadJob, 20)
	for i := range jobs {
		jobs[i].index = i
	}
	var active, maximum, completed atomic.Int32
	started := make(chan struct{}, 3)
	gate := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- runUploadJobs(ctx, jobs, 3, func(ctx context.Context, job uploadJob) error {
			n := active.Add(1)
			defer active.Add(-1)
			for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
			}
			if job.index < 3 {
				started <- struct{}{}
			}
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
			completed.Add(1)
			return nil
		})
	}()
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("workers did not start concurrently")
		}
	}
	close(gate)
	if err := <-finished; err != nil || maximum.Load() != 3 || completed.Load() != 20 || active.Load() != 0 {
		t.Fatal(err, maximum.Load(), completed.Load(), active.Load())
	}
}

func TestUploadJobsCancelOnFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := errors.New("upload rejected")
	jobs := make([]uploadJob, 10)
	for i := range jobs {
		jobs[i].index = i
	}
	secondStarted := make(chan struct{})
	var started, stopped atomic.Int32
	err := runUploadJobs(ctx, jobs, 2, func(ctx context.Context, job uploadJob) error {
		started.Add(1)
		defer stopped.Add(1)
		if job.index == 0 {
			select {
			case <-secondStarted:
				return want
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		close(secondStarted)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != want || started.Load() != 2 || stopped.Load() != 2 {
		t.Fatal(err, started.Load(), stopped.Load())
	}
}

func TestConcurrentUploadProgress(t *testing.T) {
	const files = 8
	sizes := map[string]int64{}
	for i := 0; i < files; i++ {
		sizes[fmt.Sprint(i)] = 100
	}
	b := newUploadBatchProgress(files, files*100, sizes, options{json: true})
	var wg sync.WaitGroup
	for name := range sizes {
		update, complete, err := b.beginFile(name, name, 100)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := int64(1); n <= 100; n++ {
				update(n)
				update(n - 1)
			}
			complete()
			complete()
			update(100)
		}()
	}
	wg.Wait()
	if b.p.current != 800 || b.bytes != 800 || b.done != 8 || len(b.active) != 0 {
		t.Fatal(b)
	}
}

func TestUploadJobsFlags(t *testing.T) {
	for _, flag := range []string{"-j", "--jobs"} {
		o, a, err := parse([]string{"upload", flag, "4", "a", "b"})
		if err != nil || o.uploadWorkers != 4 || len(a) != 3 {
			t.Fatal(o, a, err)
		}
		for _, n := range []string{"0", "-1", "9", "x"} {
			if _, _, err := parse([]string{"upload", flag, n, "a"}); err == nil {
				t.Fatal("accepted jobs", n)
			}
		}
	}
	if _, _, err := parse([]string{"download", "-j", "2", "a"}); err == nil {
		t.Fatal("accepted download jobs")
	}
}
