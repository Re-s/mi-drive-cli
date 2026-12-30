package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"strings"
	"testing"
)

func TestShellCommandHelpFlags(t *testing.T) {
	for cmd := range commandDescriptions {
		for _, flag := range []string{"-h", "--help"} {
			t.Run(cmd+flag, func(t *testing.T) {
				var out, errOut bytes.Buffer
				err := runShell(context.Background(), options{dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader(cmd+" "+flag+"\nlpwd\nexit\n"), &out, &errOut)
				want, _ := commandHelp([]string{cmd})
				if err != nil || errOut.Len() != 0 || !strings.Contains(out.String(), want) {
					t.Fatalf("err=%v stdout=%s stderr=%s", err, out.String(), errOut.String())
				}
			})
		}
	}
}

func TestShellHelpDoesNotExecute(t *testing.T) {
	var out, errOut bytes.Buffer
	input := "cd /missing --help\nlcd /missing -h\nsize invalid --help\nrm /anything --help\nexit --help\nquit -h\npwd\nsize\n--help\n-h\nunknown --help\nexit\n"
	err := runShell(context.Background(), options{dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader(input), &out, &errOut)
	if err != nil || !strings.Contains(out.String(), "> /\n") || !strings.Contains(out.String(), "文件大小显示： human") || strings.Count(out.String(), shellHelp) != 2 || strings.Count(errOut.String(), "未知或暂未开放") != 1 {
		t.Fatalf("err=%v stdout=%s stderr=%s", err, out.String(), errOut.String())
	}
}
