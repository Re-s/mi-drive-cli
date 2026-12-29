package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

func TestProgress(t *testing.T) {
	var out bytes.Buffer
	p := &transferProgress{out: &out, label: "上传", total: 10, start: time.Now().Add(-time.Second)}
	p.Update(5)
	p.Update(2)
	if p.current != 5 {
		t.Fatal("progress went backwards")
	}
	p.Finish(true)
	p.Finish(false)
	if !strings.Contains(out.String(), "50.0%") || !strings.Contains(out.String(), "100.0%") || strings.Count(out.String(), "完成") != 1 || strings.Contains(out.String(), "失败") {
		t.Fatal(out.String())
	}
}

func TestProgressReaderFailureAndJSON(t *testing.T) {
	var out bytes.Buffer
	p := &transferProgress{out: &out, total: 10, start: time.Now()}
	r := &progressReader{Reader: strings.NewReader("abc"), progress: p}
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	p.Finish(false)
	if p.current != 3 || !strings.Contains(out.String(), "失败或已取消") || strings.Contains(out.String(), "完成") {
		t.Fatal(out.String())
	}
	j := newProgress("上传", "sample", 10, true)
	j.Update(5)
	j.Finish(true)
	if j.out != nil {
		t.Fatal("JSON progress must be silent")
	}
}

func TestProgressSizeOnly(t *testing.T) {
	var out bytes.Buffer
	p := &transferProgress{out: &out, total: 3, start: time.Now(), successDetail: "仅大小已校验；云端无 SHA-1"}
	p.Finish(true)
	if !strings.Contains(out.String(), "仅大小已校验") {
		t.Fatal(out.String())
	}
}

func TestProgressSizeModes(t *testing.T) {
	for _, tt := range []struct{ mode, want string }{{"human", "1.50 MB"}, {"bytes", "1500000 B"}, {"iec", "1.43 MiB"}} {
		var out bytes.Buffer
		p := newProgress("上传", "fixture", 1500000, true, tt.mode)
		p.out = &out
		p.Finish(true)
		if !strings.Contains(out.String(), tt.want) {
			t.Fatal(tt.mode, out.String())
		}
	}
}
