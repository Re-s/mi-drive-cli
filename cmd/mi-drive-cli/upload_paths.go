package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Expand once, before any cloud access. Existing literal names take precedence
// over patterns, including filenames containing glob metacharacters.
func uploadPaths(ctx context.Context, args []string, o options) ([]string, error) {
	var paths []string
	seen := map[string]bool{}
	for _, arg := range args {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matches := []string{arg}
		if _, err := os.Lstat(arg); os.IsNotExist(err) && strings.ContainsAny(arg, "*?[") {
			if strings.Contains(arg, "**") {
				return nil, fail("不支持 ** 递归通配符；上传目录请使用 -r")
			}
			matches, err = filepath.Glob(arg)
			if err != nil {
				return nil, fail(fmt.Sprintf("无效的上传通配符 %q", arg))
			}
			if len(matches) == 0 {
				return nil, fail(fmt.Sprintf("上传通配符未匹配任何本地文件: %q", arg))
			}
		}
		for _, match := range matches {
			abs, err := filepath.Abs(match)
			if err != nil {
				return nil, err
			}
			if seen[abs] {
				continue
			}
			st, err := os.Lstat(abs)
			if err != nil {
				return nil, err
			}
			if st.IsDir() {
				if !o.recursive || o.name != "" {
					return nil, fail(fmt.Sprintf("匹配到本地目录 %q：上传目录需要 -r 且不能指定 --name；仅上传文件请缩小通配符范围", filepath.Base(match)))
				}
			} else if !st.Mode().IsRegular() || st.Size() == 0 {
				return nil, fail(fmt.Sprintf("%q: 仅支持非空普通文件，不跟随符号链接", filepath.Base(match)))
			}
			seen[abs] = true
			paths = append(paths, abs)
		}
	}
	if len(paths) != 1 && o.name != "" {
		return nil, fail("--name 仅支持单文件，通配符匹配多个文件时不能指定")
	}
	return paths, ctx.Err()
}
