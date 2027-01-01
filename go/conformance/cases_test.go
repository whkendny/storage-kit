package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/storage-kit/storage-kit/go/storagekit"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkCode(t *testing.T, err error, want storagekit.Code) {
	t.Helper()
	if got := storagekit.CodeOf(err); got != want {
		t.Fatalf("code=%s, want %s (err=%v)", got, want, err)
	}
}

func put(t *testing.T, s storagekit.Store, key, body string, opts ...storagekit.PutOption) {
	t.Helper()
	_, err := s.Put(ctx, key, strings.NewReader(body), opts...)
	must(t, err)
}

func get(t *testing.T, s storagekit.Store, key string, opts ...storagekit.GetOption) string {
	t.Helper()
	rc, err := s.Get(ctx, key, opts...)
	must(t, err)
	defer rc.Close()
	b, err := io.ReadAll(rc)
	must(t, err)
	return string(b)
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func listKeys(t *testing.T, s storagekit.Store, prefix string, opts ...storagekit.ListOption) []string {
	t.Helper()
	page, err := s.List(ctx, prefix, opts...)
	must(t, err)
	keys := make([]string, 0, len(page.Items))
	for _, it := range page.Items {
		keys = append(keys, it.Key)
	}
	return keys
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func executeCase(t *testing.T, c Case, s storagekit.Store, caps storagekit.Capabilities) {
	t.Helper()
	switch c.ID {
	// ---- CFG ----
	case "CFG-01":
		st, err := storagekit.Open(fsConfig())
		must(t, err)
		must(t, st.Close())
		cos := storagekit.StoreConfig{Provider: "cos", Bucket: "example-1250000000", Region: "ap-guangzhou",
			Credentials: storagekit.Credentials{AccessKeyID: "id", SecretAccessKey: "secret"}}
		st, err = storagekit.Open(cos)
		must(t, err)
		must(t, st.Close())
	case "CFG-02":
		bad := storagekit.StoreConfig{Provider: "cos", Region: "ap-guangzhou",
			Credentials: storagekit.Credentials{AccessKeyID: "id", SecretAccessKey: "TOP_SECRET_CFK2"}}
		_, err := storagekit.Open(bad)
		checkCode(t, err, storagekit.InvalidArgument)
		if strings.Contains(err.Error(), "TOP_SECRET_CFK2") {
			t.Fatal("secret leaked")
		}
	case "CFG-03":
		_, err := storagekit.Open(storagekit.StoreConfig{Provider: "unknown-cloud",
			Credentials: storagekit.Credentials{AccessKeyID: "id", SecretAccessKey: "secret"}})
		checkCode(t, err, storagekit.InvalidArgument)
	case "CFG-04":
		t.Setenv("SK_TEST_KEY", "interpolated-ak")
		yamlOK := "version: 1\nstores:\n  a:\n    provider: fs\n    credentials:\n      access_key_id: ${SK_TEST_KEY}\n      secret_access_key: TOP_SECRET_CFK4\n"
		cf, err := storagekit.ParseConfig([]byte(yamlOK))
		must(t, err)
		if cf.Stores["a"].Credentials.AccessKeyID != "interpolated-ak" {
			t.Fatal("interpolation failed")
		}
		yamlBad := strings.Replace(yamlOK, "${SK_TEST_KEY}", "${SK_UNDEFINED_XYZ}", 1)
		_, err = storagekit.ParseConfig([]byte(yamlBad))
		checkCode(t, err, storagekit.InvalidArgument)
		if strings.Contains(err.Error(), "TOP_SECRET_CFK4") {
			t.Fatal("secret leaked")
		}
	case "CFG-05":
		if fsConfig().AmbientCredentialsAllowed() {
			t.Fatal("ambient credentials must be disabled by default")
		}
	case "CFG-06":
		cfg := fsConfig()
		cfg.Credentials.SecretAccessKey = "TOP_SECRET_CFK6"
		cfg.Credentials.SessionToken = "TOP_TOKEN_CFK6"
		for _, out := range []string{cfg.String(), fmt.Sprintf("%v", cfg.Credentials), mustJSON(cfg)} {
			if strings.Contains(out, "TOP_SECRET_CFK6") || strings.Contains(out, "TOP_TOKEN_CFK6") {
				t.Fatalf("credential leaked: %s", out)
			}
		}

	// ---- OBJ ----
	case "OBJ-01":
		put(t, s, "obj/basic.bin", "hello-world")
		info, err := s.Stat(ctx, "obj/basic.bin")
		must(t, err)
		if info.Size != 11 || info.ETag == "" {
			t.Fatalf("info=%+v", info)
		}
	case "OBJ-02":
		put(t, s, "obj/empty.bin", "")
		if got := get(t, s, "obj/empty.bin"); got != "" {
			t.Fatalf("got %q", got)
		}
	case "OBJ-03":
		put(t, s, "obj/sha.bin", "content-for-sha")
		if got := sha(get(t, s, "obj/sha.bin")); got != sha("content-for-sha") {
			t.Fatalf("sha mismatch %s", got)
		}
	case "OBJ-04":
		put(t, s, "obj/range.bin", "0123456789")
		if got := get(t, s, "obj/range.bin", storagekit.WithOffset(3), storagekit.WithSize(4)); got != "3456" {
			t.Fatalf("got %q", got)
		}
	case "OBJ-05":
		put(t, s, "obj/range2.bin", "0123456789")
		if got := get(t, s, "obj/range2.bin", storagekit.WithOffset(7)); got != "789" {
			t.Fatalf("got %q", got)
		}
	case "OBJ-06":
		_, err := s.Get(ctx, "obj/missing.bin")
		checkCode(t, err, storagekit.NotFound)
	case "OBJ-07":
		put(t, s, "obj/meta.bin", "abc", storagekit.WithContentType("text/plain"))
		info, err := s.Stat(ctx, "obj/meta.bin")
		must(t, err)
		if info.Size != 3 || info.LastModified.IsZero() || info.ETag == "" {
			t.Fatalf("info=%+v", info)
		}
		if caps.Supports(storagekit.CapUserMetadata) && info.ContentType != "text/plain" {
			t.Fatalf("content_type=%q", info.ContentType)
		}
	case "OBJ-08":
		put(t, s, "obj/src.bin", "copy-me")
		must(t, s.Copy(ctx, "obj/src.bin", "obj/dst.bin"))
		if get(t, s, "obj/dst.bin") != "copy-me" || get(t, s, "obj/src.bin") != "copy-me" {
			t.Fatal("copy mismatch")
		}
	case "OBJ-09":
		put(t, s, "obj/del.bin", "x")
		must(t, s.Delete(ctx, "obj/del.bin"))
		_, err := s.Get(ctx, "obj/del.bin")
		checkCode(t, err, storagekit.NotFound)
		_, err = s.Stat(ctx, "obj/del.bin")
		checkCode(t, err, storagekit.NotFound)
	case "OBJ-10":
		must(t, s.Delete(ctx, "obj/never-existed.bin"))
	case "OBJ-11":
		key := "obj/中文 空+格#?&.bin"
		put(t, s, key, "special")
		if get(t, s, key) != "special" {
			t.Fatal("get mismatch")
		}
		_, err := s.Stat(ctx, key)
		must(t, err)
		must(t, s.Delete(ctx, key))
	case "OBJ-12":
		put(t, s, "obj/over.bin", "first")
		put(t, s, "obj/over.bin", "second")
		if got := get(t, s, "obj/over.bin"); got != "second" {
			t.Fatalf("got %q", got)
		}

	// ---- LIST ----
	case "LIST-01":
		put(t, s, "list/a/1", "1")
		put(t, s, "list/b/1", "2")
		keys := listKeys(t, s, "list/a/", storagekit.WithRecursive(true))
		if len(keys) != 1 || keys[0] != "list/a/1" {
			t.Fatalf("keys=%v", keys)
		}
	case "LIST-02":
		put(t, s, "list/r/1", "1")
		put(t, s, "list/r/sub/2", "2")
		keys := listKeys(t, s, "list/r/", storagekit.WithRecursive(true))
		if !contains(keys, "list/r/1") || !contains(keys, "list/r/sub/2") {
			t.Fatalf("keys=%v", keys)
		}
	case "LIST-03":
		put(t, s, "list/n/1", "1")
		put(t, s, "list/n/sub/2", "2")
		keys := listKeys(t, s, "list/n/", storagekit.WithRecursive(false))
		if !contains(keys, "list/n/1") || contains(keys, "list/n/sub/2") {
			t.Fatalf("keys=%v", keys)
		}
	case "LIST-04":
		want := map[string]bool{}
		for i := 1; i <= 5; i++ {
			k := fmt.Sprintf("list/p/%d", i)
			put(t, s, k, "x")
			want[k] = true
		}
		seen := map[string]bool{}
		token := ""
		for {
			page, err := s.List(ctx, "list/p/", storagekit.WithPageSize(2), storagekit.WithToken(token))
			must(t, err)
			for _, it := range page.Items {
				if seen[it.Key] {
					t.Fatalf("duplicate key %s", it.Key)
				}
				seen[it.Key] = true
			}
			token = page.NextToken
			if token == "" {
				break
			}
		}
		if len(seen) != len(want) {
			t.Fatalf("seen=%v want=%v", seen, want)
		}
		for k := range want {
			if !seen[k] {
				t.Fatalf("missing %s", k)
			}
		}
	case "LIST-05":
		put(t, s, "list/cap/1", "1")
		keys := listKeys(t, s, "list/cap/", storagekit.WithPageSize(100000))
		if len(keys) != 1 {
			t.Fatalf("keys=%v", keys)
		}
	case "LIST-06":
		put(t, s, "list/dir/a", "a")
		for _, k := range listKeys(t, s, "list/dir/", storagekit.WithRecursive(true)) {
			if strings.HasSuffix(k, "/") {
				t.Fatalf("directory placeholder listed: %s", k)
			}
		}
	case "LIST-07":
		put(t, s, "list/slash/a", "a")
		for _, p := range []string{"list/slash", "list/slash/"} {
			if !contains(listKeys(t, s, p, storagekit.WithRecursive(true)), "list/slash/a") {
				t.Fatalf("prefix %q failed", p)
			}
		}
	case "LIST-08":
		put(t, s, "列表 中文/一", "1")
		if !contains(listKeys(t, s, "列表 中文/"), "列表 中文/一") {
			t.Fatal("unicode prefix failed")
		}

	// ---- PRE ----
	case "PRE-01":
		put(t, s, "pre/1", "x")
		req, err := s.PresignGet(ctx, "pre/1", time.Minute)
		must(t, err)
		if req.Method != "GET" || !strings.HasPrefix(req.URL, "http") {
			t.Fatalf("method=%s url=%q", req.Method, req.URL)
		}
		for k := range req.Headers {
			if strings.EqualFold(k, "Authorization") {
				t.Fatal("presign GET leaked Authorization header")
			}
		}
	case "PRE-02":
		payload := "signed-payload"
		put(t, s, "pre/2", payload)
		req, err := s.PresignGet(ctx, "pre/2", time.Minute)
		must(t, err)
		resp, err := http.Get(req.URL)
		must(t, err)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(b) != payload {
			t.Fatalf("status=%d body=%q", resp.StatusCode, b)
		}
	case "PRE-03":
		payload := "presigned-put-payload"
		req, err := s.PresignPut(ctx, "pre/3", time.Minute)
		must(t, err)
		hr, err := http.NewRequest(http.MethodPut, req.URL, strings.NewReader(payload))
		must(t, err)
		for k, v := range req.Headers {
			hr.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(hr)
		must(t, err)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("presigned put status=%d", resp.StatusCode)
		}
		if got := get(t, s, "pre/3"); got != payload {
			t.Fatalf("body=%q want %q", got, payload)
		}
	case "PRE-04":
		put(t, s, "pre/4", "x")
		maxTTL := s.Capabilities().MaxPresignTTLFor()
		for _, ttl := range []time.Duration{0, -time.Second, maxTTL + time.Second} {
			_, err := s.PresignGet(ctx, "pre/4", ttl)
			checkCode(t, err, storagekit.InvalidArgument)
		}
		req, err := s.PresignGet(ctx, "pre/4", time.Minute)
		must(t, err)
		if drift := req.ExpiresAt.Sub(time.Now().Add(time.Minute)); drift > 2*time.Second || drift < -2*time.Second {
			t.Fatalf("expires drift %v", drift)
		}
	case "PRE-05":
		st, err := storagekit.NewStore(fsConfig(), &noopBackend{caps: storagekit.DeclaredCapabilities("csp")})
		must(t, err)
		_, err = st.PresignGet(ctx, "pre/x", time.Minute)
		checkCode(t, err, storagekit.Unsupported)
		_, err = st.PresignPut(ctx, "pre/x", time.Minute)
		checkCode(t, err, storagekit.Unsupported)
	case "PRE-06":
		put(t, s, "pre/6", "expire-me")
		req, err := s.PresignGet(ctx, "pre/6", 2*time.Second)
		must(t, err)
		resp, err := http.Get(req.URL)
		must(t, err)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("fresh presign status=%d", resp.StatusCode)
		}
		time.Sleep(3 * time.Second)
		resp, err = http.Get(req.URL)
		must(t, err)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expired presign status=%d", resp.StatusCode)
		}

	// ---- MP ----
	case "MP-01":
		payload := pattern(17 << 20)
		_, err := s.Put(ctx, "mp/large.bin", bytes.NewReader(payload))
		must(t, err)
		if got := sha(get(t, s, "mp/large.bin")); got != sha(string(payload)) {
			t.Fatal("sha mismatch for 17MiB")
		}
	case "MP-02":
		for _, size := range []int{8 << 20, (8 << 20) + 1} {
			payload := pattern(size)
			key := fmt.Sprintf("mp/size-%d", size)
			_, err := s.Put(ctx, key, bytes.NewReader(payload))
			must(t, err)
			if got := sha(get(t, s, key)); got != sha(string(payload)) {
				t.Fatalf("sha mismatch for size %d", size)
			}
		}
	case "MP-03":
		payload := pattern(32 << 20)
		for _, conc := range []int{1, 4} {
			key := fmt.Sprintf("mp/conc-%d", conc)
			_, err := s.Put(ctx, key, bytes.NewReader(payload), storagekit.WithConcurrency(conc))
			must(t, err)
			if got := sha(get(t, s, key)); got != sha(string(payload)) {
				t.Fatalf("sha mismatch for conc %d", conc)
			}
		}
	case "MP-04":
		_, err := s.Put(ctx, "mp/fail.bin", &failAfterReader{data: pattern(3 << 20), failAt: 1 << 20})
		if err == nil {
			t.Fatal("expected upload failure")
		}
		_, err = s.Stat(ctx, "mp/fail.bin")
		checkCode(t, err, storagekit.NotFound)
	case "MP-05":
		data := "stream-data-known-and-unknown-length"
		_, err := s.Put(ctx, "mp/known.bin", bytes.NewReader([]byte(data)))
		must(t, err)
		_, err = s.Put(ctx, "mp/unknown.bin", io.NopCloser(strings.NewReader(data)))
		must(t, err)
		if get(t, s, "mp/known.bin") != get(t, s, "mp/unknown.bin") {
			t.Fatal("stream mismatch")
		}
	case "MP-06":
		put(t, s, "mp/zero.bin", "")
		if got := get(t, s, "mp/zero.bin"); got != "" {
			t.Fatalf("got %q", got)
		}

	// ---- COND / META ----
	case "COND-01":
		put(t, s, "cond/1", "first", storagekit.WithIfNotExists(true))
		if get(t, s, "cond/1") != "first" {
			t.Fatal("content mismatch")
		}
	case "COND-02":
		put(t, s, "cond/2", "orig")
		_, err := s.Put(ctx, "cond/2", strings.NewReader("new"), storagekit.WithIfNotExists(true))
		checkCode(t, err, storagekit.PreconditionFailed)
		if get(t, s, "cond/2") != "orig" {
			t.Fatal("original content modified")
		}
	case "COND-03":
		capped, calls := cappedStore(t, map[storagekit.Capability]bool{storagekit.CapWrite: true})
		_, err := capped.Put(ctx, "cond/x", strings.NewReader("x"), storagekit.WithIfNotExists(true))
		checkCode(t, err, storagekit.Unsupported)
		if calls.Load() != 0 {
			t.Fatal("unexpected backend call")
		}
	case "META-01":
		put(t, s, "meta/1", "x", storagekit.WithContentType("application/json"))
		info, err := s.Stat(ctx, "meta/1")
		must(t, err)
		if info.ContentType != "application/json" {
			t.Fatalf("content_type=%q", info.ContentType)
		}
	case "META-02":
		put(t, s, "meta/2", "x", storagekit.WithMetadata(map[string]string{"owner": "team-a"}))
		info, err := s.Stat(ctx, "meta/2")
		must(t, err)
		if info.Metadata["owner"] != "team-a" {
			t.Fatalf("metadata=%v", info.Metadata)
		}
	case "META-03":
		capped, calls := cappedStore(t, map[storagekit.Capability]bool{storagekit.CapWrite: true})
		_, err := capped.Put(ctx, "meta/x", strings.NewReader("x"), storagekit.WithMetadata(map[string]string{"k": "v"}))
		checkCode(t, err, storagekit.Unsupported)
		if calls.Load() != 0 {
			t.Fatal("unexpected backend call")
		}

	// ---- ERR ----
	case "ERR-01":
		_, err := s.Get(ctx, "err/missing")
		checkCode(t, err, storagekit.NotFound)
	case "ERR-02":
		badCfg, ok := integrationConfig()
		if !ok {
			t.Skip("integration backend not configured")
		}
		badCfg.Credentials.SecretAccessKey = "wrong-secret-it"
		badStore, err := storagekit.Open(badCfg)
		must(t, err)
		defer badStore.Close()
		_, err = badStore.Get(ctx, "err/anything")
		checkCode(t, err, storagekit.AccessDenied)
	case "ERR-03":
		keys := []string{"", "a\x00b", ".", "..", "a/../b", strings.Repeat("x", 1025)}
		for _, k := range keys {
			_, err := s.Put(ctx, k, strings.NewReader("x"))
			checkCode(t, err, storagekit.InvalidArgument)
		}
	case "ERR-04":
		st, err := storagekit.NewStore(fsConfig(), &noopBackend{caps: storagekit.DeclaredCapabilities("csp")})
		must(t, err)
		_, err = st.PresignGet(ctx, "err/x", time.Minute)
		checkCode(t, err, storagekit.Unsupported)
	case "ERR-05":
		f := &faultBackend{caps: caps, seq: []error{storagekit.NewError(storagekit.Throttled, "fs", "Get", "", nil), nil}}
		st := newFaultStore(t, f)
		if got := get(t, st, "err/5"); got != "ok" {
			t.Fatalf("got %q", got)
		}
		if f.calls < 2 || f.calls > 3 {
			t.Fatalf("attempts=%d", f.calls)
		}
	case "ERR-06":
		f := &faultBackend{caps: caps, seq: []error{
			storagekit.NewError(storagekit.Internal, "fs", "Get", "", nil),
			storagekit.NewError(storagekit.Internal, "fs", "Get", "", nil),
			storagekit.NewError(storagekit.Internal, "fs", "Get", "", nil),
			storagekit.NewError(storagekit.Internal, "fs", "Get", "", nil),
		}}
		st := newFaultStore(t, f)
		_, err := st.Get(ctx, "err/6")
		checkCode(t, err, storagekit.Internal)
		if f.calls != 3 {
			t.Fatalf("attempts=%d, want 3", f.calls)
		}
	case "ERR-07":
		f := &blockingFaultBackend{faultBackend: faultBackend{caps: caps}}
		st := newFaultStore(t, f)
		cctx, cancel := context.WithTimeout(ctx, 2*time.Millisecond)
		defer cancel()
		_, err := st.Get(cctx, "err/7")
		checkCode(t, err, storagekit.Timeout)
		if f.calls != 1 {
			t.Fatalf("attempts=%d, want 1", f.calls)
		}
	case "ERR-08":
		f := &faultBackend{caps: caps}
		st := newFaultStore(t, f)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := st.Get(cctx, "err/8")
		checkCode(t, err, storagekit.Cancelled)
		if got := get(t, st, "err/8"); got != "ok" {
			t.Fatalf("follow-up got %q", got)
		}

	// ---- CONC ----
	case "CONC-01":
		var wg sync.WaitGroup
		errCh := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				key := fmt.Sprintf("conc/put/%d", i)
				body := fmt.Sprintf("payload-%d", i)
				if _, err := s.Put(ctx, key, strings.NewReader(body)); err != nil {
					errCh <- err
					return
				}
				rc, err := s.Get(ctx, key)
				if err != nil {
					errCh <- err
					return
				}
				b, err := io.ReadAll(rc)
				_ = rc.Close()
				if err != nil || string(b) != body {
					errCh <- fmt.Errorf("content mismatch for %s: %q %v", key, string(b), err)
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	case "CONC-02":
		put(t, s, "conc/get/shared", "shared-payload")
		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rc, err := s.Get(ctx, "conc/get/shared")
				if err != nil {
					errCh <- err
					return
				}
				b, err := io.ReadAll(rc)
				_ = rc.Close()
				if err != nil || sha(string(b)) != sha("shared-payload") {
					errCh <- fmt.Errorf("sha mismatch for concurrent get: %v", err)
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	case "CONC-03":
		writers := []string{strings.Repeat("A", 128*1024), strings.Repeat("B", 128*1024), strings.Repeat("C", 128*1024)}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, _ = s.Put(ctx, "conc/overwrite/shared", strings.NewReader(writers[i%len(writers)]))
			}(i)
		}
		wg.Wait()
		got := get(t, s, "conc/overwrite/shared")
		valid := false
		for _, w := range writers {
			if got == w {
				valid = true
			}
		}
		if !valid {
			t.Fatal("torn write detected")
		}
	case "CONC-04":
		st, err := storagekit.Open(fsConfig())
		must(t, err)
		must(t, st.Close())
		must(t, st.Close())
		_, err = st.Get(ctx, "x")
		checkCode(t, err, storagekit.Closed)

	// ---- SEC ----
	case "SEC-01":
		var evs []storagekit.OperationEvent
		st, err := storagekit.Open(fsConfig(), storagekit.WithObserver(funcObs(func(ev storagekit.OperationEvent) { evs = append(evs, ev) })))
		must(t, err)
		defer st.Close()
		put(t, st, "sec/1", "x")
		for _, ev := range evs {
			if strings.Contains(fmt.Sprintf("%+v", ev), "http://") || strings.Contains(fmt.Sprintf("%+v", ev), "Signature=") {
				t.Fatal("URL leaked in event")
			}
		}
		err = storagekit.NewError(storagekit.AccessDenied, "cos", "PresignGet", "sec/1", errors.New("https://example/a?X-Amz-Signature=secret"))
		if strings.Contains(err.Error(), "secret") {
			t.Fatal("URL leaked in error")
		}
	case "SEC-02":
		rootCfg := fsConfig()
		rootCfg.Root = "tenant-a/"
		st, err := storagekit.Open(rootCfg)
		must(t, err)
		defer st.Close()
		put(t, st, "/tenant-a/ok.bin", "ok")
		if get(t, st, "tenant-a/ok.bin") != "ok" {
			t.Fatal("root key failed")
		}
		for _, bad := range []string{"/a/../b", "//b", "/a/b", "tenant-a/../b"} {
			_, err := st.Put(ctx, bad, strings.NewReader("x"))
			checkCode(t, err, storagekit.InvalidArgument)
		}
	case "SEC-03":
		err := storagekit.NewError(storagekit.NotFound, "cos", "Get", "a.bin", errors.New("no such key"))
		msg := err.Error()
		if !strings.Contains(msg, "provider=cos") || !strings.Contains(msg, "op=Get") || !strings.Contains(msg, "code=NotFound") {
			t.Fatalf("summary=%s", msg)
		}
	case "SEC-04":
		_, err := s.PresignGet(ctx, "sec/ttl", 8*24*time.Hour)
		checkCode(t, err, storagekit.InvalidArgument)

	default:
		if c.Env == "integration" || len(c.Requires) > 0 || !c.Core {
			return // gated cases are recorded by the runner
		}
		t.Fatalf("no handler for %s", c.ID)
	}
}

func mustJSON(v any) string {
	b, _ := jsonMarshal(v)
	return string(b)
}

func pattern(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte('a' + (i % 26))
	}
	return out
}

type failAfterReader struct {
	data   []byte
	pos    int
	failAt int
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if r.pos >= r.failAt {
		return 0, fmt.Errorf("simulated stream failure at %d", r.pos)
	}
	end := min(len(r.data), r.failAt, r.pos+len(p))
	n := copy(p, r.data[r.pos:end])
	r.pos += n
	return n, nil
}

type funcObs func(storagekit.OperationEvent)

func (f funcObs) OnOperation(ev storagekit.OperationEvent) { f(ev) }
