package storagekit

import "time"

// PutOption configures Put and PresignPut.
type PutOption func(*putOptions)

type putOptions struct {
	contentType string
	metadata    map[string]string
	ifNotExists bool
	partSize    int64
	concurrency int
}

func WithContentType(ct string) PutOption {
	return func(o *putOptions) { o.contentType = ct }
}

func WithMetadata(m map[string]string) PutOption {
	return func(o *putOptions) {
		if len(m) == 0 {
			return
		}
		if o.metadata == nil {
			o.metadata = make(map[string]string, len(m))
		}
		for k, v := range m {
			o.metadata[k] = v
		}
	}
}

func WithIfNotExists(v bool) PutOption {
	return func(o *putOptions) { o.ifNotExists = v }
}

func WithPartSize(n int64) PutOption {
	return func(o *putOptions) { o.partSize = n }
}

func WithConcurrency(n int) PutOption {
	return func(o *putOptions) { o.concurrency = n }
}

func resolvePutOptions(opts []PutOption, defPart int64, defConc int) PutParams {
	p := PutParams{PartSize: defPart, Concurrency: defConc}
	var o putOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	p.ContentType = o.contentType
	p.Metadata = o.metadata
	p.IfNotExists = o.ifNotExists
	if o.partSize > 0 {
		p.PartSize = o.partSize
	}
	if o.concurrency > 0 {
		p.Concurrency = o.concurrency
	}
	return p
}

// GetOption configures Get (Range reads).
type GetOption func(*getOptions)

type getOptions struct {
	offset int64
	size   int64
}

func WithOffset(offset int64) GetOption {
	return func(o *getOptions) { o.offset = offset }
}

func WithSize(size int64) GetOption {
	return func(o *getOptions) { o.size = size }
}

func resolveGetOptions(opts []GetOption) (GetParams, error) {
	var o getOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	if o.offset < 0 || o.size < 0 {
		return GetParams{}, NewError(InvalidArgument, "", "Get", "", errString("negative offset or size"))
	}
	return GetParams{Offset: o.offset, Size: o.size}, nil
}

// ListOption configures List.
type ListOption func(*listOptions)

type listOptions struct {
	recursive bool
	pageSize  int
	token     string
}

func WithRecursive(v bool) ListOption {
	return func(o *listOptions) { o.recursive = v }
}

func WithPageSize(n int) ListOption {
	return func(o *listOptions) { o.pageSize = n }
}

func WithToken(t string) ListOption {
	return func(o *listOptions) { o.token = t }
}

func resolveListOptions(opts []ListOption, maxPage int) (ListParams, error) {
	o := listOptions{pageSize: DefaultListPageMax}
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	if o.pageSize <= 0 {
		return ListParams{}, NewError(InvalidArgument, "", "List", "", errString("page_size must be positive"))
	}
	if maxPage > 0 && o.pageSize > maxPage {
		o.pageSize = maxPage
	}
	return ListParams{Recursive: o.recursive, PageSize: o.pageSize, Token: o.token}, nil
}

// CopyOption configures Copy (reserved for future use in v1).
type CopyOption func(*CopyParams)

// validatePresignTTL enforces 1s <= ttl <= min(7d, provider cap).
func validatePresignTTL(ttl time.Duration, maxTTL time.Duration) error {
	if ttl < MinPresignTTL || ttl > maxTTL {
		return NewError(InvalidArgument, "", "Presign", "", errString("ttl out of bounds"))
	}
	return nil
}
