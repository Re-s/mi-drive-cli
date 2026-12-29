package main

import (
	"context"
	"io"
	"syscall"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

type mountAPI interface {
	Quota(context.Context) (*drive.Quota, error)
	List(context.Context, *drive.File) ([]*drive.File, error)
	Get(context.Context, string) (*drive.File, error)
	Open(context.Context, string) (io.ReadCloser, error)
	UploadReaderAt(context.Context, string, string, io.ReaderAt, int64, drive.UploadOptions) (*drive.File, error)
	MakeDir(context.Context, string, string) (*drive.File, error)
	Rename(context.Context, string, string) error
	Move(context.Context, []*drive.File, string) error
	Remove(context.Context, []*drive.File) error
}

// File detail decoding in the SDK does not retain encryption markers. Require
// the transport inspector to have seen an unencrypted detail before exposing
// content or allowing truncation of an existing file.
type mountClient struct{ *drive.Client }

func mountDetailContext(ctx context.Context) (context.Context, context.CancelFunc, *bool) {
	ctx, cancel := context.WithCancel(ctx)
	seen := new(bool)
	ctx = context.WithValue(ctx, detailCheck{}, func(encrypted bool) {
		if encrypted {
			cancel()
		} else {
			*seen = true
		}
	})
	return ctx, cancel, seen
}

func (c mountClient) Get(ctx context.Context, id string) (*drive.File, error) {
	ctx, cancel, seen := mountDetailContext(ctx)
	defer cancel()
	f, err := c.Client.Get(ctx, id)
	if !*seen {
		return nil, syscall.EACCES
	}
	return f, err
}

type mountReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *mountReader) Close() error { defer r.cancel(); return r.ReadCloser.Close() }

func (c mountClient) Open(ctx context.Context, id string) (io.ReadCloser, error) {
	ctx, cancel, seen := mountDetailContext(ctx)
	r, err := c.Client.Open(ctx, id)
	if !*seen || err != nil {
		cancel()
		if r != nil {
			r.Close()
		}
		if !*seen {
			return nil, syscall.EACCES
		}
		return nil, err
	}
	return &mountReader{r, cancel}, nil
}
