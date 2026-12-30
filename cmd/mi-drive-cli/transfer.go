package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	drive "github.com/Guyuepp/xiaomi-drive-go"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The SDK discards encryptInfo while decoding file details. Inspect the same
// response before the SDK follows its storage URL, retaining only a boolean.
type detailCheck struct{}

func inspectDetail(res *http.Response, check func(bool)) error {
	defer res.Body.Close()
	const limit = 8 << 20
	data, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil {
		return e
	}
	if len(data) > limit {
		return fail("文件详情响应过大")
	}
	res.Body = io.NopCloser(bytes.NewReader(data))
	type marker struct {
		EncryptInfo map[string]json.RawMessage `json:"encryptInfo"`
	}
	var envelope struct {
		Data struct {
			marker
			Storage marker `json:"storage"`
		} `json:"data"`
	}
	if json.Unmarshal(bytes.TrimPrefix(bytes.TrimSpace(data), []byte("&&&START&&&")), &envelope) != nil {
		return fail("无法识别文件详情中的加密信息")
	}
	check(len(envelope.Data.EncryptInfo) > 0 || len(envelope.Data.Storage.EncryptInfo) > 0)
	return nil
}

func (b *app) transfer(cmd string, args []string) error {
	if b.o.web {
		return b.webTransfer(cmd, args[0])
	}
	if cmd == "upload" {
		files, total, sizes, e := uploadTotals(b.ctx, args)
		if e != nil {
			return e
		}
		if files > 1 {
			b.uploadBatch = newUploadBatchProgress(files, total, sizes, b.o)
			defer func() {
				b.uploadBatch.p.Finish(false)
				b.uploadBatch = nil
			}()
		}
		dir, e := b.folder(b.o.to)
		if e != nil {
			return e
		}
		if b.o.uploadWorkers > 1 {
			if e = b.parallelUpload(args, dir.ID); e != nil {
				return e
			}
		} else {
			for _, src := range args {
				if e = b.upload(src, dir.ID, b.o.name); e != nil {
					return e
				}
			}
		}
		if b.uploadBatch != nil {
			if b.uploadBatch.done != files || b.uploadBatch.bytes != total {
				return fail("本地上传文件列表或大小已变化，请核对已上传项目后重新执行")
			}
			b.uploadBatch.p.Finish(true)
		}
		return nil
	}
	for _, spec := range args {
		f, e := b.resolve(spec, false)
		if e != nil {
			return e
		}
		if f.IsRoot() || drive.ValidateName(f.Name) != nil {
			return fail("不能下载根目录或无效名称")
		}
		dst := b.o.output
		if dst == "" {
			dst = filepath.Join(b.o.dest, f.Name)
		}
		if e = b.download(f, dst, map[string]bool{}); e != nil {
			return e
		}
	}
	return nil
}
func (b *app) upload(src, parent, name string) error {
	if e := b.ctx.Err(); e != nil {
		return e
	}
	st, e := os.Lstat(src)
	if e != nil {
		return e
	}
	if name == "" {
		abs, e := filepath.Abs(src)
		if e != nil {
			return e
		}
		name = filepath.Base(abs)
	}
	if drive.ValidateName(name) != nil {
		return fail("上传名称无效")
	}
	if st.IsDir() {
		if b.uploadFileOnly {
			return fail("本地上传文件已变为目录，请重新执行")
		}
		if !b.o.recursive || b.o.name != "" {
			return fail("上传目录需要 -r 且不能指定 --name")
		}
		children, e := os.ReadDir(src)
		if e != nil {
			return e
		}
		folder, e := b.c.MakeDir(b.ctx, parent, name)
		if e != nil {
			return e
		}
		if !folder.IsDir() || folder.ID == "" {
			return fail("创建目录响应异常")
		}
		b.add(folder)
		for _, child := range children {
			if e = b.upload(filepath.Join(src, child.Name()), folder.ID, ""); e != nil {
				return e
			}
		}
		return nil
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return fail("仅支持非空普通文件，不跟随符号链接")
	}
	if b.uploadSubmit != nil {
		return b.uploadSubmit(src, parent, name)
	}
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	splitSize := drive.UploadBlockSize(st.Size())
	b.l.Printf("upload size=%d blocks=%d split_size=%d", st.Size(), 1+(st.Size()-1)/splitSize, splitSize)
	var p *transferProgress
	var update func(int64)
	var complete func()
	if b.uploadBatch != nil {
		update, complete, e = b.uploadBatch.beginFile(src, name, st.Size())
		if e != nil {
			return e
		}
	} else {
		p = newProgress("上传", name, st.Size(), b.o.json, b.o.sizeMode)
		defer p.Finish(false)
		update = p.Update
	}
	f, e := b.c.UploadReaderAt(b.ctx, parent, name, in, st.Size(), drive.UploadOptions{ModTime: st.ModTime(), Progress: func(n int64) { b.l.Printf("upload bytes=%d", n); update(n) }})
	if e != nil {
		return e
	}
	if f.Size != st.Size() || f.ParentID != parent || f.SHA1 == "" {
		return fail("上传结果与本地大小、目录或摘要信息不符，请核对云端")
	}
	h := sha1.New()
	if _, e = io.Copy(h, in); e != nil {
		return e
	}
	if !strings.EqualFold(f.SHA1, fmt.Sprintf("%x", h.Sum(nil))) {
		return fail("上传后 SHA-1 校验失败，请核对云端")
	}
	b.l.Print("upload verified")
	if b.uploadBatch != nil {
		complete()
	} else {
		p.Finish(true)
	}
	b.add(f)
	return nil
}

func (b *app) download(f *drive.File, dst string, seen map[string]bool) error {
	if e := b.ctx.Err(); e != nil {
		return e
	}
	if seen[f.ID] {
		return fail("远程目录包含重复项目")
	}
	seen[f.ID] = true
	if st, e := os.Lstat(dst); e == nil {
		if !b.o.overwrite || st.Mode()&os.ModeSymlink != 0 || st.IsDir() != f.IsDir() {
			return os.ErrExist
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if f.IsDir() {
		if e := os.MkdirAll(dst, 0700); e != nil {
			return e
		}
		children, e := b.c.List(b.ctx, f)
		if e != nil {
			return e
		}
		for _, ch := range children {
			if drive.ValidateName(ch.Name) != nil {
				return fail("无效的远程文件名")
			}
			if e = b.download(ch, filepath.Join(dst, ch.Name), seen); e != nil {
				return e
			}
		}
		return nil
	}
	ctx, cancel := context.WithCancelCause(b.ctx)
	defer cancel(nil)
	ctx = context.WithValue(ctx, detailCheck{}, func(encrypted bool) {
		if encrypted {
			cancel(problem{Message: "文件带有加密信息，当前 CLI 不支持解密。" + webHint, Stage: "download/detail", Reason: "e2ee_unsupported"})
		}
	})
	in, e := b.c.Open(ctx, f.ID)
	if cause := context.Cause(ctx); cause != nil {
		if in != nil {
			in.Close()
		}
		return cause
	}
	if e != nil {
		return e
	}
	defer in.Close()
	b.l.Printf("download size=%d", f.Size)
	p := newProgress("下载", f.Name, f.Size, b.o.json, b.o.sizeMode)
	if f.SHA1 == "" {
		p.successDetail = "仅大小已校验；云端无 SHA-1"
	}
	defer p.Finish(false)
	if e = saveFile(&progressReader{Reader: in, progress: p}, f, dst, b.o.overwrite); e != nil {
		return e
	}
	p.Finish(true)
	b.l.Printf("download verified sha1=%t", f.SHA1 != "")
	b.add(f)
	b.rows[len(b.rows)-1]["local"] = dst
	b.rows[len(b.rows)-1]["size_verified"] = true
	b.rows[len(b.rows)-1]["sha1_verified"] = f.SHA1 != ""
	return nil
}
func saveFile(in io.Reader, f *drive.File, dst string, overwrite bool) error {
	dir := filepath.Dir(dst)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".mi-part-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	h := sha1.New()
	n, e := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(in, f.Size+1))
	ce := tmp.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if n != f.Size {
		return problem{Message: "下载大小与云端记录不符", Stage: "download/verify", Reason: "size_mismatch"}
	}
	if f.SHA1 != "" && !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), f.SHA1) {
		return problem{Message: "下载大小正确，但 SHA-1 与云端记录不符", Stage: "download/verify", Reason: "sha1_mismatch"}
	}
	if overwrite {
		return os.Rename(tmp.Name(), dst)
	}
	return os.Link(tmp.Name(), dst)
}
