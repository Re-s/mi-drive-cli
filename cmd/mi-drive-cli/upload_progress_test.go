package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadTotals(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"a": "abc", "nested/b": "12345"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	n, total, sizes, err := uploadTotals(context.Background(), []string{dir, filepath.Join(dir, "a")})
	if err != nil || n != 3 || total != 11 || len(sizes) != 2 {
		t.Fatalf("%d %d %v %v", n, total, sizes, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := uploadTotals(ctx, []string{dir}); err != context.Canceled {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := uploadTotals(context.Background(), []string{dir}); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestUploadBatchProgress(t *testing.T) {
	var out bytes.Buffer
	b := newUploadBatchProgress(2, 10, map[string]int64{"a": 4, "b": 6}, options{json: true})
	b.p.out = &out
	update, complete, err := b.beginFile("a", "a", 4)
	if err != nil {
		t.Fatal(err)
	}
	update(3)
	update(1)
	update(100)
	if b.p.current != 4 || b.done != 0 {
		t.Fatal("retry counted twice or unverified file completed")
	}
	complete()
	update, complete, err = b.beginFile("b", "b", 6)
	if err != nil {
		t.Fatal(err)
	}
	update(2)
	if b.p.current != 6 || b.done != 1 || !strings.Contains(b.p.label, "1/2") {
		t.Fatal(b.p)
	}
	update(6)
	complete()
	b.p.Finish(true)
	if !strings.Contains(out.String(), "2/2") || !strings.Contains(out.String(), "100.0%") || !strings.Contains(out.String(), "完成（已校验）") {
		t.Fatal(out.String())
	}
}

func TestUploadBatchFailureAndJSON(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		var out bytes.Buffer
		b := newUploadBatchProgress(2, 10, map[string]int64{"a": 4}, options{json: true})
		if !jsonMode {
			b.p.out = &out
		}
		if _, _, err := b.beginFile("a", "a", 5); err == nil {
			t.Fatal("accepted changed size")
		}
		if _, _, err := b.beginFile("new", "new", 4); err == nil {
			t.Fatal("accepted added file")
		}
		update, _, err := b.beginFile("a", "a", 4)
		if err != nil {
			t.Fatal(err)
		}
		update(2)
		b.p.Finish(false)
		if jsonMode && out.Len() != 0 {
			t.Fatal(out.String())
		}
		if !jsonMode && (!strings.Contains(out.String(), "失败或已取消") || strings.Contains(out.String(), "100.0%")) {
			t.Fatal(out.String())
		}
	}
}
