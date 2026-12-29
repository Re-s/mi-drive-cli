package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	drive "github.com/Guyuepp/xiaomi-drive-go"
	"io"
	"os"
	"os/exec"
	"strings"
)

const driveWeb = "https://i.mi.com/drive"

// Compare the local original with server metadata only. This cannot authenticate ciphertext.
func verifyLocal(ctx context.Context, path string, f *drive.File) error {
	const stage = "e2ee/verify"
	if len(f.SHA1) != sha1.Size*2 {
		return problem{Stage: stage, Reason: "missing_sha1", Message: "云端缺少有效的 SHA-1"}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fail("请指定本地普通文件")
	}
	if st.Size() != f.Size {
		return problem{Stage: stage, Reason: "size_mismatch", Message: "本地大小与云端记录不符"}
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	h := sha1.New()
	buf := make([]byte, 1<<20)
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, e := in.Read(buf)
		h.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), f.SHA1) {
		return problem{Stage: stage, Reason: "sha1_mismatch", Message: "本地 SHA-1 与云端记录不符"}
	}
	return nil
}

const webHint = "单文件可尝试添加 --web，或运行 mi-drive-cli e2ee open 手动操作。"

// Keep browser authorization separate from the SDK session.
func webE2EE(ctx context.Context, args []string, demo bool) ([]result, error) {
	if len(args) != 1 {
		return nil, fail("用法：mi-drive-cli e2ee status | open")
	}
	launcher, err := exec.LookPath("xdg-open")
	switch args[0] {
	case "status":
		return []result{{"action": "e2ee_status", "url": driveWeb, "launcher_available": err == nil, "native_e2ee": false, "browser_authorized": nil}}, nil
	case "open":
		if demo {
			return nil, fail("演示模式不打开浏览器")
		}
		if err == nil {
			err = exec.CommandContext(ctx, launcher, driveWeb).Run()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, problem{Stage: "e2ee/open", Reason: "browser_open_failed", Message: "无法启动默认浏览器，请手动访问 " + driveWeb}
		}
		return []result{{"action": "e2ee_open", "url": driveWeb}}, nil
	default:
		return nil, fail("用法：mi-drive-cli e2ee status | open")
	}
}
