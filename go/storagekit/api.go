// Package storagekit defines the cross-language Store API, configuration model,
// capability matrix, error taxonomy and retry/observability core. It has no
// dependency on any storage driver or native library.
package storagekit

import (
	"context"
	"io"
	"sync"
	"time"
)

// Store is the unified data-plane API shared by Go, Python and Node.js.
type Store interface {
	Put(ctx context.Context, key string, body io.Reader, opts ...PutOption) (ObjectInfo, error)
	Get(ctx context.Context, key string, opts ...GetOption) (io.ReadCloser, error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	List(ctx context.Context, prefix string, opts ...ListOption) (ListPage, error)
	Copy(ctx context.Context, srcKey, dstKey string, opts ...CopyOption) error
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key string, ttl time.Duration) (PresignedRequest, error)
	PresignPut(ctx context.Context, key string, ttl time.Duration, opts ...PutOption) (PresignedRequest, error)
	Capabilities() Capabilities
	Close() error
}

// Backend is the driver-facing primitive interface. Drivers implement this and
// pass it to NewStore; core handles validation, gating, retry and observation.
type Backend interface {
	Put(ctx context.Context, key string, body io.Reader, p PutParams) (ObjectInfo, error)
	Get(ctx context.Context, key string, p GetParams) (io.ReadCloser, error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	List(ctx context.Context, prefix string, p ListParams) (ListPage, error)
	Copy(ctx context.Context, srcKey, dstKey string, p CopyParams) error
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key string, ttl time.Duration) (PresignedRequest, error)
	PresignPut(ctx context.Context, key string, ttl time.Duration, p PutParams) (PresignedRequest, error)
	Capabilities() Capabilities
	Close() error
	Raw() any
}

// Driver opens a Store from a validated StoreConfig.
type Driver interface {
	Open(cfg StoreConfig) (Store, error)
}

var (
	driversMu sync.RWMutex
	drivers   = map[string]Driver{}
)

// RegisterDriver registers a driver for a provider. It replaces any previous
// registration for the same provider.
func RegisterDriver(provider string, d Driver) {
	driversMu.Lock()
	defer driversMu.Unlock()
	drivers[provider] = d
}

// RegisteredProviders returns the providers with a registered driver.
func RegisteredProviders() []string {
	driversMu.RLock()
	defer driversMu.RUnlock()
	out := make([]string, 0, len(drivers))
	for p := range drivers {
		out = append(out, p)
	}
	return out
}

// Open builds a Store from cfg using the registered driver for cfg.Provider.
func Open(cfg StoreConfig, opts ...Option) (Store, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	driversMu.RLock()
	d, ok := drivers[cfg.Provider]
	driversMu.RUnlock()
	if !ok || d == nil {
		return nil, &Error{Code: Unsupported, Provider: cfg.Provider, Op: "Open", Cause: errNoDriver(cfg.Provider)}
	}
	if od, ok := d.(OptionDriver); ok {
		return od.OpenWithOptions(cfg, opts...)
	}
	return d.Open(cfg)
}

// OptionDriver is an optional extension of Driver that forwards core Options.
type OptionDriver interface {
	OpenWithOptions(cfg StoreConfig, opts ...Option) (Store, error)
}

func errNoDriver(provider string) error {
	return &Error{Code: Unsupported, Provider: provider, Op: "Open", Cause: errString("no driver registered for provider " + provider + "; import adapter/opendal or call RegisterDriver")}
}

type errString string

func (e errString) Error() string { return string(e) }

// NewStore wraps a driver Backend with core cross-cutting behaviour.
func NewStore(cfg StoreConfig, backend Backend, opts ...Option) (Store, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if backend == nil {
		return nil, &Error{Code: InvalidArgument, Provider: cfg.Provider, Op: "Open", Cause: errString("nil backend")}
	}
	co := coreOptions{
		root:        NormalizeRoot(cfg.Root),
		maxAttempts: 3,
		baseDelay:   200 * time.Millisecond,
		multiplier:  2,
		maxDelay:    2 * time.Second,
		partSize:    8 * 1024 * 1024,
		concurrency: 4,
	}
	if cfg.Options.MaxAttempts != nil {
		co.maxAttempts = *cfg.Options.MaxAttempts
	}
	if cfg.Options.PartSize != nil {
		co.partSize = *cfg.Options.PartSize
	}
	if cfg.Options.Concurrency != nil {
		co.concurrency = *cfg.Options.Concurrency
	}
	if cfg.Options.LogKey != nil {
		co.logKey = *cfg.Options.LogKey
	}
	for _, o := range opts {
		if o != nil {
			o(&co)
		}
	}
	if co.maxAttempts < 1 || co.maxAttempts > 5 {
		return nil, &Error{Code: InvalidArgument, Provider: cfg.Provider, Op: "Open", Cause: errString("max_attempts must be 1..5")}
	}
	if co.observer == nil {
		co.observer = noopObserver{}
	}
	caps := backend.Capabilities()
	if co.listPageMax > 0 {
		caps.ListPageMax = co.listPageMax
	}
	if co.presignMaxTTL > 0 {
		caps.PresignMaxTTL = co.presignMaxTTL
	}
	return &store{cfg: cfg, backend: backend, caps: caps, co: co}, nil
}

// Option configures core behaviour when constructing a Store.
type Option func(*coreOptions)

type coreOptions struct {
	root          string
	maxAttempts   int
	baseDelay     time.Duration
	multiplier    float64
	maxDelay      time.Duration
	partSize      int64
	concurrency   int
	logKey        bool
	observer      Observer
	listPageMax   int
	presignMaxTTL time.Duration
	retryAfterFn  func(error) time.Duration
	clock         func() time.Time
}

// WithObserver sets the operation observer.
func WithObserver(o Observer) Option {
	return func(c *coreOptions) { c.observer = o }
}

// WithRetryPolicy overrides retry defaults (max_attempts is capped at 5).
func WithRetryPolicy(maxAttempts int, baseDelay, maxDelay time.Duration) Option {
	return func(c *coreOptions) {
		if maxAttempts >= 1 {
			c.maxAttempts = min(maxAttempts, 5)
		}
		if baseDelay > 0 {
			c.baseDelay = baseDelay
		}
		if maxDelay > 0 {
			c.maxDelay = maxDelay
		}
	}
}

// WithRetryAfterFunc extracts a server-provided Retry-After delay from errors.
func WithRetryAfterFunc(fn func(error) time.Duration) Option {
	return func(c *coreOptions) { c.retryAfterFn = fn }
}

// WithClock overrides the clock used for expires_at and backoff (testing).
func WithClock(fn func() time.Time) Option {
	return func(c *coreOptions) { c.clock = fn }
}

// ObjectInfo is the common object metadata structure.
type ObjectInfo struct {
	Key          string            `json:"key"`
	Size         int64             `json:"size"`
	ETag         string            `json:"etag,omitempty"`
	LastModified time.Time         `json:"last_modified"`
	ContentType  string            `json:"content_type,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// ListPage is one page of object entries; empty NextToken means end of listing.
type ListPage struct {
	Items     []ObjectInfo `json:"items"`
	NextToken string       `json:"next_token"`
}

// PresignedRequest is the full signed request structure returned by Presign*.
type PresignedRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// Observer receives one OperationEvent per Store operation.
type Observer interface {
	OnOperation(ev OperationEvent)
}

// OperationEvent carries safe, redacted telemetry (never URL, headers or secrets).
type OperationEvent struct {
	Provider  string
	Op        string
	Duration  time.Duration
	Bytes     int64
	Attempt   int
	Code      Code
	RequestID string
	KeyHash   string
}

// LifecycleAdmin is an optional control-plane capability (ADR-03).
type LifecycleAdmin interface {
	PutLifecycle(ctx context.Context, rule LifecycleRule) error
	GetLifecycle(ctx context.Context, prefix string) (*LifecycleRule, error)
	DeleteLifecycle(ctx context.Context, prefix string) error
}

// CORSAdmin is an optional control-plane capability (ADR-03).
type CORSAdmin interface {
	PutCORS(ctx context.Context, rule CORSRule) error
	GetCORS(ctx context.Context) ([]CORSRule, error)
	DeleteCORS(ctx context.Context) error
}

type LifecycleRule struct {
	Prefix          string
	ExpireAfterDays int
	Extra           map[string]string
}

type CORSRule struct {
	AllowedOrigins []string
	AllowedMethods []string
	AllowedHeaders []string
	ExposeHeaders  []string
	MaxAgeSeconds  int
}

// PutParams, GetParams, ListParams and CopyParams are the resolved options
// passed from core to a Backend.
type PutParams struct {
	ContentType string
	Metadata    map[string]string
	IfNotExists bool
	PartSize    int64
	Concurrency int
}

type GetParams struct {
	Offset int64
	Size   int64 // 0 means read to end when Offset > 0
}

type ListParams struct {
	Recursive bool
	PageSize  int
	Token     string
}

type CopyParams struct{}
