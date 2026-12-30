package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"reflect"
	"strings"
	"testing"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestTree(t *testing.T) {
	for _, tt := range []struct {
		name     string
		depth    int
		dirs     bool
		want     string
		requests []string
	}{
		{"full", 3, false, "/\n├── a/\n├── docs/\n│   ├── sub/\n│   │   └── deep.txt\n│   └── app.apk\n└── z.txt\n\n3 个目录，3 个文件（最多 3 层；仅统计已显示项目）\n", []string{"0:1", "0:2", "11:1", "10:1", "12:1"}},
		{"depth", 1, false, "/\n├── a/\n├── docs/\n└── z.txt\n\n2 个目录，1 个文件（最多 1 层；仅统计已显示项目）\n", []string{"0:1", "0:2"}},
		{"dirs", 3, true, "/\n├── a/\n└── docs/\n    └── sub/\n\n3 个目录，0 个文件（最多 3 层；仅统计已显示项目）\n", []string{"0:1", "0:2", "11:1", "10:1", "12:1"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests []string
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				if r.Method != "GET" || r.URL.Path != "/drive/v2/user/folders/children" {
					t.Fatalf("tree must only list directories: %s %s", r.Method, r.URL.Path)
				}
				parent, page := r.URL.Query().Get("parentId"), r.URL.Query().Get("pageNo")
				requests = append(requests, parent+":"+page)
				var records []result
				more := false
				switch parent + ":" + page {
				case "0:1":
					records = []result{{"id": "20", "name": "z.txt", "type": "doc"}, {"id": "10", "name": "docs", "type": "folder"}}
					more = true
				case "0:2":
					records = []result{{"id": "11", "name": "a", "type": "folder"}}
				case "10:1":
					records = []result{{"id": "21", "name": "app.apk", "type": "other"}, {"id": "12", "name": "sub", "type": "folder"}}
				case "12:1":
					records = []result{{"id": "22", "name": "deep.txt", "type": "doc"}}
				}
				return response(result{"code": 0, "data": result{"records": records, "hasMore": more}})
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c, o: options{treeDepth: tt.depth, treeDirs: tt.dirs}}
			if err := b.tree("/"); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			shellPrint(&out, "tree", b.rows, nil, false, "human")
			if out.String() != tt.want || !reflect.DeepEqual(requests, tt.requests) {
				t.Fatalf("output:\n%s\nrequests: %v", out.String(), requests)
			}
			if tt.depth == 1 && b.rows[1]["depth_limited"] != true {
				t.Fatal("depth limit missing from directory metadata")
			}
			out.Reset()
			shellPrint(&out, "tree", b.rows, nil, true, "human")
			if !strings.Contains(out.String(), `"depth":0`) || !strings.Contains(out.String(), `"action":"tree_summary"`) {
				t.Fatal(out.String())
			}
		})
	}
}

func TestTreeFailureAndCycle(t *testing.T) {
	for _, mode := range []string{"failure", "cycle", "empty"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				calls++
				if calls > 2 {
					t.Fatal("tree did not stop")
				}
				if mode == "failure" && calls == 2 {
					return response(result{"code": 10000, "description": "unavailable"})
				}
				records := []result{{"id": "10", "name": "docs", "type": "folder"}}
				if mode == "cycle" {
					records[0]["id"] = "0"
				}
				if mode == "empty" {
					records = nil
				}
				return response(result{"code": 0, "data": result{"records": records}})
			}))
			c := drive.NewClient(drive.WithStore(store{offline: true}))
			defer c.Close()
			b := app{ctx: context.Background(), c: c}
			err := b.tree("/")
			if mode == "empty" {
				if err != nil || len(b.rows) != 2 || b.rows[1]["directories"] != 0 {
					t.Fatal(err, b.rows)
				}
			} else if err == nil || len(b.rows) == 0 || b.rows[len(b.rows)-1]["action"] == "tree_summary" {
				t.Fatal("incomplete tree reported as success", err, b.rows)
			}
		})
	}
}

func TestTreeParseAndShell(t *testing.T) {
	for _, args := range [][]string{{"tree"}, {"tree", "/", "-L", "2", "--dirs-only"}} {
		if _, _, err := parse(args); err != nil {
			t.Fatal(args, err)
		}
	}
	for _, args := range [][]string{{"tree", "-L", "0"}, {"tree", "-L", "257"}, {"ls", "-L", "2"}, {"search", "--dirs-only", "a"}} {
		if _, _, err := parse(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	use(t, demo{})
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), options{demo: true, dir: t.TempDir()}, log.New(io.Discard, "", 0), strings.NewReader("cd 工作文档\ntree\ntree .. -L 1 --dirs-only\nexit\n"), &out, &errOut)
	if err != nil || errOut.Len() != 0 || !strings.Contains(out.String(), "/工作文档\n└── 示例.txt") || !strings.Contains(out.String(), "/\n└── 工作文档/") {
		t.Fatal(err, out.String(), errOut.String())
	}
	for _, name := range []string{"a\nb", "\x1b[31mfile", "tab\tfile"} {
		if strings.ContainsAny(treeLabel(name), "\n\x1b\t") {
			t.Fatal("unsafe tree label", name)
		}
	}
	rows, err := execute(context.Background(), options{demo: true, dir: t.TempDir()}, []string{"tree", "id:1002"}, log.New(io.Discard, "", 0))
	if err == nil || len(rows) != 0 {
		t.Fatal("tree accepted file as directory", rows, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := drive.NewClient(drive.WithStore(store{offline: true}))
	defer c.Close()
	b := app{ctx: ctx, c: c}
	if err := b.tree("/"); err != context.Canceled {
		t.Fatal("tree ignored cancellation", err)
	}
}
