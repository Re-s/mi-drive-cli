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

func TestRecentSpeedIgnoresEarlierFastTransfers(t *testing.T) {
	now := time.Now()
	p := &transferProgress{start: now.Add(-100 * time.Second), current: 3030,
		samples: []progressSample{{now.Add(-100 * time.Second), 0}, {now.Add(-10 * time.Second), 3000}, {now.Add(-5 * time.Second), 3015}}}
	if speed := p.recentSpeed(now); speed != 3 {
		t.Fatalf("recent speed=%v, want 3 (not lifetime average)", speed)
	}
	p.current = 3030
	if speed := p.recentSpeed(now.Add(6 * time.Second)); speed != 0 {
		t.Fatalf("stalled speed=%v", speed)
	}
}

func TestBatchShowsSeparateCurrentFileProgress(t *testing.T) {
	var out bytes.Buffer
	b := newUploadBatchProgress(2, 100, map[string]int64{"a": 80, "b": 20}, options{json: true})
	b.bytes, b.done = 80, 1
	b.p.current = 80
	b.p.out = &out
	update, _, err := b.beginFile("b", "b", 20)
	if err != nil {
		t.Fatal(err)
	}
	update(5)
	b.p.Finish(false)
	for _, want := range []string{"85.0%", "当前文件 \"b\" 25.0%", "近期速度", "失败或已取消"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q: %s", want, out.String())
		}
	}
}
