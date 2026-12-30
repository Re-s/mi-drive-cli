package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSplitShell(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  []string
	}{
		{"", nil}, {"ls /", []string{"ls", "/"}},
		{`upload 'a b.txt' --to "/工作 文档"`, []string{"upload", "a b.txt", "--to", "/工作 文档"}},
		{`rename a\ b.txt ''`, []string{"rename", "a b.txt", ""}},
		{`search 'x;y'`, []string{"search", "x;y"}},
	} {
		got, err := splitShell(tt.input)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Fatal(tt.input, got, err)
		}
	}
	for _, input := range []string{`ls | cat`, `rm a; rm b`, `ls > out`, `ls && pwd`, `search "unfinished`, `ls \`} {
		if _, err := splitShell(input); err == nil {
			t.Fatal("accepted", input)
		}
	}
}

func TestShellPaths(t *testing.T) {
	for _, tt := range []struct {
		a        []string
		to       string
		explicit bool
		want     []string
		wantTo   string
	}{
		{[]string{"ls", ".."}, "", false, []string{"ls", "/"}, ""},
		{[]string{"tree", ".."}, "", false, []string{"tree", "/"}, ""},
		{[]string{"quota", "."}, "", false, []string{"quota", "/docs"}, ""},
		{[]string{"quota", "../备份"}, "", false, []string{"quota", "/备份"}, ""},
		{[]string{"quota", "id:123"}, "", false, []string{"quota", "id:123"}, ""},
		{[]string{"quota"}, "", false, []string{"quota"}, ""},
		{[]string{"info", "id:123"}, "", false, []string{"info", "id:123"}, ""},
		{[]string{"rename", "a", "b"}, "", false, []string{"rename", "/docs/a", "b"}, ""},
		{[]string{"mv", "a", "../tmp"}, "", false, []string{"mv", "/docs/a", "/tmp"}, ""},
		{[]string{"upload", "a.txt"}, "/", false, []string{"upload", "/local/a.txt"}, "/docs"},
		{[]string{"upload", "a.txt"}, "/", true, []string{"upload", "/local/a.txt"}, "/"},
		{[]string{"upload", "a.txt"}, "child", true, []string{"upload", "/local/a.txt"}, "/docs/child"},
		{[]string{"download", "a"}, "", false, []string{"download", "/docs/a"}, ""},
		{[]string{"search", "word"}, "", false, []string{"search", "word"}, ""},
	} {
		o := options{to: tt.to, output: "file", dest: "downloads"}
		shellPaths("/docs", "/local", &o, tt.a, tt.explicit)
		if !reflect.DeepEqual(tt.a, tt.want) || o.to != tt.wantTo {
			t.Fatal(tt.a, o.to, tt.want)
		}
		if tt.a[0] == "download" && (o.output != "/local/file" || o.dest != "/local/downloads") {
			t.Fatal(o)
		}
	}
}

func TestShellDemo(t *testing.T) {
	use(t, demo{})
	var out, errOut bytes.Buffer
	input := strings.NewReader("pwd\ncd 工作文档\npwd\nls --json\ninfo 示例.txt\ncd 示例.txt\npwd\ncd -\npwd\nlcd " + t.TempDir() + "\nlpwd\nhelp\nexit\n")
	err := runShell(context.Background(), options{demo: true, dir: t.TempDir()}, log.New(io.Discard, "", 0), input, &out, &errOut)
	if err != nil || !strings.Contains(out.String(), "/工作文档") || !strings.Contains(out.String(), `"ok":true`) || !strings.Contains(out.String(), "示例.txt") || !strings.Contains(errOut.String(), "目标不是目录") {
		t.Fatal(err, out.String(), errOut.String())
	}
}

func TestCommandHelp(t *testing.T) {
	for cmd := range commandDescriptions {
		text, err := commandHelp([]string{cmd})
		if err != nil || !strings.Contains(text, cmd) {
			t.Fatal(cmd, text, err)
		}
		_, a, err := parse([]string{cmd, "--help"})
		if err != nil || !reflect.DeepEqual(a, []string{"help", cmd}) {
			t.Fatal(cmd, a, err)
		}
	}
	if _, err := commandHelp([]string{"e2ee"}); err == nil {
		t.Fatal("disabled command advertised")
	}
	if _, err := commandHelp([]string{"missing"}); err == nil {
		t.Fatal("unknown help accepted")
	}
	if remoteShellPath("/a", "../../..") != "/" {
		t.Fatal("escaped remote root")
	}
	if localShellPath("/a", "b") != filepath.Join("/a", "b") {
		t.Fatal("local path mismatch")
	}
}
