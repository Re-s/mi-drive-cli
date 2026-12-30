package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Local listings deliberately do not construct a cloud client or load auth.
func localList(ctx context.Context, spec string, all bool) ([]result, error) {
	if spec == "" {
		return nil, fail("本地路径不能为空")
	}
	abs, err := filepath.Abs(spec)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	rows := []result{}
	add := func(local string, info os.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind := "other"
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			kind = "symlink"
		case info.IsDir():
			kind = "folder"
		case info.Mode().IsRegular():
			kind = "file"
		}
		row := result{"action": "lls", "name": info.Name(), "local": local, "type": kind, "mode": info.Mode().String(), "size": info.Size(), "modified": info.ModTime()}
		if kind == "symlink" {
			target, err := os.Readlink(local)
			if err != nil {
				return err
			}
			row["target"] = target
		}
		rows = append(rows, row)
		return nil
	}
	if !st.IsDir() {
		err = add(abs, st)
		return rows, err
	}
	entries, err := os.ReadDir(abs) // Sorted by name; never opens file contents.
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !all && strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := entry.Info() // Lstat semantics: no symlink traversal.
		if err != nil {
			return rows, err
		}
		if err := add(filepath.Join(abs, entry.Name()), info); err != nil {
			return rows, err
		}
	}
	return rows, ctx.Err()
}

func printLocalRow(out io.Writer, row result, sizeMode string) bool {
	if row["action"] != "lls" {
		return false
	}
	fmt.Fprintf(out, "%v\t%v\t%s\t%q", row["mode"], row["type"], displaySize(row["size"], sizeMode), row["name"])
	if row["target"] != nil {
		fmt.Fprintf(out, " -> %q", row["target"])
	}
	fmt.Fprintln(out)
	return true
}
