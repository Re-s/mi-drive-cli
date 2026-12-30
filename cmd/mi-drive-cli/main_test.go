package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	drive "github.com/Guyuepp/xiaomi-drive-go"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type mockHTTP func(*http.Request) *http.Response

func TestVerifyLocal(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(p, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%X", sha1.Sum([]byte("abc")))
	for _, tt := range []struct {
		size         int64
		hash, reason string
	}{{3, digest, ""}, {4, digest, "size_mismatch"}, {3, "", "missing_sha1"}, {3, strings.Repeat("0", 40), "sha1_mismatch"}} {
		err := verifyLocal(context.Background(), p, &drive.File{Size: tt.size, SHA1: tt.hash})
		if (err == nil) != (tt.reason == "") || err != nil && explain(err).Reason != tt.reason {
			t.Fatalf("%+v: %v", tt, err)
		}
	}
}

func TestWebOptions(t *testing.T) {
	for _, args := range []string{"upload a --web --to tmp", "download tmp/a --web -o out"} {
		if o, _, e := parse(strings.Fields(args)); e != nil || !o.web {
			t.Fatal(args, e)
		}
	}
	if o, _, e := parse(strings.Fields("download a --web --show-browser")); e != nil || !o.showBrowser {
		t.Fatal(e)
	}
	for _, args := range []string{"download a --show-browser", "ls --web", "download a b --web", "upload -r a --web", "upload a --web --name b", "download a --web --demo"} {
		if _, _, e := parse(strings.Fields(args)); e == nil {
			t.Fatal(args)
		}
	}
}

func TestWebE2EE(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	run := func(demo bool, args ...string) ([]result, error) {
		return execute(context.Background(), options{dir: dir, demo: demo}, append([]string{"e2ee"}, args...), log.New(io.Discard, "", 0))
	}
	rows, e := run(false, "status")
	if e == nil || explain(e).Reason != "feature_disabled" || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	if _, e = run(false, "open"); e == nil || explain(e).Reason != "feature_disabled" {
		t.Fatal(e)
	}
	launcher := filepath.Join(dir, "xdg-open")
	if e = os.WriteFile(launcher, []byte(`#!/bin/sh
[ "$#" = 1 ] && [ "$1" = https://i.mi.com/drive ] || exit 1
echo ok > "$0.called"
`), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = run(true, "open"); e == nil {
		t.Fatal("demo")
	}
	if _, e = run(false, "open", "extra"); e == nil {
		t.Fatal("extra argument")
	}
	if _, e = os.Stat(launcher + ".called"); !os.IsNotExist(e) {
		t.Fatal("unexpected launch")
	}
	if rows, e = run(false, "open"); e == nil || explain(e).Reason != "feature_disabled" {
		t.Fatal(rows, e)
	}
	if _, e = os.Stat(launcher + ".called"); !os.IsNotExist(e) {
		t.Fatal("disabled feature launched browser", e)
	}
}

func TestE2EERequired(t *testing.T) {
	api := &drive.APIError{Endpoint: "/drive/v2/user/files/create", Code: 11010, Reason: "user have open e2ee, but have no encryptInfo in params"}
	if explain(api).Reason != "e2ee_required" {
		t.Fatal("missing E2EE diagnosis")
	}
	api.Reason = ""
	api.Description = "需要上传加密信息"
	if explain(api).Reason != "e2ee_required" {
		t.Fatal("missing description fallback")
	}
	api.Endpoint = "/drive/v2/user/records/filemanager"
	if explain(api).Reason != "" {
		t.Fatal("incorrect diagnosis for filemanager")
	}
}

func TestPrivateRotation(t *testing.T) {
	w := rollingLog{path: filepath.Join(t.TempDir(), "debug.log")}
	if e := w.open(); e != nil {
		t.Fatal(e)
	}
	defer func() { w.file.Close() }()
	for i := 0; i < 3; i++ {
		if _, e := w.Write(make([]byte, 2<<20)); e != nil {
			t.Fatal(e)
		}
	}
	for _, suffix := range []string{"", ".1", ".2"} {
		st, e := os.Stat(w.path + suffix)
		if e != nil || st.Mode().Perm() != 0600 {
			t.Fatal(suffix, e)
		}
	}
}

func (m mockHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return m(r), nil }
func use(t *testing.T, rt http.RoundTripper) *bytes.Buffer {
	old := http.DefaultTransport
	buf := new(bytes.Buffer)
	http.DefaultTransport = trace{rt, log.New(buf, "", 0)}
	t.Cleanup(func() { http.DefaultTransport = old })
	return buf
}
func TestListEncryption(t *testing.T) {
	var calls atomic.Int32
	use(t, mockHTTP(func(r *http.Request) *http.Response {
		if endpoint(r.URL.Path) == "folders/children" {
			return response(result{"code": 0, "data": result{"records": []result{{"id": "1", "type": "folder"}, {"id": "2"}, {"id": "3"}, {"id": "4"}}}})
		}
		calls.Add(1)
		switch filepath.Base(r.URL.Path) {
		case "2":
			return response(result{"code": 0, "data": result{"id": "2", "encryptInfo": result{"key": "private"}}})
		case "3":
			return response(result{"code": 0, "data": result{"id": "3"}})
		default:
			return response(result{"code": 11002})
		}
	}))
	for _, fast := range []bool{true, false} {
		rows, e := execute(context.Background(), options{demo: true, fast: fast}, []string{"ls"}, log.New(io.Discard, "", 0))
		if e != nil || len(rows) != 4 {
			t.Fatal(e, rows)
		}
		for i, want := range []any{nil, true, false, nil} {
			v, ok := rows[i]["has_encrypt_info"]
			if ok != (!fast && i != 0) || ok && v != want {
				t.Fatal(rows)
			}
		}
		if fast && calls.Load() != 0 {
			t.Fatal("unexpected detail request")
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestDemo(t *testing.T) {
	use(t, demo{})
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	os.WriteFile(path, []byte("untouched"), 0600)
	for _, a := range [][]string{{"ls", "/工作文档"}, {"info", "id:1002"}, {"quota"}, {"search", "示例"}} {
		rows, e := execute(context.Background(), options{demo: true, dir: dir}, a, log.New(io.Discard, "", 0))
		if e != nil || len(rows) != 1 {
			t.Fatal(a, e, rows)
		}
	}
	for _, a := range [][]string{{"logout"}, {"rm", "/"}, {"ls", "/.."}, {"trash", "purge", "123"}} {
		_, e := execute(context.Background(), options{demo: true, dir: dir}, a, log.New(io.Discard, "", 0))
		if e == nil {
			t.Fatal(a)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "untouched" {
		t.Fatal("demo changed credentials")
	}
}
func TestOptions(t *testing.T) {
	o, a, e := parse([]string{"--json", "upload", "file", "-d", "--to", "/文档"})
	if e != nil || !o.debug || !o.json || o.to != "/文档" || len(a) != 2 {
		t.Fatal(o, a, e)
	}
	if _, _, e = parse([]string{"rm", "/", "--to", "/dir"}); e == nil {
		t.Fatal("accepted wrong flag")
	}
}

func TestFolderIDResolution(t *testing.T) {
	for _, actualID := range []string{"42", "43"} {
		t.Run(actualID, func(t *testing.T) {
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				switch r.URL.Path {
				case "/drive/v2/user/files/42":
					return response(result{"code": 11002})
				case "/drive/v2/user/records/dir/get":
					return response(result{"code": 0, "data": result{"path": "fixture"}})
				default:
					return response(result{"code": 0, "data": result{"records": []result{{"id": actualID, "name": "fixture", "type": "folder"}}}})
				}
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c, l: log.New(io.Discard, "", 0)}
			f, err := b.resolve("id:42", false)
			if actualID == "42" {
				if err != nil || f.ID != "42" || !f.IsDir() {
					t.Fatal(f, err)
				}
			} else if err == nil {
				t.Fatal("accepted path resolving to different ID")
			}
		})
	}
}
func TestUpload(t *testing.T) {
	for _, tc := range []struct{ reject, batch bool }{{true, false}, {false, false}, {true, true}, {false, true}} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			reject := tc.reject
			dir := t.TempDir()
			src := filepath.Join(dir, "sample.txt")
			content := bytes.Repeat([]byte("x"), (4<<20)+11)
			if e := os.WriteFile(src, content, 0600); e != nil {
				t.Fatal(e)
			}
			const parent = "53019292756870081"
			var blocks atomic.Int32
			var committed bool
			buf := use(t, mockHTTP(func(r *http.Request) *http.Response {
				var data result
				switch endpoint(r.URL.Path) {
				case "files/create":
					var meta struct {
						ParentID string `json:"parentId"`
					}
					if json.Unmarshal([]byte(r.FormValue("data")), &meta) != nil || meta.ParentID != parent {
						t.Error("parent ID lost")
					}
					if reject {
						return response(result{"code": 11010, "description": "https://invalid/?secret=private"})
					}
					data = result{"uploadId": "private", "kss": result{"node_urls": []string{"https://example.invalid"}, "file_meta": "private", "block_metas": []result{{"block_meta": "a"}, {"block_meta": "b"}}}}
				case "upload_block_chunk":
					blocks.Add(1)
					io.Copy(io.Discard, r.Body)
					return response(result{"stat": "BLOCK_COMPLETED", "commit_meta": "private"})
				case "files/commit":
					committed = true
					data = result{"id": "7"}
				default:
					if r.URL.Path != "/drive/v2/user/files/7" {
						t.Errorf("unexpected request")
					}
					data = result{"id": "7", "size": len(content), "parentId": parent, "sha1": fmt.Sprintf("%x", sha1.Sum(content))}
				}
				return response(result{"code": 0, "data": data})
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c, l: log.New(io.Discard, "", 0)}
			if tc.batch {
				b.uploadBatch = newUploadBatchProgress(2, 2*int64(len(content)), map[string]int64{src: int64(len(content))}, options{json: true})
			}
			e := b.upload(src, parent, "")
			if reject {
				if e == nil {
					t.Fatal("should reject")
				}
				p := explain(e)
				if p.Code != 11010 || p.Stage != "files/create" || committed || blocks.Load() != 0 || strings.Contains(p.Message, "移动") || strings.Contains(p.Message, "private") {
					t.Fatal(p)
				}
			} else if e != nil || !committed || blocks.Load() != 2 || len(b.rows) != 1 {
				t.Fatal(e, blocks.Load(), committed)
			}
			if tc.batch {
				want := int64(1)
				if reject {
					want = 0
				}
				if b.uploadBatch.done != want || b.uploadBatch.bytes != want*int64(len(content)) {
					t.Fatal("incorrect batch completion", b.uploadBatch)
				}
			}
			if strings.Contains(buf.String(), "private") {
				t.Fatal("log leak")
			}
		})
	}
}
func TestEncryptedDownload(t *testing.T) {
	for _, encrypted := range []bool{true, false} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			calls := 0
			buf := use(t, mockHTTP(func(r *http.Request) *http.Response {
				if r.URL.Hostname() == "i.mi.com" {
					d := result{"id": "7", "size": 3, "storage": result{"downloadUrl": "https://example.invalid/private"}}
					if encrypted {
						d["encryptInfo"] = result{"marker": "private"}
					}
					return response(result{"code": 0, "data": d})
				}
				calls++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("abc"))}
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c, l: log.New(io.Discard, "", 0)}
			dst := filepath.Join(t.TempDir(), "file")
			e := b.download(&drive.File{ID: "7", Size: 3}, dst, map[string]bool{})
			if encrypted {
				if e == nil || explain(e).Reason != "e2ee_unsupported" || calls != 0 {
					t.Fatal(e, calls)
				}
				if _, e = os.Stat(dst); !os.IsNotExist(e) {
					t.Fatal("unexpected output")
				}
			} else if e != nil || calls != 1 {
				t.Fatal(e, calls)
			}
			if !encrypted && (len(b.rows) != 1 || b.rows[0]["size_verified"] != true || b.rows[0]["sha1_verified"] != false) {
				t.Fatal("download without server SHA-1 must report size-only verification", b.rows)
			}
			if strings.Contains(buf.String(), "private") {
				t.Fatal("metadata leaked")
			}
		})
	}
}
func TestSafeDownload(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file")
	f := &drive.File{Size: 3, SHA1: fmt.Sprintf("%x", sha1.Sum([]byte("abc")))}
	if e := saveFile(strings.NewReader("abc"), f, p, false); e != nil {
		t.Fatal(e)
	}
	if saveFile(strings.NewReader("abc"), f, p, false) == nil {
		t.Fatal("overwrite")
	}
	for _, s := range []string{"ab", "abd", "abcd"} {
		want := "size_mismatch"
		if len(s) == 3 {
			want = "sha1_mismatch"
		}
		if e := saveFile(strings.NewReader(s), f, p, true); e == nil || explain(e).Reason != want {
			t.Fatal(s)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "abc" {
		t.Fatal("original damaged")
	}
}
