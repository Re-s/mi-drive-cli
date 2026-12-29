package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"strings"
	"testing"
)

func TestDisplaySize(t *testing.T) {
	for _, tt := range []struct {
		value      any
		mode, want string
	}{
		{int64(0), "human", "0 B"}, {999, "human", "999 B"},
		{1000, "human", "1.00 KB"}, {1500000, "human", "1.50 MB"},
		{int64(6416579261), "human", "6.42 GB"},
		{int64(25000000000000), "human", "25.00 TB"},
		{int64(1073741824), "iec", "1.00 GiB"},
		{int64(6416579261), "bytes", "6416579261 B"},
		{uint64(18446744073709551615), "bytes", "18446744073709551615 B"},
		{nil, "human", "—"},
	} {
		if got := displaySize(tt.value, tt.mode); got != tt.want {
			t.Errorf("%v %s: got %q want %q", tt.value, tt.mode, got, tt.want)
		}
	}
	for _, mode := range []string{"human", "bytes", "iec"} {
		o, _, err := parse([]string{"ls", "--size-mode", mode})
		if err != nil || o.sizeMode != mode {
			t.Fatal(o, err)
		}
	}
	if _, _, err := parse([]string{"ls", "--size-mode", "invalid"}); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

func TestShellPrintSizes(t *testing.T) {
	rows := []result{{"id": "1", "type": "other", "name": "file", "size": int64(1500000)}}
	var out bytes.Buffer
	shellPrint(&out, "ls", rows, nil, false, "human")
	if !strings.Contains(out.String(), "1.50 MB") {
		t.Fatal(out.String())
	}
	out.Reset()
	shellPrint(&out, "ls", rows, nil, false, "bytes")
	if !strings.Contains(out.String(), "1500000 B") {
		t.Fatal(out.String())
	}
	out.Reset()
	shellPrint(&out, "ls", rows, nil, true, "human")
	if !strings.Contains(out.String(), `"size":1500000`) || strings.Contains(out.String(), "MB") {
		t.Fatal(out.String())
	}
	out.Reset()
	shellPrint(&out, "quota", []result{{"used": int64(1500000), "total": int64(2000000000), "free": int64(1998500000)}}, nil, false, "human")
	if !strings.Contains(out.String(), "1.50 MB") || !strings.Contains(out.String(), "2.00 GB") {
		t.Fatal(out.String())
	}
}

func TestShellSizeMode(t *testing.T) {
	use(t, demo{})
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), options{demo: true, dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader("size\nsize iec\nsize\nsize invalid\nsize\nls /工作文档 --size-mode bytes\nsize\nexit\n"), &out, &errOut)
	if err != nil || !strings.Contains(out.String(), "human") || strings.Count(out.String(), "文件大小显示： iec") != 4 || !strings.Contains(errOut.String(), "用法") {
		t.Fatal(err, out.String(), errOut.String())
	}
}
