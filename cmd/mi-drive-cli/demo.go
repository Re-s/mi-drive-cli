package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// The demo transport has no network fallback and never opens a credential file.
type demo struct{}

func response(v any) *http.Response {
	d, _ := json.Marshal(v)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(d))}
}
func (demo) RoundTrip(r *http.Request) (*http.Response, error) {
	files := []result{{"id": "1001", "parentId": "0", "type": "folder", "name": "工作文档"}, {"id": "1002", "parentId": "1001", "type": "doc", "name": "示例.txt", "size": 42}}
	q := r.URL.Query()
	p := r.URL.Path
	data := result{}
	switch endpoint(p) {
	case "status/alldetail":
		data = result{"totalQuota": 1073741824, "used": 42}
	case "trash":
		data = result{"list": []result{}}
	case "folders/children", "search":
		var rows []result
		for _, f := range files {
			if f["parentId"] == q.Get("parentId") || endpoint(p) == "search" && strings.Contains(f["name"].(string), q.Get("queryString")) {
				rows = append(rows, f)
			}
		}
		data["records"] = rows
	default:
		for _, f := range files {
			if p == "/drive/v2/user/files/"+f["id"].(string) {
				data = f
			}
		}
		if len(data) == 0 {
			return response(result{"code": 11002}), nil
		}
	}
	return response(result{"code": 0, "data": data}), nil
}
