package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestShellSearchPattern(t *testing.T) {
	for _, tt := range []struct{ pattern, query string }{
		{"*.apk", ".apk"}, {"App*.APK", ".APK"}, {"a?bc*", "bc"}, {"apk", "apk"},
	} {
		got, err := shellSearchQuery(tt.pattern)
		if err != nil || got != tt.query {
			t.Fatal(tt, got, err)
		}
	}
	for _, pattern := range []string{"*", "??", "a[bc]*", "dir/*.apk"} {
		if _, err := shellSearchQuery(pattern); err == nil {
			t.Fatal("accepted invalid pattern", pattern)
		}
	}
	rows := shellSearchResults([]result{
		{"id": "1", "name": "a.apk", "type": drive.TypeFolder},
		{"id": "2", "name": "b.APK", "type": drive.TypeOther},
		{"id": "3", "name": "c.apk.bak", "type": drive.TypeOther},
	}, "*.apk")
	if len(rows) != 1 || rows[0]["id"] != "2" || rows[0]["selection"] != 1 {
		t.Fatal(rows)
	}
}

func TestShellDownloadSelection(t *testing.T) {
	rows := []result{
		{"id": "11", "name": "a.apk"}, {"id": "12", "name": "b.apk"},
		{"id": "13", "name": "c.apk"}, {"id": "14", "name": "d.apk"},
	}
	for _, tt := range []struct{ in, want []string }{
		{[]string{"download", "@all"}, []string{"download", "id:11", "id:12", "id:13", "id:14"}},
		{[]string{"download", "@1,3-4", "@3"}, []string{"download", "id:11", "id:13", "id:14"}},
		{[]string{"download", "./@file"}, []string{"download", "./@file"}},
	} {
		got, err := shellDownloadSelection(tt.in, rows)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Fatal(tt.in, got, err)
		}
	}
	for _, spec := range []string{"@", "@0", "@5", "@-1", "@2-1", "@1-999999999", "@1-2-3", "@1,", "@all,1"} {
		if _, err := shellDownloadSelection([]string{"download", spec}, rows); err == nil {
			t.Fatal("accepted invalid selection", spec)
		}
	}
	if _, err := shellDownloadSelection([]string{"download", "@all"}, nil); err == nil {
		t.Fatal("accepted empty selection")
	}
	rows[1]["name"] = "a.apk"
	if _, err := shellDownloadSelection([]string{"download", "@all"}, rows); err == nil {
		t.Fatal("accepted colliding filenames")
	}
}

func TestShellSearchDownloadAll(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(auth, []byte(`{"userId":"1","serviceToken":"offline"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var downloaded []string
	use(t, mockHTTP(func(r *http.Request) *http.Response {
		if r.URL.Host == "storage.example" {
			downloaded = append(downloaded, r.URL.Path)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("apk"))}
		}
		if strings.HasSuffix(r.URL.Path, "/search") {
			if r.URL.Query().Get("queryString") != ".apk" {
				t.Error("glob sent unfiltered to server")
			}
			if r.URL.Query().Get("pageNo") == "1" {
				return response(result{"code": 0, "data": result{"records": []result{
					{"id": "11", "name": "a.apk", "type": "other", "size": 3},
					{"id": "99", "name": "backup.apk.bak", "type": "other", "size": 3},
				}, "hasMore": true}})
			}
			return response(result{"code": 0, "data": result{"records": []result{
				{"id": "12", "name": "b.APK", "type": "other", "size": 3},
			}, "hasMore": false}})
		}
		id := filepath.Base(r.URL.Path)
		name := "a.apk"
		if id == "12" {
			name = "b.APK"
		}
		return response(result{"code": 0, "data": result{"id": id, "name": name, "type": "other", "size": 3,
			"storage": result{"downloadUrl": "https://storage.example/" + id}}})
	}))
	var out, errOut bytes.Buffer
	input := "search *.apk\nlpwd\ndownload @all -O " + dir + "\nsearch *\ndownload @all\nexit\n"
	err := runShell(context.Background(), options{dir: dir}, log.New(io.Discard, "", 0), strings.NewReader(input), &out, &errOut)
	if err != nil || !reflect.DeepEqual(downloaded, []string{"/11", "/12"}) {
		t.Fatal(err, downloaded, out.String(), errOut.String())
	}
	for _, name := range []string{"a.apk", "b.APK"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != "apk" {
			t.Fatal(name, string(data), err)
		}
	}
	if !strings.Contains(out.String(), "@2\t12") || !strings.Contains(errOut.String(), "没有可选搜索结果") {
		t.Fatal(out.String(), errOut.String())
	}
}
