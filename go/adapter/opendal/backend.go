package opendal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	od "github.com/apache/opendal/bindings/go"
	"github.com/storage-kit/storage-kit/go/storagekit"
)

type backend struct {
	op       *od.Operator
	provider string
	scheme   string
	caps     storagekit.Capabilities
}

func (b *backend) Capabilities() storagekit.Capabilities { return b.caps }
func (b *backend) Raw() any                              { return b.op }
func (b *backend) Close() error                          { b.op.Close(); return nil }

func (b *backend) Put(ctx context.Context, key string, body io.Reader, p storagekit.PutParams) (storagekit.ObjectInfo, error) {
	opts := b.writeOptions(p)
	if b.caps.Supports(storagekit.CapWriteMultipart) && p.PartSize > 0 {
		if sized, ok := body.(interface{ Size() int64 }); !ok || sized.Size() >= storagekit.MultipartThreshold {
			opts = append(opts, od.WriteWithChunk(uint(p.PartSize)), od.WriteWithConcurrent(uint(max(1, p.Concurrency))))
		}
	}
	w, err := b.op.Writer(ctx, key, opts...)
	if err != nil {
		return storagekit.ObjectInfo{}, mapError(err, b.provider, "Put", key)
	}
	if body != nil {
		buf := make([]byte, 256*1024)
		reader := struct{ io.Reader }{Reader: body}
		writer := struct{ io.Writer }{Writer: w}
		if _, err := io.CopyBuffer(writer, reader, buf); err != nil {
			_ = w.Abort(context.Background())
			return storagekit.ObjectInfo{}, mapError(err, b.provider, "Put", key)
		}
	}
	meta, err := w.Close(ctx)
	if err != nil {
		return storagekit.ObjectInfo{}, mapError(err, b.provider, "Put", key)
	}
	return objectInfo(key, meta), nil
}

func (b *backend) writeOptions(p storagekit.PutParams) []od.WithWriteFn {
	var opts []od.WithWriteFn
	if p.ContentType != "" {
		opts = append(opts, od.WriteWithContentType(p.ContentType))
	}
	if p.IfNotExists {
		opts = append(opts, od.WriteWithIfNotExists(true))
	}
	if len(p.Metadata) > 0 {
		opts = append(opts, od.WriteWithUserMetadata(p.Metadata))
	}
	return opts
}

type limitedReadCloser struct {
	reader io.Reader
	closer io.Closer
}

func (l *limitedReadCloser) Read(p []byte) (int, error) { return l.reader.Read(p) }
func (l *limitedReadCloser) Close() error               { return l.closer.Close() }

func (b *backend) Get(ctx context.Context, key string, p storagekit.GetParams) (io.ReadCloser, error) {
	// OpenDAL's Reader surfaces NotFound on the first Read rather than at open;
	// Stat up front ensures Get itself returns the normalized error.
	if _, err := b.op.Stat(ctx, key); err != nil {
		return nil, mapError(err, b.provider, "Get", key)
	}
	r, err := b.op.Reader(ctx, key)
	if err != nil {
		return nil, mapError(err, b.provider, "Get", key)
	}
	if p.Offset > 0 {
		if _, err := r.Seek(int64(p.Offset), io.SeekStart); err != nil {
			_ = r.Close()
			return nil, mapError(err, b.provider, "Get", key)
		}
	}
	if p.Size > 0 {
		return &limitedReadCloser{reader: io.LimitReader(r, p.Size), closer: r}, nil
	}
	return r, nil
}

func (b *backend) Stat(ctx context.Context, key string) (storagekit.ObjectInfo, error) {
	meta, err := b.op.Stat(ctx, key)
	if err != nil {
		return storagekit.ObjectInfo{}, mapError(err, b.provider, "Stat", key)
	}
	return objectInfo(key, meta), nil
}

func (b *backend) List(ctx context.Context, prefix string, p storagekit.ListParams) (storagekit.ListPage, error) {
	var opts []od.WithListFn
	if p.Recursive {
		opts = append(opts, od.ListWithRecursive(true))
	}
	if p.Token != "" {
		opts = append(opts, od.ListWithStartAfter(p.Token))
	}
	lister, err := b.op.List(ctx, prefix, opts...)
	if err != nil {
		return storagekit.ListPage{}, mapError(err, b.provider, "List", prefix)
	}
	defer lister.Close()
	items := make([]storagekit.ObjectInfo, 0, min(p.PageSize, 1024))
	var next string
	for lister.Next(ctx) {
		entry := lister.Entry()
		if entry == nil {
			continue
		}
		path := entry.Path()
		if strings.HasSuffix(path, "/") || path == "/" {
			continue
		}
		meta := entry.Metadata()
		if meta != nil && meta.IsDir() {
			continue
		}
		if len(items) >= p.PageSize {
			// An extra entry exists: resume from the last returned key
			// (S3 start-after is exclusive).
			next = items[len(items)-1].Key
			break
		}
		items = append(items, objectInfo(path, meta))
	}
	if err := lister.Error(); err != nil {
		return storagekit.ListPage{}, mapError(err, b.provider, "List", prefix)
	}
	return storagekit.ListPage{Items: items, NextToken: next}, nil
}

func (b *backend) Copy(ctx context.Context, src, dst string, _ storagekit.CopyParams) error {
	if err := b.op.Copy(ctx, src, dst); err != nil {
		return mapError(err, b.provider, "Copy", src)
	}
	return nil
}

func (b *backend) Delete(ctx context.Context, key string) error {
	if err := b.op.Delete(ctx, key); err != nil {
		return mapError(err, b.provider, "Delete", key)
	}
	return nil
}

func (b *backend) PresignGet(ctx context.Context, key string, ttl time.Duration) (storagekit.PresignedRequest, error) {
	req, err := b.op.PresignRead(ctx, key, ttl)
	if err != nil {
		return storagekit.PresignedRequest{}, mapError(err, b.provider, "PresignGet", key)
	}
	return presigned(req, ttl), nil
}

func (b *backend) PresignPut(ctx context.Context, key string, ttl time.Duration, p storagekit.PutParams) (storagekit.PresignedRequest, error) {
	var opts []od.WithWriteFn
	if p.ContentType != "" {
		opts = append(opts, od.WriteWithContentType(p.ContentType))
	}
	req, err := b.op.PresignWrite(ctx, key, ttl, opts...)
	if err != nil {
		return storagekit.PresignedRequest{}, mapError(err, b.provider, "PresignPut", key)
	}
	return presigned(req, ttl), nil
}

func presigned(req *http.Request, ttl time.Duration) storagekit.PresignedRequest {
	out := storagekit.PresignedRequest{
		Method:    "GET",
		Headers:   map[string]string{},
		ExpiresAt: time.Now().Add(ttl).UTC(),
	}
	if req == nil {
		return out
	}
	out.Method = req.Method
	if req.URL != nil {
		out.URL = req.URL.String()
	}
	for k, v := range req.Header {
		if len(v) > 0 {
			out.Headers[k] = v[0]
		}
	}
	return out
}

func objectInfo(key string, meta *od.Metadata) storagekit.ObjectInfo {
	info := storagekit.ObjectInfo{Key: key}
	if meta == nil {
		return info
	}
	info.Size = int64(meta.ContentLength())
	if v, ok := meta.ETag(); ok && v != "" {
		info.ETag = v
	} else {
		// ETag is opaque; local backends without one receive a stable placeholder.
		info.ETag = "opendal"
	}
	if v, ok := meta.ContentType(); ok {
		info.ContentType = v
	}
	info.LastModified = meta.LastModified().UTC()
	if m := meta.UserMetadata(); len(m) > 0 {
		info.Metadata = m
	}
	return info
}

func mapError(err error, provider, op, key string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return storagekit.NewError(storagekit.Cancelled, provider, op, key, err)
	}
	var odErr *od.Error
	if errors.As(err, &odErr) {
		codeName := odCodeName(odErr.Code())
		be := &storagekit.BackendCodeError{CodeName: codeName, Message: odErr.Message()}
		return storagekit.Normalize(be, provider, op, key)
	}
	return storagekit.Normalize(err, provider, op, key)
}

func odCodeName(code od.ErrorCode) string {
	switch code {
	case od.CodeNotFound:
		return "NotFound"
	case od.CodePermissioDenied:
		return "PermissionDenied"
	case od.CodeConfigInvalid:
		return "ConfigInvalid"
	case od.CodeAlreadyExists:
		return "AlreadyExists"
	case od.CodeRateLimited:
		return "RateLimited"
	case od.CodeConditionNotMatch:
		return "ConditionNotMatch"
	case od.CodeUnsupported:
		return "Unsupported"
	case od.CodeIsADirectory:
		return "IsADirectory"
	case od.CodeNotADirectory:
		return "NotADirectory"
	case od.CodeIsSameFile:
		return "IsSameFile"
	case od.CodeRangeNotSatisfied:
		return "RangeNotSatisfied"
	case od.CodeConflict:
		return "Conflict"
	case od.CodeCancelled:
		return "Cancelled"
	case od.CodeChecksumMismatch:
		return "ChecksumMismatch"
	case od.CodeUnexpected:
		return "Unexpected"
	default:
		return fmt.Sprintf("Unexpected(%d)", int32(code))
	}
}
