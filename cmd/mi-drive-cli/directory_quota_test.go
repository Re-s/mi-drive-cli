package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestDirectoryQuotaPaginationAndRecursion(t *testing.T) {
	var requests []string
	use(t, mockHTTP(func(r *http.Request) *http.Response {
		if r.Method != "GET" || r.URL.Path != "/drive/v2/user/folders/children" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		key := r.URL.Query().Get("parentId") + ":" + r.URL.Query().Get("pageNo")
		requests = append(requests, key)
		var records []result
		more := false
		switch key {
		case "0:1":
			records = []result{{"id": "1", "type": "doc", "size": 3}}
			more = true
		case "0:2":
			records = []result{{"id": "10", "type": "folder", "size": 999999}}
		case "10:1":
			records = []result{{"id": "2", "type": "video", "size": 5, "encryptInfo": result{"ignored": true}}, {"id": "11", "type": "folder"}}
		case "11:1":
			records = []result{{"id": "3", "type": "other", "size": 7}}
		default:
			t.Fatalf("unexpected directory page %s", key)
		}
		return response(result{"code": 0, "data": result{"records": records, "hasMore": more}})
	}))
	c := drive.NewClient(drive.WithStore(store{offline: true}))
	defer c.Close()
	b := app{ctx: context.Background(), c: c}
	if err := b.dispatch("quota", []string{"/"}); err != nil {
		t.Fatal(err)
	}
	if len(b.rows) != 1 {
		t.Fatal(b.rows)
	}
	r := b.rows[0]
	if r["size"] != int64(15) || r["files"] != int64(3) || r["directories"] != int64(2) || r["complete"] != true {
		t.Fatal(r)
	}
	if !reflect.DeepEqual(requests, []string{"0:1", "0:2", "10:1", "11:1"}) {
		t.Fatal(requests)
	}
	var out bytes.Buffer
	shellPrint(&out, "quota", b.rows, nil, false, "bytes")
	if !strings.Contains(out.String(), "15 B") || !strings.Contains(out.String(), "完整统计") {
		t.Fatal(out.String())
	}
	out.Reset()
	shellPrint(&out, "quota", b.rows, nil, true, "human")
	var envelope struct {
		OK      bool `json:"ok"`
		Results []struct {
			Size     int64 `json:"size"`
			Complete bool  `json:"complete"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil || !envelope.OK || len(envelope.Results) != 1 || envelope.Results[0].Size != 15 || !envelope.Results[0].Complete {
		t.Fatal(err, out.String())
	}
}

func TestDirectoryQuotaIncompleteAndEmpty(t *testing.T) {
	for _, mode := range []string{"failure", "cycle", "duplicate-file", "negative", "overflow", "cancel", "empty"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				calls++
				if calls > 2 {
					t.Fatal("traversal did not stop")
				}
				if calls == 2 && mode == "failure" {
					return response(result{"code": 11002})
				}
				records := []result{{"id": "1", "type": "doc", "size": 3}, {"id": "10", "type": "folder"}}
				switch mode {
				case "cycle":
					records = []result{{"id": "0", "type": "folder"}}
				case "duplicate-file":
					records = append(records, result{"id": "1", "type": "doc", "size": 3})
				case "negative":
					records = []result{{"id": "1", "type": "doc", "size": -1}}
				case "overflow":
					records = []result{{"id": "1", "type": "doc", "size": int64(math.MaxInt64)}, {"id": "2", "type": "doc", "size": 1}}
				case "cancel":
					cancel()
				case "empty":
					records = nil
				}
				return response(result{"code": 0, "data": result{"records": records}})
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: ctx, c: c}
			err := b.directoryQuota("/")
			if len(b.rows) != 1 {
				t.Fatal(err, b.rows)
			}
			if mode == "empty" {
				if err != nil || b.rows[0]["complete"] != true || b.rows[0]["size"] != int64(0) {
					t.Fatal(err, b.rows)
				}
				return
			}
			if err == nil || b.rows[0]["complete"] != false {
				t.Fatal("partial result reported as success", err, b.rows)
			}
			var out bytes.Buffer
			shellPrint(&out, "quota", b.rows, err, false, "human")
			if !strings.Contains(out.String(), "不完整") {
				t.Fatal(out.String())
			}
			out.Reset()
			shellPrint(&out, "quota", b.rows, err, true, "human")
			if !strings.Contains(out.String(), `"ok":false`) || !strings.Contains(out.String(), `"complete":false`) {
				t.Fatal(out.String())
			}
		})
	}
}

func TestDirectoryQuotaShellPathsAndAccountCompatibility(t *testing.T) {
	use(t, demo{})
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), options{demo: true, dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader("cd 工作文档\nquota .\nquota /工作文档\nquota id:1001\nquota\nexit\n"), &out, &errOut)
	if err != nil || errOut.Len() != 0 || strings.Count(out.String(), "文件总大小 42 B") != 3 || !strings.Contains(out.String(), "总量") || !strings.Contains(out.String(), `目录 "/工作文档"`) {
		t.Fatal(err, out.String(), errOut.String())
	}
	logger := log.New(io.Discard, "", 0)
	rows, err := execute(context.Background(), options{demo: true}, []string{"quota", "id:1002"}, logger)
	if err == nil || len(rows) != 0 {
		t.Fatal("accepted file as directory", err, rows)
	}
	if _, err := execute(context.Background(), options{demo: true}, []string{"quota", "/", "/工作文档"}, logger); err == nil {
		t.Fatal("accepted multiple directories")
	}
}
