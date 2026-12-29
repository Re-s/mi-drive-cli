package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	drive "github.com/Guyuepp/xiaomi-drive-go"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

func newMountState(api mountAPI, cache string, limit int64, readonly bool, l *log.Logger) (*mountState, error) {
	if limit <= 0 {
		return nil, syscall.EINVAL
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(cache)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, fail("缓存目录必须是当前用户拥有的 0700 目录")
	}
	if stat, ok := st.Sys().(*syscall.Stat_t); !ok || stat.Uid != uint32(os.Getuid()) {
		return nil, syscall.EACCES
	}
	dir, err := os.MkdirTemp(cache, "session-")
	if err != nil {
		return nil, err
	}
	return &mountState{api: api, cache: dir, limit: limit, readonly: readonly, log: l}, nil
}

func mountFSOptions(readonly bool) *fs.Options {
	zero := time.Duration(0)
	opts := &fs.Options{MountOptions: fuse.MountOptions{
		FsName: "mi-drive", Name: "mi-drive", DisableXAttrs: true,
		Options: []string{"default_permissions", "nodev", "nosuid"},
	}, EntryTimeout: &zero, AttrTimeout: &zero, NegativeTimeout: &zero, NullPermissions: true}
	if readonly {
		opts.Options = append(opts.Options, "ro")
	}
	return opts
}

func runMount(ctx context.Context, o options, args []string, l *log.Logger) (retErr error) {
	if len(args) != 2 || o.json || o.web || o.showBrowser {
		return fail("用法：mount 远程目录 本地空目录 [--read-only] [--cache-dir 目录]；不支持 --json")
	}
	point, err := safeMountpoint(args[1])
	if err != nil {
		return fail("挂载点必须是已存在的本地空目录，不能是符号链接")
	}
	point, err = filepath.EvalSymlinks(point)
	if err != nil {
		return err
	}
	cache := o.cacheDir
	if cache == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		cache = filepath.Join(base, "mi-drive-cli", "mount")
	}
	cache, err = filepath.Abs(cache)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	cache, err = filepath.EvalSymlinks(cache)
	if err != nil {
		return err
	}
	if cache == point || strings.HasPrefix(cache, point+string(os.PathSeparator)) || strings.HasPrefix(point, cache+string(os.PathSeparator)) {
		return fail("挂载点与缓存目录不能互相包含")
	}
	s := store{drive.FileStore{Path: filepath.Join(o.dir, "auth.json")}, o.demo}
	if _, err = s.Load(); err != nil {
		return fail("读取本地登录配置失败；请先 login")
	}
	c := drive.NewClient(drive.WithStore(s))
	defer c.Close()
	if !c.LoggedIn() {
		return drive.ErrUnauthorized
	}
	b := app{ctx: ctx, c: c, o: o, l: l}
	remote, err := b.folder(args[0])
	if err != nil {
		return err
	}
	m, err := newMountState(mountClient{c}, cache, o.cacheMax, o.readOnly, log.New(os.Stderr, "", log.LstdFlags))
	if err != nil {
		return err
	}
	defer func() {
		m.close()
		if retErr == nil {
			for _, e := range m.entries {
				if e.dirty {
					retErr = fail("存在未写回文件；本地恢复副本已保留，请检查恢复目录后手动上传")
					break
				}
			}
		}
	}()
	root := &mountNode{m: m, e: m.entry(remote, nil)}
	m.source = args[0]
	server, err := fs.Mount(point, root, mountFSOptions(o.readOnly))
	if err != nil {
		return fail("FUSE 挂载失败；请检查 /dev/fuse 权限并安装 fuse3，不要用 sudo 运行 CLI")
	}
	fmt.Fprintf(os.Stderr, "已挂载（实验性，read_only=%t）。缓存/恢复目录：%s\n关闭文件或 fsync 时写回；失败保留缓存。Ctrl-C 或 fusermount3 -u %q 卸载。\n", o.readOnly, m.cache, point)
	done := make(chan struct{})
	go func() { server.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// No lazy/forced unmount: those can hide still-active writers.
		if err = server.Unmount(); err != nil {
			fmt.Fprintln(os.Stderr, "卸载未完成，请关闭占用挂载目录的程序并使用 fusermount3 -u 卸载；进程仍在等待。")
			<-done
			return fail("卸载时检测到占用，请检查本地恢复目录")
		}
		<-done
		return nil
	}
}
