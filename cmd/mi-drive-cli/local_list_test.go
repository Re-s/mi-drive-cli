package main

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalList(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", ".hidden"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("missing-target", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	logger := log.New(io.Discard, "", 0)
	rows, err := execute(context.Background(), options{dir: filepath.Join(dir, "no-auth")}, []string{"lls", dir}, logger)
	if err != nil || len(rows) != 2 || rows[0]["name"] != "a.txt" || rows[0]["size"] != int64(4) || rows[1]["type"] != "symlink" || rows[1]["target"] != "missing-target" {
		t.Fatal(rows, err)
	}
	rows, err = localList(context.Background(), dir, true)
	if err != nil || len(rows) != 3 || rows[0]["name"] != ".hidden" {
		t.Fatal(rows, err)
	}
	rows, err = localList(context.Background(), filepath.Join(dir, "a.txt"), false)
	if err != nil || len(rows) != 1 || rows[0]["type"] != "file" {
		t.Fatal(rows, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := localList(ctx, dir, false); err != context.Canceled {
		t.Fatal(err)
	}
}
