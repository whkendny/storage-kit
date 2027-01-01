package storagekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func cfgFor(provider string) StoreConfig {
	return StoreConfig{
		Provider: provider,
		Bucket:   "example-1250000000",
		Region:   "ap-guangzhou",
		Credentials: Credentials{
			AccessKeyID:     "AKIDEXAMPLE",
			SecretAccessKey: "SECRETEXAMPLE",
		},
	}
}

func TestConfigCFGCases(t *testing.T) {
	t.Setenv("SK_TEST_KEY", "interpolated-ak")

	// CFG-01: minimal COS config is valid
	cfg := cfgFor("cos")
	if err := cfg.Validate(); err != nil {
		t.Fatalf("CFG-01: %v", err)
	}
	_, err := Open(cfg)
	if err == nil || CodeOf(err) != Unsupported {
		t.Fatalf("CFG-01: expected Unsupported without driver, got %v", err)
	}

	// CFG-02: missing bucket
	bad := cfgFor("cos")
	bad.Bucket = ""
	if err := bad.Validate(); err == nil || CodeOf(err) != InvalidArgument || strings.Contains(err.Error(), "SECRETEXAMPLE") {
		t.Fatalf("CFG-02: %v", err)
	}

	// CFG-03: unknown provider
	unknown := cfgFor("unknown-cloud")
	if err := unknown.Validate(); err == nil || CodeOf(err) != InvalidArgument {
		t.Fatalf("CFG-03: %v", err)
	}

	// CFG-04: interpolation + missing variable
	yamlCfg := `version: 1
default: a
stores:
  a:
    provider: cos
    bucket: example-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${SK_TEST_KEY}
      secret_access_key: TOP_SECRET_CFK4
  b:
    provider: cos
    bucket: example-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${SK_UNDEFINED_XYZ}
      secret_access_key: TOP_SECRET_CFK4
`
	if _, err := ParseConfig([]byte(yamlCfg)); err == nil || CodeOf(err) != InvalidArgument || strings.Contains(err.Error(), "TOP_SECRET_CFK4") {
		t.Fatalf("CFG-04: %v", err)
	}
	yamlOK := `version: 1
default: a
stores:
  a:
    provider: cos
    bucket: example-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${SK_TEST_KEY}
      secret_access_key: TOP_SECRET_CFK4
`
	cf, err := ParseConfig([]byte(yamlOK))
	if err != nil || cf.Stores["a"].Credentials.AccessKeyID != "interpolated-ak" {
		t.Fatalf("CFG-04 interpolation: cf=%v err=%v", cf, err)
	}

	// CFG-05: default disable_config_load=true
	if cfg.AmbientCredentialsAllowed() {
		t.Fatal("CFG-05: ambient credentials must be disabled by default")
	}

	// CFG-06: redaction in String / JSON / errors
	red := cfgFor("cos")
	red.Credentials.SessionToken = "TOP_TOKEN_CFK6"
	for _, s := range []string{red.String(), red.Credentials.String(), mustJSON(t, red), NewError(InvalidArgument, "cos", "Open", "", errors.New("bad TOP_SECRET none")).Error()} {
		if strings.Contains(s, "SECRETEXAMPLE") || strings.Contains(s, "TOP_TOKEN_CFK6") {
			t.Fatalf("CFG-06: credential leaked in %q", s)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestValidateKeyAndRoot(t *testing.T) {
	keys := []struct {
		in, root, want string
		ok             bool
	}{
		{"a/b.txt", "", "a/b.txt", true},
		{"/tenant-a/a.txt", "/tenant-a/", "a.txt", true},
		{"tenant-a/sub/a.txt", "tenant-a/", "sub/a.txt", true},
		{"//tenant-a/a.txt", "/tenant-a/", "a.txt", true},
		{"/a/../b", "/tenant-a/", "", false},
		{"tenant-a/../b", "/tenant-a/", "", false},
		{"//b", "/tenant-a/", "", false},
		{"", "", "", false},
		{"a\x00b", "", "", false},
		{".", "", "", false},
		{"..", "", "", false},
		{strings.Repeat("x", 1025), "", "", false},
		{"中文 空+格#?&.bin", "", "中文 空+格#?&.bin", true},
	}
	for _, tc := range keys {
		got, err := ValidateKey(tc.in, tc.root)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("ValidateKey(%q, %q) = %q, %v; want %q", tc.in, tc.root, got, err, tc.want)
		}
		if !tc.ok && CodeOf(err) != InvalidArgument {
			t.Errorf("ValidateKey(%q, %q) want InvalidArgument, got %q", tc.in, tc.root, got)
		}
	}
}

func TestErrorClassificationAndRedaction(t *testing.T) {
	cases := []struct {
		err  error
		want Code
	}{
		{&BackendCodeError{CodeName: "NotFound", Message: "no such key"}, NotFound},
		{&BackendCodeError{CodeName: "ConditionNotMatch", Message: "412"}, PreconditionFailed},
		{&BackendCodeError{CodeName: "PermissionDenied", Message: "denied"}, AccessDenied},
		{&BackendCodeError{CodeName: "RateLimited", Message: "slow down"}, Throttled},
		{&BackendCodeError{CodeName: "Unsupported", Message: "nope"}, Unsupported},
		{&BackendCodeError{CodeName: "Unexpected", Message: "500"}, Internal},
		{context.Canceled, Cancelled},
		{context.DeadlineExceeded, Cancelled},
	}
	for _, tc := range cases {
		if got := ClassifyBackendError(tc.err); got != tc.want {
			t.Errorf("Classify(%v) = %s, want %s", tc.err, got, tc.want)
		}
	}
	leaky := NewError(AccessDenied, "cos", "Get", "a.bin", errors.New("GET https://cos.example/a?X-Amz-Signature=abcdef Authorization=secret"))
	if strings.Contains(leaky.Error(), "abcdef") || strings.Contains(leaky.Error(), "Authorization=secret") {
		t.Fatalf("presigned URL leaked: %s", leaky.Error())
	}
	if !strings.Contains(leaky.Error(), "provider=cos op=Get code=AccessDenied") {
		t.Fatalf("summary missing fields: %s", leaky.Error())
	}
}

// faultBackend injects transient errors to test retry policy deterministically.
type faultBackend struct {
	caps       Capabilities
	sequence   []error
	calls      int
	closed     bool
	abortCount int
}

func (f *faultBackend) next() error {
	if f.calls >= len(f.sequence) {
		return nil
	}
	err := f.sequence[f.calls]
	f.calls++
	return err
}

func (f *faultBackend) Put(ctx context.Context, key string, body io.Reader, p PutParams) (ObjectInfo, error) {
	return ObjectInfo{Key: key, Size: 1, ETag: "e"}, f.next()
}
func (f *faultBackend) Get(ctx context.Context, key string, p GetParams) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("x")), f.next()
}
func (f *faultBackend) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	return ObjectInfo{Key: key}, f.next()
}
func (f *faultBackend) List(ctx context.Context, prefix string, p ListParams) (ListPage, error) {
	return ListPage{}, f.next()
}
func (f *faultBackend) Copy(ctx context.Context, src, dst string, p CopyParams) error { return f.next() }
func (f *faultBackend) Delete(ctx context.Context, key string) error                 { return f.next() }
func (f *faultBackend) PresignGet(ctx context.Context, key string, ttl time.Duration) (PresignedRequest, error) {
	return PresignedRequest{Method: "GET"}, f.next()
}
func (f *faultBackend) PresignPut(ctx context.Context, key string, ttl time.Duration, p PutParams) (PresignedRequest, error) {
	return PresignedRequest{Method: "PUT"}, f.next()
}
func (f *faultBackend) Capabilities() Capabilities { return f.caps }
func (f *faultBackend) Close() error               { f.closed = true; return nil }
func (f *faultBackend) Raw() any                   { return f }

func allCaps(provider string) Capabilities {
	return DeclaredCapabilities(provider).Intersect(NewCapabilities(provider, provider, "probed", map[Capability]bool{
		CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
		CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
		CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
		CapWriteIfNotExists: true, CapUserMetadata: true,
	}))
}

func testStore(t *testing.T, f Backend, opts ...Option) Store {
	t.Helper()
	s, err := NewStore(cfgFor("cos"), f, append([]Option{WithRetryPolicy(3, 2*time.Millisecond, 10*time.Millisecond)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRetryERRCases(t *testing.T) {
	// ERR-05: one Throttled then OK -> success, attempts >= 2
	f := &faultBackend{caps: allCaps("cos"), sequence: []error{
		NewError(Throttled, "cos", "Get", "", nil), nil,
	}}
	s := testStore(t, f)
	if _, err := s.Get(context.Background(), "a"); err != nil {
		t.Fatalf("ERR-05: %v", err)
	}
	if f.calls != 2 {
		t.Fatalf("ERR-05: attempts=%d, want 2", f.calls)
	}

	// ERR-06: persistent Internal -> exactly max_attempts calls
	f = &faultBackend{caps: allCaps("cos"), sequence: []error{
		NewError(Internal, "cos", "Get", "", nil), NewError(Internal, "cos", "Get", "", nil),
		NewError(Internal, "cos", "Get", "", nil), NewError(Internal, "cos", "Get", "", nil),
	}}
	s = testStore(t, f)
	if _, err := s.Get(context.Background(), "a"); CodeOf(err) != Internal {
		t.Fatalf("ERR-06: %v", err)
	}
	if f.calls != 3 {
		t.Fatalf("ERR-06: attempts=%d, want 3", f.calls)
	}

	// ERR-07: short deadline -> Timeout, no retry
	bf := &blockingBackend{faultBackend: faultBackend{caps: allCaps("cos")}}
	s = testStore(t, bf)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	_, err := s.Get(ctx, "a")
	if CodeOf(err) != Timeout || bf.calls != 1 {
		t.Fatalf("ERR-07: code=%s attempts=%d", CodeOf(err), bf.calls)
	}

	// ERR-08: cancelled context -> Cancelled, then fresh request succeeds
	f = &faultBackend{caps: allCaps("cos")}
	s = testStore(t, f)
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := s.Get(ctx2, "a"); CodeOf(err) != Cancelled {
		t.Fatalf("ERR-08: %v", err)
	}
	if _, err := s.Get(context.Background(), "a"); err != nil {
		t.Fatalf("ERR-08 follow-up: %v", err)
	}
}

func TestObserverAndRedaction(t *testing.T) {
	var events []OperationEvent
	obs := observerFunc(func(ev OperationEvent) { events = append(events, ev) })
	f := &faultBackend{caps: allCaps("cos")}
	s := testStore(t, f, WithObserver(obs))
	if _, err := s.Put(context.Background(), "tenant/a.bin", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Op != "Put" || events[0].Code != "" || events[0].KeyHash == "" {
		t.Fatalf("unexpected events: %+v", events)
	}
	if len(events[0].KeyHash) != 16 || events[0].KeyHash == "tenant/a.bin" {
		t.Fatalf("raw key leaked into telemetry: %+v", events[0])
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("CONC-04 repeated close: %v", err)
	}
	if _, err := s.Get(context.Background(), "a"); CodeOf(err) != Closed {
		t.Fatalf("CONC-04 closed op: %v", err)
	}
}

type blockingBackend struct {
	faultBackend
}

func (b *blockingBackend) Get(ctx context.Context, key string, p GetParams) (io.ReadCloser, error) {
	b.calls++
	<-ctx.Done()
	return nil, NewError(Timeout, "cos", "Get", key, ctx.Err())
}

type observerFunc func(OperationEvent)

func (f observerFunc) OnOperation(ev OperationEvent) { f(ev) }

func TestParseSize(t *testing.T) {
	for s, want := range map[string]int64{"8MiB": 8 << 20, "100KiB": 100 << 10, "5GiB": 5 << 30, "1024": 1024} {
		got, err := ParseSize(s)
		if err != nil || got != want {
			t.Fatalf("ParseSize(%q)=%d,%v want %d", s, got, err, want)
		}
	}
	_ = bytes.NewReader(nil)
}
