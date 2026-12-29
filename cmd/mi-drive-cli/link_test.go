package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestLink(t *testing.T) {
	for _, tt := range []struct {
		label, url        string
		encrypted, folder bool
		reason            string
	}{
		{"plain", "https://storage.example/file?signature=private", false, false, ""},
		{"encrypted", "https://storage.example/file?signature=private", true, false, "e2ee_unsupported"},
		{"folder", "", false, true, ""},
		{"invalid", "http://storage.example/file", false, false, ""},
	} {
		t.Run(tt.label, func(t *testing.T) {
			buf := use(t, mockHTTP(func(r *http.Request) *http.Response {
				if r.URL.Hostname() != "i.mi.com" {
					t.Error("link command downloaded content")
				}
				rec := result{"id": "7", "name": "file", "type": "other", "storage": result{"downloadUrl": tt.url, "expireAt": 1893456000000}}
				if tt.encrypted {
					rec["encryptInfo"] = result{"marker": true}
				}
				if tt.folder {
					rec["type"] = "folder"
				}
				return response(result{"code": 0, "data": rec})
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c, l: log.New(io.Discard, "", 0)}
			err := b.downloadLink("id:7")
			if tt.label == "plain" {
				if err != nil || len(b.rows) != 1 || b.rows[0]["url"] != tt.url || b.rows[0]["expires_at"] == nil {
					t.Fatal(b.rows, err)
				}
			} else {
				if err == nil || len(b.rows) != 0 {
					t.Fatal("unsafe link accepted", b.rows, err)
				}
				if tt.reason != "" && explain(err).Reason != tt.reason {
					t.Fatal(err)
				}
			}
			if strings.Contains(buf.String(), "signature") || strings.Contains(buf.String(), "private") {
				t.Fatal("URL leaked into log")
			}
		})
	}
}

func TestDisabledFeatures(t *testing.T) {
	for _, a := range [][]string{{"e2ee", "verify", "a", "b"}, {"e2ee", "status"}, {"upload", "a"}} {
		o := options{}
		if a[0] == "upload" {
			o.web = true
		}
		_, err := execute(context.Background(), o, a, log.New(io.Discard, "", 0))
		if err == nil || explain(err).Reason != "feature_disabled" {
			t.Fatal(a, err)
		}
	}
}
