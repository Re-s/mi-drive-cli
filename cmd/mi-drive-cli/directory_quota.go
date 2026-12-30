package main

import (
	"fmt"
	"io"
	"math"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

// Directory usage is the sum of current file metadata sizes, not an account
// billing figure. Use an explicit stack to handle deeply nested directories.
func (b *app) directoryQuota(spec string) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	root, err := b.folder(spec)
	if err != nil {
		return err
	}
	row := result{"action": "directory_quota", "path": spec, "id": root.ID,
		"size": int64(0), "files": int64(0), "directories": int64(0), "complete": false}
	var size, files, directories int64
	defer func() {
		row["size"], row["files"], row["directories"] = size, files, directories
		b.rows = append(b.rows, row)
	}()
	seen := map[string]bool{root.ID: true}
	pending := []*drive.File{root}
	for len(pending) > 0 {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		children, err := b.c.List(b.ctx, dir)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := b.ctx.Err(); err != nil {
				return err
			}
			if child.ID == "" || seen[child.ID] {
				return fail("目录大小统计遇到无效或重复项目，已停止；结果不完整")
			}
			seen[child.ID] = true
			if child.IsDir() {
				directories++
				pending = append(pending, child)
				continue
			}
			if child.Size < 0 || size > math.MaxInt64-child.Size {
				return fail("目录文件大小无效或总大小超出统计范围；结果不完整")
			}
			files++
			size += child.Size
		}
	}
	if err := b.ctx.Err(); err != nil {
		return err
	}
	row["complete"] = true
	return nil
}

func printDirectoryQuota(out io.Writer, row result, mode string) bool {
	if row["action"] != "directory_quota" {
		return false
	}
	status := "完整统计"
	if row["complete"] != true {
		status = "不完整，仅已读取部分"
	}
	fmt.Fprintf(out, "目录 %q\n文件总大小 %s  %v 个文件，%v 个子目录（不含根目录；%s）\n", row["path"], displaySize(row["size"], mode), row["files"], row["directories"], status)
	fmt.Fprintln(out, "按云端当前文件元数据大小累加，不含回收站或历史版本，不等同账号计费占用。")
	return true
}
