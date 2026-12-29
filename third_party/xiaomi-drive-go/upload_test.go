package xiaomidrive

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUploadProtocol(t *testing.T) {
	for _, split := range []int64{blockSize, 2 * blockSize, 4 * blockSize} {
		t.Run(strconv.FormatInt(split, 10), func(t *testing.T) {
			data := bytes.Repeat([]byte("x"), int(split)+31)
			size, sum, blocks, err := hashUploadBlocks(bytes.NewReader(data), nil, split, split > blockSize)
			if err != nil {
				t.Fatal(err)
			}
			sp := &spooled{ra: bytes.NewReader(data), size: size, sha1: sum, splitSize: split, blocks: blocks}
			var sent atomic.Int64
			var committed atomic.Bool
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
				bad := func(message string) { t.Error(message); http.Error(w, message, 400) }
				switch r.URL.Path {
				case "/drive/v2/user/files/create":
					if err := r.ParseForm(); err != nil {
						bad(err.Error())
						return
					}
					var kss kssCreate
					if err := json.Unmarshal([]byte(r.Form.Get("kss")), &kss); err != nil {
						bad(err.Error())
						return
					}
					if kss.SplitSize != split || len(kss.BlockInfos) != len(blocks) {
						bad("wrong create layout")
						return
					}
					metas := make([]map[string]any, len(blocks))
					for i, b := range blocks {
						if kss.BlockInfos[i].MerkleSHA1 != b.merkleSHA1 {
							bad("missing/incorrect create Merkle hash")
							return
						}
						metas[i] = map[string]any{"block_meta": strconv.Itoa(i), "is_existed": 0}
					}
					reply(map[string]any{"code": 0, "data": map[string]any{"uploadId": "test-upload", "exists": false, "kss": map[string]any{"node_urls": []string{server.URL}, "file_meta": "test-file", "block_metas": metas}}})
				case "/upload_block_chunk":
					i, err := strconv.Atoi(r.URL.Query().Get("block_meta"))
					if err != nil || i < 0 || i >= len(blocks) {
						bad("invalid block index")
						return
					}
					body, err := io.ReadAll(r.Body)
					b := blocks[i]
					if err != nil || r.ContentLength != b.size || !bytes.Equal(body, data[b.offset:b.offset+b.size]) {
						bad("wrong block content/offset/length")
						return
					}
					sent.Add(int64(len(body)))
					reply(map[string]any{"stat": "BLOCK_COMPLETED", "commit_meta": fmt.Sprintf("commit-%d", i)})
				case "/drive/v2/user/files/commit":
					if err := r.ParseForm(); err != nil {
						bad(err.Error())
						return
					}
					var cm []struct {
						Meta string `json:"commit_meta"`
					}
					if err := json.Unmarshal([]byte(r.Form.Get("commit_metas")), &cm); err != nil || len(cm) != len(blocks) {
						bad("invalid commit metadata")
						return
					}
					for i, m := range cm {
						if m.Meta != fmt.Sprintf("commit-%d", i) {
							bad("commit order mismatch")
							return
						}
					}
					committed.Store(true)
					reply(map[string]any{"code": 0, "data": map[string]any{"id": "123"}})
				case "/drive/v2/user/files/123":
					reply(map[string]any{"code": 0, "data": map[string]any{"id": "123", "name": "test.zip", "size": size, "sha1": sum}})
				default:
					bad("unexpected request")
				}
			}))
			defer server.Close()
			c := NewClient()
			defer c.Close()
			c.s.creds = Credentials{UserID: "test", ServiceToken: "test"}
			c.s.http = &http.Client{Transport: uploadTestTransport{server: server.URL}}
			f, err := c.uploadSpooled(context.Background(), "0", "test.zip", sp, UploadOptions{Concurrency: 2})
			if err != nil || f == nil || f.SHA1 != sum || sent.Load() != size || !committed.Load() {
				t.Fatalf("upload/commit failed: %v, bytes=%d", err, sent.Load())
			}
		})
	}
}

type uploadTestTransport struct{ server string }

func (tr uploadTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	u := *r.URL
	base, err := http.NewRequest(http.MethodGet, tr.server, nil)
	if err != nil {
		return nil, err
	}
	u.Scheme, u.Host = base.URL.Scheme, base.URL.Host
	r.URL = &u
	return http.DefaultTransport.RoundTrip(r)
}

func TestUploadBlockSize(t *testing.T) {
	for _, tt := range []struct{ size, want int64 }{
		{0, 4 << 20}, {1, 4 << 20}, {(4 << 30) - 1, 4 << 20},
		{4 << 30, 8 << 20}, {(25 << 30) - 1, 8 << 20},
		{25 << 30, 16 << 20}, {50 << 30, 16 << 20},
	} {
		if got := UploadBlockSize(tt.size); got != tt.want {
			t.Errorf("size %d: got %d, want %d", tt.size, got, tt.want)
		}
	}
}

func TestBlockMerkleSHA1(t *testing.T) {
	// Explicit tree shapes, independent of production iteration/partition code.
	leaf := func(b []byte) []byte { h := sha1.Sum(b); return h[:] }
	parent := func(a, b []byte) []byte {
		return leaf(append(append([]byte(nil), a...), b...))
	}
	data := make([]byte, 4*blockSize)
	for i := range data {
		data[i] = byte(i/blockSize + 1)
	}
	a, b := leaf(data[:blockSize]), leaf(data[blockSize:2*blockSize])
	c, d := leaf(data[2*blockSize:3*blockSize]), leaf(data[3*blockSize:])
	for _, tt := range []struct {
		name  string
		size  int
		split int64
		want  []byte
	}{
		{"8/full", 2 * blockSize, 2 * blockSize, parent(a, b)},
		{"8/one-leaf", blockSize, 2 * blockSize, parent(a, nil)},
		{"8/short", 17, 2 * blockSize, parent(leaf(data[:17]), nil)},
		{"8/partial-second", blockSize + 17, 2 * blockSize, parent(a, leaf(data[blockSize:blockSize+17]))},
		{"16/full", 4 * blockSize, 4 * blockSize, parent(parent(a, b), parent(c, d))},
		{"16/three-leaves", 3 * blockSize, 4 * blockSize, parent(parent(a, b), parent(c, nil))},
		{"16/one-leaf", blockSize, 4 * blockSize, parent(parent(a, nil), nil)},
		{"16/short", 1, 4 * blockSize, parent(parent(leaf(data[:1]), nil), nil)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := blockMerkleSHA1(data[:tt.size], tt.split); got != hex.EncodeToString(tt.want) {
				t.Fatalf("got %s, want %x", got, tt.want)
			}
		})
	}
}

func TestHashUploadBlocks(t *testing.T) {
	data := bytes.Repeat([]byte("abcde"), (2*blockSize+23)/5)
	for _, split := range []int64{blockSize, 2 * blockSize, 4 * blockSize} {
		for _, merkle := range []bool{false, true} {
			var spool bytes.Buffer
			size, sum, blocks, err := hashUploadBlocks(bytes.NewReader(data), &spool, split, merkle)
			if err != nil || size != int64(len(data)) || sum != fmt.Sprintf("%x", sha1.Sum(data)) || !bytes.Equal(spool.Bytes(), data) {
				t.Fatalf("hash/spool mismatch: %d %s %v", size, sum, err)
			}
			if len(blocks) != int((size+split-1)/split) {
				t.Fatal("wrong block count")
			}
			var offset int64
			for _, b := range blocks {
				chunk := data[offset : offset+b.size]
				if b.offset != offset || b.sha1 != fmt.Sprintf("%x", sha1.Sum(chunk)) || b.md5 != fmt.Sprintf("%x", md5.Sum(chunk)) {
					t.Fatal("block offset/hash mismatch")
				}
				if merkle && b.merkleSHA1 != blockMerkleSHA1(chunk, split) || !merkle && b.merkleSHA1 != "" {
					t.Fatal("merkle mismatch")
				}
				encoded, err := json.Marshal(kssBlockInfo{SHA1: b.sha1, MD5: b.md5, Size: b.size, MerkleSHA1: b.merkleSHA1})
				if err != nil || bytes.Contains(encoded, []byte(`"merkleSha1"`)) != merkle {
					t.Fatal(string(encoded), err)
				}
				offset += b.size
			}
			if offset != size {
				t.Fatal("wrong total block size")
			}
		}
	}
}

func TestSpoolAndReaderAt(t *testing.T) {
	data := bytes.Repeat([]byte("x"), blockSize+17)
	sp, err := spoolContent(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer sp.cleanup()
	if sp.splitSize != blockSize || sp.size != int64(len(data)) || len(sp.blocks) != 2 {
		t.Fatal("invalid spool")
	}
	buf, err := io.ReadAll(io.NewSectionReader(sp.ra, 0, sp.size))
	if err != nil || !bytes.Equal(buf, data) {
		t.Fatal("spool content mismatch", err)
	}
	path := sp.ra.(*os.File).Name()
	sp.cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("spool not cleaned up", err)
	}
	if _, err := hashReaderAt(bytes.NewReader(data), int64(len(data)+1)); err == nil {
		t.Fatal("accepted short source")
	}
	sp, err = spoolContent(strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	defer sp.cleanup()
	if sp.size != 0 || len(sp.blocks) != 0 {
		t.Fatal("empty spool")
	}
}
