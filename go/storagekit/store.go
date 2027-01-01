package storagekit

import (
	"context"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type store struct {
	cfg     StoreConfig
	backend Backend
	caps    Capabilities
	co      coreOptions
	closed  atomic.Bool
}

func (s *store) Capabilities() Capabilities { return s.caps }

func (s *store) Raw() any { return s.backend.Raw() }

func (s *store) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	return Normalize(s.backend.Close(), s.cfg.Provider, "Close", "")
}

func (s *store) checkOpen(op string) error {
	if s.closed.Load() {
		return NewError(Closed, s.cfg.Provider, op, "", nil)
	}
	return nil
}

func (s *store) require(cap Capability, op, key string) error {
	if !s.caps.Supports(cap) {
		return NewError(Unsupported, s.cfg.Provider, op, key, errString("capability "+string(cap)+" not supported"))
	}
	return nil
}

func (s *store) clock() time.Time {
	if s.co.clock != nil {
		return s.co.clock()
	}
	return time.Now()
}

func (s *store) retry(ctx context.Context, op, key string, idempotent bool, reset func() error, fn func(int) error) (int, error) {
	return DoRetry(ctx, s.cfg.Provider, op, key, s.co.maxAttempts, s.co.baseDelay, s.co.maxDelay,
		s.co.multiplier, s.co.retryAfterFn, idempotent, reset, fn)
}

// trackingReader records bytes consumed and allows retry only when either
// nothing was consumed or the underlying reader can be rewound.
type trackingReader struct {
	r        io.Reader
	consumed int64
}

func (t *trackingReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.consumed += int64(n)
	return n, err
}

func (t *trackingReader) Reset() error {
	if t.consumed == 0 {
		return nil
	}
	if seek, ok := t.r.(io.Seeker); ok {
		_, err := seek.Seek(0, io.SeekStart)
		return err
	}
	return errString("body already consumed and not replayable")
}

func (s *store) Put(ctx context.Context, key string, body io.Reader, opts ...PutOption) (ObjectInfo, error) {
	const op = "Put"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return ObjectInfo{}, err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return ObjectInfo{}, err
	}
	p := resolvePutOptions(opts, s.co.partSize, s.co.concurrency)
	if p.IfNotExists {
		if err := s.require(CapWriteIfNotExists, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return ObjectInfo{}, err
		}
	}
	if len(p.Metadata) > 0 {
		if err := s.require(CapUserMetadata, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return ObjectInfo{}, err
		}
	}
	if body == nil || isEmptyReader(body) {
		if err := s.require(CapWriteEmpty, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return ObjectInfo{}, err
		}
	}
	p.PartSize = s.caps.ClampPartSize(p.PartSize)
	tr := &trackingReader{r: body}
	var info ObjectInfo
	attempts, err := s.retry(ctx, op, key, true, tr.Reset, func(attempt int) error {
		var e error
		info, e = s.backend.Put(ctx, rel, tr, p)
		return e
	})
	if err != nil {
		s.observe(op, key, start, tr.consumed, attempts, err, requestIDOf(err))
		return ObjectInfo{}, err
	}
	info.Key = UserKey(rel, s.cfg.Root)
	s.observe(op, key, start, info.Size, attempts, nil, "")
	return info, nil
}

func isEmptyReader(r io.Reader) bool {
	if r == nil {
		return true
	}
	if l, ok := r.(interface{ Len() int }); ok && l.Len() == 0 {
		return true
	}
	if s, ok := r.(interface{ Size() int64 }); ok && s.Size() == 0 {
		return true
	}
	return false
}

func (s *store) Get(ctx context.Context, key string, opts ...GetOption) (io.ReadCloser, error) {
	const op = "Get"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return nil, err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return nil, err
	}
	p, err := resolveGetOptions(opts)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return nil, err
	}
	if p.Offset > 0 || p.Size > 0 {
		if err := s.require(CapReadRange, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return nil, err
		}
	}
	var rc io.ReadCloser
	attempts, err := s.retry(ctx, op, key, true, nil, func(attempt int) error {
		var e error
		rc, e = s.backend.Get(ctx, rel, p)
		return e
	})
	if err != nil {
		s.observe(op, key, start, 0, attempts, err, requestIDOf(err))
		return nil, err
	}
	s.observe(op, key, start, 0, attempts, nil, "")
	return rc, nil
}

func (s *store) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	const op = "Stat"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return ObjectInfo{}, err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return ObjectInfo{}, err
	}
	if err := s.require(CapStat, op, key); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return ObjectInfo{}, err
	}
	var info ObjectInfo
	attempts, err := s.retry(ctx, op, key, true, nil, func(attempt int) error {
		var e error
		info, e = s.backend.Stat(ctx, rel)
		return e
	})
	if err != nil {
		s.observe(op, key, start, 0, attempts, err, requestIDOf(err))
		return ObjectInfo{}, err
	}
	info.Key = UserKey(rel, s.cfg.Root)
	s.observe(op, key, start, info.Size, attempts, nil, "")
	return info, nil
}

func (s *store) List(ctx context.Context, prefix string, opts ...ListOption) (ListPage, error) {
	const op = "List"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, prefix, start, 0, 0, err, "")
		return ListPage{}, err
	}
	if err := s.require(CapList, op, prefix); err != nil {
		s.observe(op, prefix, start, 0, 0, err, "")
		return ListPage{}, err
	}
	p, err := resolveListOptions(opts, s.caps.ListPageMax)
	if err != nil {
		s.observe(op, prefix, start, 0, 0, err, "")
		return ListPage{}, err
	}
	if p.Recursive {
		if err := s.require(CapListRecursive, op, prefix); err != nil {
			s.observe(op, prefix, start, 0, 0, err, "")
			return ListPage{}, err
		}
	}
	// Prefix is a filter, not a key; reject path traversal only.
	for _, seg := range strings.Split(strings.TrimLeft(prefix, "/"), "/") {
		if seg == ".." {
			err := NewError(InvalidArgument, s.cfg.Provider, op, prefix, errString("prefix contains .. segment"))
			s.observe(op, prefix, start, 0, 0, err, "")
			return ListPage{}, err
		}
	}
	relPrefix := strings.TrimLeft(prefix, "/")
	if rootClean := strings.TrimSuffix(NormalizeRoot(s.cfg.Root), "/"); rootClean != "" && relPrefix != "" {
		if relPrefix != rootClean && !strings.HasPrefix(relPrefix, rootClean+"/") {
			err := NewError(InvalidArgument, s.cfg.Provider, op, prefix, errString("prefix escapes root"))
			s.observe(op, prefix, start, 0, 0, err, "")
			return ListPage{}, err
		}
		relPrefix = strings.TrimPrefix(relPrefix, rootClean+"/")
	}
	localPagination := s.cfg.Provider == "fs" || s.cfg.Provider == "memory"
	backendParams := p
	if localPagination {
		backendParams.PageSize = 1 << 30
		backendParams.Token = ""
	}
	var page ListPage
	attempts, err := s.retry(ctx, op, prefix, true, nil, func(attempt int) error {
		var e error
		page, e = s.backend.List(ctx, relPrefix, backendParams)
		return e
	})
	if err != nil {
		s.observe(op, prefix, start, 0, attempts, err, requestIDOf(err))
		return ListPage{}, err
	}
	items := make([]ObjectInfo, 0, len(page.Items))
	for _, it := range page.Items {
		if strings.HasSuffix(it.Key, "/") {
			continue
		}
		it.Key = UserKey(it.Key, s.cfg.Root)
		items = append(items, it)
	}
	if localPagination {
		sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
		offset := 0
		if p.Token != "" {
			offset, err = strconv.Atoi(p.Token)
			if err != nil || offset < 0 {
				invalid := NewError(InvalidArgument, s.cfg.Provider, op, prefix, errString("invalid list token"))
				s.observe(op, prefix, start, 0, attempts, invalid, "")
				return ListPage{}, invalid
			}
		}
		end := min(offset+p.PageSize, len(items))
		if offset > len(items) {
			offset = len(items)
		}
		page.Items = items[offset:end]
		page.NextToken = ""
		if end < len(items) {
			page.NextToken = strconv.Itoa(end)
		}
	} else {
		page.Items = items
	}
	s.observe(op, prefix, start, int64(len(page.Items)), attempts, nil, "")
	return page, nil
}

func (s *store) Copy(ctx context.Context, srcKey, dstKey string, opts ...CopyOption) error {
	const op = "Copy"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, srcKey, start, 0, 0, err, "")
		return err
	}
	src, err := ValidateKey(srcKey, s.cfg.Root)
	if err != nil {
		s.observe(op, srcKey, start, 0, 0, err, "")
		return err
	}
	dst, err := ValidateKey(dstKey, s.cfg.Root)
	if err != nil {
		s.observe(op, dstKey, start, 0, 0, err, "")
		return err
	}
	if err := s.require(CapCopy, op, srcKey); err != nil {
		s.observe(op, srcKey, start, 0, 0, err, "")
		return err
	}
	attempts, err := s.retry(ctx, op, srcKey, true, nil, func(attempt int) error {
		return s.backend.Copy(ctx, src, dst, CopyParams{})
	})
	if err != nil {
		s.observe(op, srcKey, start, 0, attempts, err, requestIDOf(err))
		return err
	}
	s.observe(op, srcKey, start, 0, attempts, nil, "")
	return nil
}

func (s *store) Delete(ctx context.Context, key string) error {
	const op = "Delete"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return err
	}
	if err := s.require(CapDelete, op, key); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return err
	}
	attempts, err := s.retry(ctx, op, key, true, nil, func(attempt int) error {
		return s.backend.Delete(ctx, rel)
	})
	if err != nil {
		if CodeOf(err) == NotFound {
			err = nil // Delete is idempotent per RFC §8.1
		} else {
			s.observe(op, key, start, 0, attempts, err, requestIDOf(err))
			return err
		}
	}
	s.observe(op, key, start, 0, attempts, nil, "")
	return nil
}

func (s *store) PresignGet(ctx context.Context, key string, ttl time.Duration) (PresignedRequest, error) {
	const op = "PresignGet"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	if err := validatePresignTTL(ttl, s.caps.MaxPresignTTLFor()); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	if err := s.require(CapPresignGet, op, key); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	req, err := s.backend.PresignGet(ctx, rel, ttl)
	if err != nil {
		s.observe(op, key, start, 0, 1, err, requestIDOf(err))
		return PresignedRequest{}, err
	}
	if req.Method == "" {
		req.Method = "GET"
	}
	if req.ExpiresAt.IsZero() {
		req.ExpiresAt = start.Add(ttl)
	}
	s.observe(op, key, start, 0, 1, nil, "")
	return req, nil
}

func (s *store) PresignPut(ctx context.Context, key string, ttl time.Duration, opts ...PutOption) (PresignedRequest, error) {
	const op = "PresignPut"
	start := s.clock()
	if err := s.checkOpen(op); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	if err := validatePresignTTL(ttl, s.caps.MaxPresignTTLFor()); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	rel, err := ValidateKey(key, s.cfg.Root)
	if err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	if err := s.require(CapPresignPut, op, key); err != nil {
		s.observe(op, key, start, 0, 0, err, "")
		return PresignedRequest{}, err
	}
	p := resolvePutOptions(opts, s.co.partSize, s.co.concurrency)
	if p.IfNotExists {
		if err := s.require(CapWriteIfNotExists, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return PresignedRequest{}, err
		}
	}
	if len(p.Metadata) > 0 {
		if err := s.require(CapUserMetadata, op, key); err != nil {
			s.observe(op, key, start, 0, 0, err, "")
			return PresignedRequest{}, err
		}
	}
	req, err := s.backend.PresignPut(ctx, rel, ttl, p)
	if err != nil {
		s.observe(op, key, start, 0, 1, err, requestIDOf(err))
		return PresignedRequest{}, err
	}
	if req.Method == "" {
		req.Method = "PUT"
	}
	if req.ExpiresAt.IsZero() {
		req.ExpiresAt = start.Add(ttl)
	}
	s.observe(op, key, start, 0, 1, nil, "")
	return req, nil
}

func requestIDOf(err error) string {
	if e, ok := AsError(err); ok {
		return e.RequestID
	}
	return ""
}
