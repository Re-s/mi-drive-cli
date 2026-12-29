package main

import (
	"context"
	"net/url"
	"strings"
)

// Link metadata contains bearer URLs: return them only to the caller, never logs.
func (b *app) downloadLink(spec string) error {
	f, err := b.resolve(spec, false)
	if err != nil {
		return err
	}
	if f.IsDir() {
		return fail("目录不能生成下载直链")
	}
	ctx, cancel := context.WithCancelCause(b.ctx)
	defer cancel(nil)
	ctx = context.WithValue(ctx, detailCheck{}, func(encrypted bool) {
		if encrypted {
			cancel(problem{Stage: "link/detail", Reason: "e2ee_unsupported", Message: "文件带有加密信息，暂不生成下载直链。"})
		}
	})
	link, err := b.c.Link(ctx, f.ID)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return err
	}
	u, err := url.Parse(link.URL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return fail("服务端返回的下载地址不是有效的 HTTPS 直链")
	}
	var expires any
	if !link.Expires.IsZero() {
		expires = link.Expires.UTC()
	}
	b.rows = append(b.rows, result{"action": "link", "id": f.ID, "name": f.Name, "url": link.URL, "expires_at": expires, "temporary": true})
	return nil
}
