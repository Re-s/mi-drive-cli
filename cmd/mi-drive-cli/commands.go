package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	drive "github.com/Guyuepp/xiaomi-drive-go"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var numeric = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

type store struct {
	drive.FileStore
	offline bool
}

func (s store) Load() (*drive.Credentials, error) {
	if s.offline {
		return &drive.Credentials{UserID: "1", ServiceToken: "offline"}, nil
	}
	return s.FileStore.Load()
}
func (s store) Save(c *drive.Credentials) error {
	if s.offline {
		return nil
	}
	dir := filepath.Dir(s.Path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".login-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(c)
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), s.Path)
}

type app struct {
	ctx            context.Context
	c              *drive.Client
	o              options
	l              *log.Logger
	rows           []result
	uploadBatch    *uploadBatchProgress
	uploadSubmit   func(string, string, string) error
	uploadFileOnly bool
}

func (b *app) add(f *drive.File) {
	b.rows = append(b.rows, result{"id": f.ID, "parent_id": f.ParentID, "name": f.Name, "type": f.Type, "size": f.Size, "sha1": f.SHA1, "path": f.Path, "modified": f.Modified})
}
func execute(ctx context.Context, o options, args []string, l *log.Logger) ([]result, error) {
	cmd, a := args[0], args[1:]
	if cmd == "e2ee" || o.web || o.showBrowser {
		return nil, problem{Stage: "features", Reason: "feature_disabled", Message: "E2EE 与实验性网页传输入口暂时停用；不会修改账号保护设置，请使用官方客户端处理加密文件。"}
	}
	n := len(a)
	limits := map[string][2]int{"login": {}, "logout": {}, "status": {}, "quota": {0, 1}, "lls": {0, 1}, "tree": {0, 1}, "ls": {0, 1}, "info": {1, 1}, "link": {1, 1}, "mkdir": {1, 1}, "search": {1, 1}, "rename": {2, 2}, "cp": {2, -1}, "mv": {2, -1}, "rm": {1, -1}, "upload": {1, -1}, "download": {1, -1}, "trash": {0, -1}}
	lim, ok := limits[cmd]
	if !ok || n < lim[0] || lim[1] >= 0 && n > lim[1] || n != 1 && (o.name != "" || o.output != "") {
		return nil, fail("命令或参数数量错误，请查看 --help")
	}
	if cmd == "lls" {
		spec := "."
		if len(a) == 1 {
			spec = a[0]
		}
		return localList(ctx, spec, o.localAll)
	}
	if cmd == "trash" && n > 0 {
		switch a[0] {
		case "list":
			if n != 1 {
				return nil, fail("trash list 不需要 ID")
			}
		case "restore", "purge":
			if n < 2 {
				return nil, fail("需要项目 ID")
			}
			if a[0] == "purge" && !o.yes {
				return nil, fail("永久删除不可恢复，需要 --yes")
			}
			for _, v := range a[1:] {
				id := strings.TrimPrefix(v, "id:")
				if id == "0" || !numeric.MatchString(id) {
					return nil, fail("无效 ID")
				}
			}
		default:
			return nil, fail("无效的回收站操作")
		}
	}
	if o.demo {
		switch cmd {
		case "info", "ls", "tree", "search", "quota", "status":
		case "trash":
			if n > 1 {
				return nil, fail("演示模式只读")
			}
		default:
			return nil, fail("演示模式只读")
		}
	}
	if cmd == "upload" {
		var err error
		a, err = uploadPaths(ctx, a, o)
		if err != nil {
			return nil, err
		}
	}
	l.Printf("start command=%s demo=%t", cmd, o.demo)
	s := store{drive.FileStore{Path: filepath.Join(o.dir, "auth.json")}, o.demo}
	if cmd == "logout" {
		e := os.Remove(s.Path)
		if errors.Is(e, os.ErrNotExist) {
			e = nil
		}
		return nil, e
	}
	if cmd != "login" {
		if _, e := s.Load(); e != nil {
			return nil, fail("读取本地登录配置失败")
		}
	}
	c := drive.NewClient(drive.WithStore(s))
	defer c.Close()
	if cmd == "login" {
		t, e := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
		if e != nil {
			return nil, fail("扫码登录需要交互终端")
		}
		defer t.Close()
		l.Print("login: requesting QR")
		ch, e := c.StartQRLogin(ctx)
		if e != nil {
			return nil, e
		}
		qr, e := drive.RenderQR(ch.Payload)
		if e != nil {
			return nil, fail("二维码生成失败")
		}
		fmt.Fprintf(t, "请扫码并确认（%d 秒）\n\033[30;107m%s\033[0m", ch.Timeout, qr)
		l.Print("login: waiting")
		if e = c.PollQR(ctx, ch); e != nil {
			return nil, e
		}
		cred := c.Session().Credentials()
		if e = s.Save(&cred); e != nil {
			return nil, e
		}
		return []result{{"logged_in": true}}, nil
	}
	if !c.LoggedIn() {
		return nil, drive.ErrUnauthorized
	}
	b := &app{ctx: ctx, c: c, o: o, l: l}
	e := b.dispatch(cmd, a)
	l.Printf("finished results=%d success=%t", len(b.rows), e == nil)
	return b.rows, e
}
func (b *app) resolve(spec string, parents bool) (*drive.File, error) {
	if strings.HasPrefix(spec, "id:") {
		id := spec[3:]
		if !numeric.MatchString(id) || parents {
			return nil, fail("无效 ID")
		}
		f, err := b.c.Get(b.ctx, id)
		if !errors.Is(err, drive.ErrNotFound) {
			return f, err
		}
		// The file detail endpoint rejects folder IDs. Resolve a folder's path
		// separately and verify its ID before any subsequent mutation.
		dir, dirErr := b.c.DirPath(b.ctx, id)
		if dirErr != nil {
			return nil, dirErr
		}
		if dir == "" {
			return nil, err
		}
		f, dirErr = b.resolve("/"+strings.Trim(dir, "/"), false)
		if dirErr != nil {
			return nil, dirErr
		}
		if !f.IsDir() || f.ID != id {
			return nil, fail("目录路径已变化，请刷新后重试")
		}
		return f, nil
	}
	if spec == "" {
		return nil, fail("远程路径不能为空")
	}
	if spec == "/" {
		return drive.Root(), nil
	}
	parts := strings.Split(strings.Trim(spec, "/"), "/")
	for _, name := range parts {
		if drive.ValidateName(name) != nil {
			return nil, fail("无效的远程路径")
		}
	}
	cur := drive.Root()
	for _, name := range parts {
		if !cur.IsDir() {
			return nil, fail("上级项目不是目录")
		}
		files, e := b.c.List(b.ctx, cur)
		if e != nil {
			return nil, e
		}
		var next *drive.File
		for _, f := range files {
			if strings.EqualFold(name, f.Name) {
				if next != nil {
					return nil, fail("名称有歧义，请使用 id:ID")
				}
				next = f
			}
		}
		if next == nil {
			if !parents {
				return nil, drive.ErrNotFound
			}
			next, e = b.c.MakeDir(b.ctx, cur.ID, name)
			if e != nil {
				return nil, e
			}
		}
		cur = next
	}
	return cur, nil
}
func (b *app) folder(spec string) (*drive.File, error) {
	f, e := b.resolve(spec, false)
	if e == nil && !f.IsDir() {
		return nil, fail("目标不是目录")
	}
	return f, e
}

// Each worker owns a distinct row; preserve the service's listing order.
func (b *app) markEncryption(files []*drive.File, rows []result) error {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(4, len(files)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				var state any
				ctx, cancel := context.WithTimeout(b.ctx, 15*time.Second)
				ctx = context.WithValue(ctx, detailCheck{}, func(v bool) { state = v })
				_, err := b.c.Get(ctx, files[i].ID)
				cancel()
				if err != nil {
					state = nil
				}
				rows[i]["has_encrypt_info"] = state
			}
		}()
	}
send:
	for i, f := range files {
		if f.IsDir() {
			continue
		}
		select {
		case jobs <- i:
		case <-b.ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	return b.ctx.Err()
}

func (b *app) dispatch(cmd string, a []string) error {
	ctx, c := b.ctx, b.c
	switch cmd {
	case "tree":
		return b.tree(treeSpec(a))
	case "link":
		return b.downloadLink(a[0])
	case "status", "quota":
		if cmd == "quota" && len(a) == 1 {
			return b.directoryQuota(treeSpec(a))
		}
		q, e := c.Quota(ctx)
		if e != nil {
			return e
		}
		if cmd == "status" {
			b.rows = append(b.rows, result{"action": "status", "logged_in": true, "demo": b.o.demo, "session_valid": !b.o.demo})
		} else {
			b.rows = append(b.rows, result{"logged_in": true, "demo": b.o.demo, "total": q.Total, "used": q.Used, "free": q.Free()})
		}
		return nil
	case "ls", "search":
		var files []*drive.File
		var e error
		if cmd == "ls" {
			spec := "/"
			if len(a) > 0 {
				spec = a[0]
			}
			dir, err := b.folder(spec)
			if err != nil {
				return err
			}
			files, e = c.List(ctx, dir)
		} else {
			files, e = c.Search(ctx, a[0], drive.SearchOptions{})
		}
		if e != nil {
			return e
		}
		for _, f := range files {
			b.add(f)
		}
		if cmd == "ls" && !b.o.fast {
			return b.markEncryption(files, b.rows[len(b.rows)-len(files):])
		}
		return nil
	case "info":
		var encrypted bool
		probe := *b
		probe.ctx = context.WithValue(ctx, detailCheck{}, func(v bool) { encrypted = v })
		f, e := probe.resolve(a[0], false)
		if e != nil {
			return e
		}
		if !f.IsDir() && !strings.HasPrefix(a[0], "id:") {
			if _, e = c.Get(probe.ctx, f.ID); e != nil {
				return e
			}
		}
		b.add(f)
		if !f.IsDir() {
			b.rows[len(b.rows)-1]["has_encrypt_info"] = encrypted
		}
		return nil
	case "mkdir":
		var f *drive.File
		var e error
		if b.o.parents {
			f, e = b.resolve(a[0], true)
		} else {
			dir, name := filepath.Split(strings.TrimRight(a[0], "/"))
			if dir == "" {
				dir = "/"
			}
			if drive.ValidateName(name) != nil {
				return fail("目录名无效")
			}
			p, err := b.folder(dir)
			if err != nil {
				return err
			}
			f, e = c.MakeDir(ctx, p.ID, name)
		}
		if e != nil {
			return e
		}
		if !f.IsDir() {
			return fail("已有同名文件")
		}
		b.add(f)
		return nil
	case "trash":
		if len(a) < 2 {
			items, e := c.TrashList(ctx)
			if e != nil {
				return e
			}
			for _, v := range items {
				b.add(&drive.File{ID: v.ID, Name: v.Name, Type: v.Type, Size: v.Size, Modified: v.Modified})
			}
			return nil
		}
		op := c.Restore
		if a[0] == "purge" {
			op = c.Purge
		}
		for _, v := range a[1:] {
			id := strings.TrimPrefix(v, "id:")
			if e := op(ctx, id); e != nil {
				return e
			}
			b.rows = append(b.rows, result{"id": id, "action": a[0]})
		}
		return nil
	case "upload", "download":
		return b.transfer(cmd, a)
	case "rename":
		f, e := b.resolve(a[0], false)
		if e != nil {
			return e
		}
		if f.IsRoot() || drive.ValidateName(a[1]) != nil {
			return fail("不能重命名根目录或使用无效名称")
		}
		if e = c.Rename(ctx, f.ID, a[1]); e != nil {
			return e
		}
		f.Name = a[1]
		f.Path = ""
		b.add(f)
		return nil
	}
	var dest *drive.File
	var e error
	if cmd != "rm" {
		dest, e = b.folder(a[len(a)-1])
		if e != nil {
			return e
		}
		a = a[:len(a)-1]
	}
	var files []*drive.File
	seen := map[string]bool{}
	for _, spec := range a {
		f, e := b.resolve(spec, false)
		if e != nil {
			return e
		}
		if f.IsRoot() || seen[f.ID] || dest != nil && dest.ID == f.ID {
			return fail("不允许操作根目录、重复项目或将目录移入自身")
		}
		seen[f.ID] = true
		files = append(files, f)
	}
	switch cmd {
	case "rm":
		e = c.Remove(ctx, files)
	case "mv":
		e = c.Move(ctx, files, dest.ID)
	case "cp":
		e = c.Copy(ctx, files, dest.ID)
	}
	if e == nil {
		for _, f := range files {
			b.rows = append(b.rows, result{"source_id": f.ID, "action": cmd})
		}
	}
	return e
}
