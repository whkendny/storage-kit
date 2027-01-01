package conformance

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/storage-kit/storage-kit/go/storagekit"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

type noopBackend struct {
	caps  storagekit.Capabilities
	calls atomic.Int64
}

func (n *noopBackend) Put(context.Context, string, io.Reader, storagekit.PutParams) (storagekit.ObjectInfo, error) {
	n.calls.Add(1)
	return storagekit.ObjectInfo{}, nil
}
func (n *noopBackend) Get(context.Context, string, storagekit.GetParams) (io.ReadCloser, error) {
	n.calls.Add(1)
	return io.NopCloser(strings.NewReader("")), nil
}
func (n *noopBackend) Stat(context.Context, string) (storagekit.ObjectInfo, error) {
	n.calls.Add(1)
	return storagekit.ObjectInfo{}, nil
}
func (n *noopBackend) List(context.Context, string, storagekit.ListParams) (storagekit.ListPage, error) {
	n.calls.Add(1)
	return storagekit.ListPage{}, nil
}
func (n *noopBackend) Copy(context.Context, string, string, storagekit.CopyParams) error {
	n.calls.Add(1)
	return nil
}
func (n *noopBackend) Delete(context.Context, string) error {
	n.calls.Add(1)
	return nil
}
func (n *noopBackend) PresignGet(context.Context, string, time.Duration) (storagekit.PresignedRequest, error) {
	n.calls.Add(1)
	return storagekit.PresignedRequest{}, nil
}
func (n *noopBackend) PresignPut(context.Context, string, time.Duration, storagekit.PutParams) (storagekit.PresignedRequest, error) {
	n.calls.Add(1)
	return storagekit.PresignedRequest{}, nil
}
func (n *noopBackend) Capabilities() storagekit.Capabilities { return n.caps }
func (n *noopBackend) Close() error                          { return nil }
func (n *noopBackend) Raw() any                              { return n }

func cappedStore(t *testing.T, caps map[storagekit.Capability]bool) (storagekit.Store, *atomic.Int64) {
	t.Helper()
	b := &noopBackend{caps: storagekit.NewCapabilities("csp", "cos", "declared", caps)}
	s, err := storagekit.NewStore(fsConfig(), b)
	must(t, err)
	return s, &b.calls
}

type faultBackend struct {
	caps storagekit.Capabilities
	seq  []error
	calls int
}

func (f *faultBackend) next() error {
	if f.calls < len(f.seq) {
		err := f.seq[f.calls]
		f.calls++
		return err
	}
	f.calls++
	return nil
}

func (f *faultBackend) Put(ctx context.Context, key string, body io.Reader, p storagekit.PutParams) (storagekit.ObjectInfo, error) {
	return storagekit.ObjectInfo{Key: key, Size: 2, ETag: "e"}, f.next()
}
func (f *faultBackend) Get(ctx context.Context, key string, p storagekit.GetParams) (io.ReadCloser, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader("ok")), nil
}
func (f *faultBackend) Stat(ctx context.Context, key string) (storagekit.ObjectInfo, error) {
	return storagekit.ObjectInfo{Key: key}, f.next()
}
func (f *faultBackend) List(ctx context.Context, prefix string, p storagekit.ListParams) (storagekit.ListPage, error) {
	return storagekit.ListPage{}, f.next()
}
func (f *faultBackend) Copy(ctx context.Context, src, dst string, p storagekit.CopyParams) error {
	return f.next()
}
func (f *faultBackend) Delete(ctx context.Context, key string) error { return f.next() }
func (f *faultBackend) PresignGet(ctx context.Context, key string, ttl time.Duration) (storagekit.PresignedRequest, error) {
	return storagekit.PresignedRequest{}, f.next()
}
func (f *faultBackend) PresignPut(ctx context.Context, key string, ttl time.Duration, p storagekit.PutParams) (storagekit.PresignedRequest, error) {
	return storagekit.PresignedRequest{}, f.next()
}
func (f *faultBackend) Capabilities() storagekit.Capabilities { return f.caps }
func (f *faultBackend) Close() error                          { return nil }
func (f *faultBackend) Raw() any                              { return f }

type blockingFaultBackend struct {
	faultBackend
}

func (b *blockingFaultBackend) Get(ctx context.Context, key string, p storagekit.GetParams) (io.ReadCloser, error) {
	b.calls++
	<-ctx.Done()
	return nil, storagekit.NewError(storagekit.Timeout, "fs", "Get", key, ctx.Err())
}

func newFaultStore(t *testing.T, f storagekit.Backend) storagekit.Store {
	t.Helper()
	s, err := storagekit.NewStore(fsConfig(), f, storagekit.WithRetryPolicy(3, 2*time.Millisecond, 10*time.Millisecond))
	must(t, err)
	return s
}
