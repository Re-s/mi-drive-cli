package main

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUploadPaths(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "中文 文件.txt", "other.jpg", "literal[1].jpg", ".hidden.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		args []string
		o    options
		want []string
		err  string
	}{
		{name: "multiple", args: []string{"b.txt", "a.txt"}, want: []string{"b.txt", "a.txt"}},
		{name: "patterns and dedup", args: []string{"?.txt", "a.txt", "other.jpg"}, want: []string{"a.txt", "b.txt", "other.jpg"}},
		{name: "unicode and spaces", args: []string{"中文*.txt"}, want: []string{"中文 文件.txt"}},
		{name: "character class", args: []string{"[ab].txt"}, want: []string{"a.txt", "b.txt"}},
		{name: "literal precedence", args: []string{"literal[1].jpg"}, want: []string{"literal[1].jpg"}},
		{name: "hidden explicitly", args: []string{".hidden*"}, want: []string{".hidden.txt"}},
		{name: "no matches", args: []string{"a.txt", "missing*.txt"}, err: "未匹配"},
		{name: "bad pattern", args: []string{"["}, err: "无效"},
		{name: "recursive glob", args: []string{"**/*.txt"}, err: "不支持 **"},
		{name: "directory needs recursive", args: []string{"su*"}, err: "需要 -r"},
		{name: "directory recursive", args: []string{"su*"}, o: options{recursive: true}, want: []string{"sub"}},
		{name: "rename many", args: []string{"?.txt"}, o: options{name: "new.txt"}, err: "--name"},
		{name: "rename one", args: []string{"other.*"}, o: options{name: "new.jpg"}, want: []string{"other.jpg"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string(nil), tt.args...)
			for i := range args {
				args[i] = localShellPath(dir, args[i])
			}
			got, err := uploadPaths(context.Background(), args, tt.o)
			if tt.err != "" {
				if err != nil && !strings.Contains(explain(err).Message, tt.err) {
					t.Fatalf("specific preflight error hidden from user: %v => %s", err, explain(err).Message)
				}
				if err == nil || !strings.Contains(err.Error(), tt.err) || len(got) != 0 {
					t.Fatalf("got %v, %v; want error %s", got, err, tt.err)
				}
				return
			}
			want := append([]string(nil), tt.want...)
			for i := range want {
				want[i] = filepath.Join(dir, want[i])
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestUploadPathsPreflight(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(empty, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{empty, link} {
		if _, err := uploadPaths(context.Background(), []string{name}, options{}); err == nil {
			t.Fatal("accepted empty file or symlink", name)
		}
	}
	_, err := execute(context.Background(), options{dir: dir}, []string{"upload", filepath.Join(dir, "missing*.txt")}, log.New(io.Discard, "", 0))
	if err == nil || !strings.Contains(err.Error(), "未匹配") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := uploadPaths(ctx, []string{empty}, options{}); err != context.Canceled {
		t.Fatal(err)
	}
}
