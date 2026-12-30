package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalShellHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tt := range []struct{ spec, want string }{
		{"~", home},
		{"~/文档", filepath.Join(home, "文档")},
		{"~/文档/../照片", filepath.Join(home, "照片")},
		{"~someone", "/local/~someone"},
		{"file~", "/local/file~"},
		{"/tmp/file", "/tmp/file"},
	} {
		if got := localShellPath("/local", tt.spec); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.spec, got, tt.want)
		}
	}
	if got := remoteShellPath("/cloud", "~"); got != "/cloud/~" {
		t.Fatal("remote path expanded home", got)
	}
	if err := os.Mkdir(filepath.Join(home, "文档"), 0700); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), options{dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader("lcd ~\nlpwd\nlcd ~/文档\nlpwd\nlls ~\nexit\n"), &out, &errOut)
	if err != nil || errOut.Len() != 0 || !strings.Contains(out.String(), "> "+home+"\n") || !strings.Contains(out.String(), filepath.Join(home, "文档")+"\n") || !strings.Contains(out.String(), `"文档"`) {
		t.Fatalf("err=%v stdout=%s stderr=%s", err, out.String(), errOut.String())
	}
}
