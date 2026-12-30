package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestShellCompletion(t *testing.T) {
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "本地 file.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(local, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	var listed string
	c := shellCompleter{ctx: context.Background(), cwd: "/docs", local: local, list: func(folder string) ([]result, error) {
		listed = folder
		return []result{{"name": "工作 文档", "type": "folder"}, {"name": "file one.txt", "type": "doc"}, {"name": "it's.txt", "type": "doc"}}, nil
	}}
	for _, tt := range []struct {
		line   string
		want   []string
		folder string
	}{
		{"upl", []string{"oad "}, ""},
		{"upload --rec", []string{"ursive "}, ""},
		{"cd 工", []string{"作\\ 文档/"}, "/docs"},
		{"tree 工", []string{"作\\ 文档/"}, "/docs"},
		{"quota 工", []string{"作\\ 文档/"}, "/docs"},
		{"quota fi", nil, "/docs"},
		{"tree -L 2 工", []string{"作\\ 文档/"}, "/docs"},
		{"tree --dir", []string{"s-only "}, ""},
		{"tree -L ", nil, ""},
		{"info ../fi", []string{"le\\ one.txt "}, "/"},
		{"info \"fi", []string{"le one.txt\" "}, "/docs"},
		{"info 'it", []string{"'\\''s.txt' "}, "/docs"},
		{"upload 本", []string{"地\\ file.txt "}, ""},
		{"lcd f", []string{"older/"}, ""},
		{"upload file --to=工", []string{"作\\ 文档/"}, "/docs"},
		{"download file -O f", []string{"older/"}, ""},
		{"download file --output=本", []string{"地\\ file.txt "}, ""},
		{"rename file new", nil, ""},
		{"upload --name fi", nil, ""},
		{"info id:7", nil, ""},
		{"search fi", nil, ""},
		{"ls | ca", nil, ""},
		{"info file\\", nil, ""},
		{"trash re", []string{"store "}, ""},
		{"size b", []string{"ytes "}, ""},
		{"ls --size-mode i", []string{"ec "}, ""},
		{"ls --size-mode=hu", []string{"man "}, ""},
	} {
		t.Run(tt.line, func(t *testing.T) {
			listed = ""
			got, _ := c.Do([]rune(tt.line), len([]rune(tt.line)))
			var stringsGot []string
			for _, r := range got {
				stringsGot = append(stringsGot, string(r))
			}
			if !reflect.DeepEqual(stringsGot, tt.want) || listed != tt.folder {
				t.Fatalf("got %q folder %q; want %q folder %q", stringsGot, listed, tt.want, tt.folder)
			}
			if len(got) == 1 && !strings.HasSuffix(string(got[0]), "/") {
				if _, err := splitShell(tt.line + string(got[0])); err != nil {
					t.Fatal("invalid completed quoting", err)
				}
			}
		})
	}
	c.list = func(string) ([]result, error) { return nil, errors.New("offline") }
	if rows, _ := c.Do([]rune("info x"), 6); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows, _ := c.Do([]rune("info filename"), 7); len(rows) != 0 {
		t.Fatal("must not corrupt suffix", rows)
	}
}

func TestCompletionDemoRemote(t *testing.T) {
	use(t, demo{})
	c := shellCompleter{ctx: context.Background(), base: options{demo: true, dir: t.TempDir()}, cwd: "/", local: t.TempDir()}
	got, _ := c.Do([]rune("cd 工"), 4)
	if len(got) != 1 || string(got[0]) != "作文档/" {
		t.Fatal(got)
	}
}
