package main

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Progress never shares stdout with command results.
type transferProgress struct {
	mu               sync.Mutex
	out              io.Writer
	label            string
	successDetail    string
	sizeMode         string
	total, current   int64
	start, last      time.Time
	terminal, closed bool
	samples          []progressSample
	fileDetails      string
}

type progressSample struct {
	at time.Time
	n  int64
}

// Keep the sample immediately preceding the five-second window so sparse
// block-completion callbacks are measured over their actual elapsed time.
func (p *transferProgress) recentSpeed(now time.Time) float64 {
	if len(p.samples) == 0 {
		p.samples = append(p.samples, progressSample{p.start, 0})
	}
	for len(p.samples) > 1 && !p.samples[1].at.After(now.Add(-5*time.Second)) {
		p.samples = p.samples[1:]
	}
	first := p.samples[0]
	seconds := now.Sub(first.at).Seconds()
	speed := 0.0
	if seconds > 0 && p.current > first.n {
		speed = float64(p.current-first.n) / seconds
	}
	if now.Sub(p.samples[len(p.samples)-1].at) >= 200*time.Millisecond {
		p.samples = append(p.samples, progressSample{now, p.current})
	}
	return speed
}

func newProgress(label, name string, total int64, jsonMode bool, mode ...string) *transferProgress {
	p := &transferProgress{label: fmt.Sprintf("%s %q", label, name), total: total, start: time.Now()}
	if len(mode) > 0 {
		p.sizeMode = mode[0]
	}
	if !jsonMode {
		p.out = os.Stderr
		st, err := os.Stderr.Stat()
		p.terminal = err == nil && st.Mode()&os.ModeCharDevice != 0
		p.Update(0)
	}
	return p
}

func (p *transferProgress) Update(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.updateLocked(n)
}

func (p *transferProgress) updateLocked(n int64) {
	if p.closed {
		return
	}
	if n > p.current {
		p.current = n
	}
	if p.out == nil {
		return
	}
	interval := time.Second
	if p.terminal {
		interval = 200 * time.Millisecond
	}
	if time.Since(p.last) < interval {
		return
	}
	p.render("")
}

func (p *transferProgress) render(status string) {
	n := p.current
	if n > p.total {
		n = p.total
	}
	percent := 0.0
	if p.total > 0 {
		percent = 100 * float64(n) / float64(p.total)
	}
	speed := p.recentSpeed(time.Now())
	eta := "--"
	if speed > 0 && p.total >= n {
		eta = (time.Duration(float64(p.total-n)/speed) * time.Second).String()
	}
	prefix, suffix := "", "\n"
	if p.terminal {
		prefix = "\r\033[2K"
		if status == "" {
			suffix = ""
		}
	}
	detail := ""
	if p.fileDetails != "" {
		detail = "  " + p.fileDetails
	}
	fmt.Fprintf(p.out, "%s%s  %5.1f%%  %s / %s  近期速度 %s/s  剩余 %s%s%s%s", prefix, p.label, percent, formatSize(float64(n), p.sizeMode), formatSize(float64(p.total), p.sizeMode), formatSize(speed, p.sizeMode), eta, detail, status, suffix)
	p.last = time.Now()
}

func (p *transferProgress) Finish(ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.out == nil {
		return
	}
	status := "  失败或已取消"
	if ok {
		p.current = p.total
		detail := p.successDetail
		if detail == "" {
			detail = "已校验"
		}
		status = "  完成（" + detail + "）"
	}
	p.render(status)
}

type progressReader struct {
	io.Reader
	progress *transferProgress
	n        int64
}

func (r *progressReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.n += int64(n)
	r.progress.Update(r.n)
	return n, err
}
