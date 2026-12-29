package main

import (
	"bytes"
	"crypto/sha1"
	_ "embed"
	"encoding/json"
	"fmt"
	drive "github.com/Guyuepp/xiaomi-drive-go"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed web.py
var webScript string

func (b *app) runWeb(op, dir, name, local string) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	python := filepath.Join(home, ".local/share/mi-drive-cli/web-venv/bin/python")
	if _, e = os.Stat(python); os.IsNotExist(e) {
		python = "python3"
	}
	profile, e := filepath.Abs(filepath.Join(b.o.dir, "web-profile"))
	if e != nil {
		return e
	}
	local, e = filepath.Abs(local)
	if e != nil {
		return e
	}
	payload, e := json.Marshal(result{"op": op, "dir": strings.Trim(dir, "/"), "name": name, "local": local, "profile": profile, "visible": b.o.showBrowser})
	if e != nil {
		return e
	}
	cmd := exec.CommandContext(b.ctx, python, "-I", "-c", webScript)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stderr = os.Stderr
	if e = cmd.Run(); e != nil {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		msg := "网页传输未确认完成，请检查浏览器、登录及目录。上传重试前请先检查云端。"
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 4 {
			return problem{Message: "网页需要登录或设备授权。请在原命令后加 --show-browser，按官方页面提示操作。", Stage: "web/login", Reason: "web_interaction_required"}
		}
		if !b.o.showBrowser {
			msg += " 可加 --show-browser 查看页面。"
		}
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 3 {
			msg = "网页传输需要 Python Playwright 和 Edge 或 Chromium，请参阅 README。"
		}
		return problem{Message: msg, Stage: "web/" + op, Reason: "web_transfer_failed"}
	}
	return nil
}

func (b *app) webTransfer(op, arg string) error {
	dir, name := b.o.to, filepath.Base(arg)
	if op == "download" {
		dir, name = filepath.Split(arg)
	}
	if strings.HasPrefix(arg, "id:") || strings.HasPrefix(dir, "id:") || drive.ValidateName(name) != nil || strings.Contains(dir, "//") {
		return fail("网页模式需要准确的文件路径，不支持 ID")
	}
	if op == "upload" {
		return b.webUpload(dir, name, arg)
	}
	f, e := b.resolve(arg, false)
	if e != nil {
		return e
	}
	if f.IsDir() || f.Name != name || len(f.SHA1) != 40 {
		return fail("网页下载需要名称完全匹配且有 SHA-1 的文件")
	}
	dst := b.o.output
	if dst == "" {
		dst = filepath.Join(b.o.dest, name)
	}
	if st, err := os.Lstat(dst); err == nil {
		if !b.o.overwrite || !st.Mode().IsRegular() {
			return os.ErrExist
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, e := os.MkdirTemp("", "mi-web-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "download")
	if e = b.runWeb(op, dir, name, path); e != nil {
		return e
	}
	in, e := os.Open(path)
	if e != nil {
		return e
	}
	defer in.Close()
	if e = saveFile(in, f, dst, b.o.overwrite); e != nil {
		return e
	}
	b.add(f)
	b.rows[len(b.rows)-1]["local"] = dst
	return nil
}

func (b *app) webUpload(dir, name, src string) error {
	st, e := os.Lstat(src)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return fail("仅支持非空普通文件")
	}
	parent, e := b.folder(dir)
	if e != nil {
		return e
	}
	files, e := b.c.List(b.ctx, parent)
	if e != nil {
		return e
	}
	for _, f := range files {
		if strings.EqualFold(f.Name, name) {
			return fail("目标已有同名项目")
		}
	}
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	h := sha1.New()
	if _, e = io.Copy(h, in); e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	if e = b.runWeb("upload", dir, name, src); e != nil {
		return e
	}
	for i := 0; i < 10; i++ {
		files, e = b.c.List(b.ctx, parent)
		if e != nil {
			return e
		}
		for _, f := range files {
			if f.Name == name && !f.IsDir() && f.Size == st.Size() && strings.EqualFold(f.SHA1, digest) {
				b.add(f)
				return nil
			}
		}
		select {
		case <-b.ctx.Done():
			return b.ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fail("云端未确认匹配的文件大小和 SHA-1，请检查云端后再决定是否重试")
}
