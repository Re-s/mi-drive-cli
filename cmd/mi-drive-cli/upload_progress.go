package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// Count upload occurrences, not unique inodes: overlapping directory arguments
// are transferred separately by upload as well. WalkDir never follows symlinks.
func uploadTotals(ctx context.Context, paths []string) (files int64, total int64, sizes map[string]int64, err error) {
	sizes = make(map[string]int64)
	for _, root := range paths {
		err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			info, e := entry.Info()
			if e != nil {
				return e
			}
			if !info.Mode().IsRegular() || info.Size() == 0 {
				return fail(fmt.Sprintf("%q: 仅支持非空普通文件，不跟随符号链接", entry.Name()))
			}
			if total > math.MaxInt64-info.Size() || files == math.MaxInt64 {
				return fail("上传总量过大，无法统计")
			}
			files++
			total += info.Size()
			sizes[path] = info.Size()
			return nil
		})
		if err != nil {
			return
		}
	}
	err = ctx.Err()
	return
}

type uploadBatchProgress struct {
	p                  *transferProgress
	files, done, bytes int64
	sizes              map[string]int64
	active             []*uploadFileProgress
}

type uploadFileProgress struct {
	name          string
	size, current int64
	complete      bool
}

func newUploadBatchProgress(files, total int64, sizes map[string]int64, o options) *uploadBatchProgress {
	p := newProgress("上传总进度", fmt.Sprintf("已校验 0/%d 文件", files), total, o.json, o.sizeMode)
	return &uploadBatchProgress{p: p, files: files, sizes: sizes}
}

func (b *uploadBatchProgress) label() {
	b.p.label = fmt.Sprintf("上传总进度 已校验 %d/%d 文件", b.done, b.files)
	if len(b.active) > 1 {
		b.p.label += fmt.Sprintf(" 并发 %d", len(b.active))
	}
	b.p.fileDetails = ""
	for i, file := range b.active {
		if i > 0 {
			b.p.fileDetails += " | "
		}
		b.p.fileDetails += fmt.Sprintf("当前文件 %q %.1f%% %s / %s", file.name, 100*float64(file.current)/float64(file.size), formatSize(float64(file.current), b.p.sizeMode), formatSize(float64(file.size), b.p.sizeMode))
	}
}

func (b *uploadBatchProgress) beginFile(src, name string, size int64) (func(int64), func(), error) {
	if planned, ok := b.sizes[src]; !ok || planned != size {
		return nil, nil, fail("本地上传文件列表或大小已变化，请重新执行上传")
	}
	b.p.mu.Lock()
	file := &uploadFileProgress{name: name, size: size}
	b.active = append(b.active, file)
	b.label()
	b.p.updateLocked(b.p.current)
	b.p.mu.Unlock()
	update := func(n int64) {
		if n < 0 {
			n = 0
		}
		if n > size {
			n = size
		}
		b.p.mu.Lock()
		defer b.p.mu.Unlock()
		if file.complete || b.p.closed || n <= file.current {
			return
		}
		delta := n - file.current
		file.current = n
		b.label()
		b.p.updateLocked(b.p.current + delta)
	}
	// Only verified files advance the completed-file counter. Count remaining
	// logical bytes for rapid uploads and server-side existing blocks exactly once.
	complete := func() {
		b.p.mu.Lock()
		defer b.p.mu.Unlock()
		if file.complete || b.p.closed {
			return
		}
		file.complete = true
		b.done++
		b.bytes += size
		for i, active := range b.active {
			if active == file {
				b.active = append(b.active[:i], b.active[i+1:]...)
				break
			}
		}
		b.label()
		b.p.updateLocked(b.p.current + size - file.current)
	}
	return update, complete, nil
}
