package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func TestAllPages(t *testing.T) {
	for _, cmd := range []string{"ls", "search", "trash"} {
		t.Run(cmd, func(t *testing.T) {
			calls := 0
			use(t, mockHTTP(func(r *http.Request) *http.Response {
				calls++
				if calls > 2 {
					t.Fatal("unexpected extra page")
				}
				data := result{}
				if cmd == "trash" {
					want := ""
					if calls == 2 {
						want = "next"
					}
					if r.URL.Query().Get("cursor") != want {
						t.Error("wrong cursor")
					}
					data = result{"list": []result{{"id": strconv.Itoa(calls), "name": "fixture", "type": "other"}}, "hasMore": calls == 1, "cursor": "next"}
				} else {
					if r.URL.Query().Get("pageNo") != strconv.Itoa(calls) {
						t.Error("wrong page number")
					}
					data = result{"records": []result{{"id": strconv.Itoa(calls), "name": "fixture", "type": "other"}}, "hasMore": calls == 1}
				}
				return response(result{"code": 0, "data": data})
			}))
			a := []string{cmd}
			if cmd == "search" {
				a = append(a, "fixture")
			}
			rows, err := execute(context.Background(), options{demo: true, fast: true}, a, log.New(io.Discard, "", 0))
			if err != nil || len(rows) != 2 || calls != 2 {
				t.Fatal(rows, err, calls)
			}
		})
	}
}

func TestCredentialSaveContract(t *testing.T) {
	dir := t.TempDir()
	s := store{FileStore: drive.FileStore{Path: filepath.Join(dir, "nested", "auth.json")}}
	want := drive.Credentials{UserID: "test-user", ServiceToken: "fixture-token"}
	if err := s.Save(&want); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(s.Path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	got, err := s.Load()
	if err != nil || got.UserID != want.UserID || got.ServiceToken != want.ServiceToken {
		t.Fatal("credential roundtrip failed", err)
	}
}

func TestShellCanceledAndEOF(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runShell(ctx, options{}, log.New(io.Discard, "", 0), &emptyReader{}, io.Discard, io.Discard); err != context.Canceled {
		t.Fatal(err)
	}
	if err := runShell(context.Background(), options{}, log.New(io.Discard, "", 0), &emptyReader{}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

type emptyReader struct{}

func (*emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestMissingExpiry(t *testing.T) {
	use(t, mockHTTP(func(r *http.Request) *http.Response {
		return response(result{"code": 0, "data": result{"id": "7", "storage": result{"downloadUrl": "https://example.invalid/file"}}})
	}))
	c := drive.NewClient(drive.WithStore(store{offline: true}))
	defer c.Close()
	b := app{ctx: context.Background(), c: c, l: log.New(io.Discard, "", 0)}
	if err := b.downloadLink("id:7"); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(b.rows[0])
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if json.Unmarshal(encoded, &row) != nil || row["expires_at"] != nil {
		t.Fatal(string(encoded))
	}
}
