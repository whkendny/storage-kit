package conformance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/storage-kit/storage-kit/go/storagekit"
	_ "github.com/storage-kit/storage-kit/go/adapter/opendal"
	"gopkg.in/yaml.v3"
)

type Case struct {
	ID      string           `yaml:"id"`
	Title   string           `yaml:"title"`
	Core    bool             `yaml:"core"`
	Requires []string        `yaml:"requires"`
	Steps   []map[string]any `yaml:"steps"`
	Assert  string           `yaml:"assert"`
	Cleanup []map[string]any `yaml:"cleanup"`
	Env     string           `yaml:"env"`
}

type Result struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type Report struct {
	Provider        string        `json:"provider"`
	Language        string        `json:"language"`
	Total           int           `json:"total"`
	Passed          int           `json:"passed"`
	Skipped         int           `json:"skipped"`
	IntegrationOnly int           `json:"integration_only"`
	Failed          int           `json:"failed"`
	GeneratedAt     time.Time     `json:"generated_at"`
	Results         []Result      `json:"results"`
}

func specDir() string { return filepath.Join("..", "..", "spec", "conformance") }

func loadCases(t *testing.T) []Case {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(specDir(), "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no conformance spec files: %v", err)
	}
	var all []Case
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Cases []Case `yaml:"cases"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		all = append(all, doc.Cases...)
	}
	if len(all) != 66 {
		t.Fatalf("expected 66 cases, got %d", len(all))
	}
	return all
}

func fsConfig() storagekit.StoreConfig {
	return storagekit.StoreConfig{
		Provider: "fs",
		Credentials: storagekit.Credentials{
			AccessKeyID: "local", SecretAccessKey: "local",
		},
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// integrationConfig returns the real-backend config (Docker MinIO etc.),
// enabled by SK_IT_ENDPOINT.
func integrationConfig() (storagekit.StoreConfig, bool) {
	if os.Getenv("SK_IT_ENDPOINT") == "" {
		return storagekit.StoreConfig{}, false
	}
	return storagekit.StoreConfig{
		Provider: envOr("SK_IT_PROVIDER", "minio"),
		Bucket:   envOr("SK_IT_BUCKET", "storage-kit-it"),
		Region:   envOr("SK_IT_REGION", "us-east-1"),
		Endpoint: os.Getenv("SK_IT_ENDPOINT"),
		Credentials: storagekit.Credentials{
			AccessKeyID:     envOr("SK_IT_ACCESS_KEY", "minioadmin"),
			SecretAccessKey: envOr("SK_IT_SECRET_KEY", "minioadmin"),
		},
	}, true
}

func runCleanup(t *testing.T, s storagekit.Store, cleanup []map[string]any) {
	t.Helper()
	for _, step := range cleanup {
		if step["op"] == "delete" {
			_ = s.Delete(context.Background(), step["key"].(string))
		}
	}
}

func runCleanupPrefix(t *testing.T, s storagekit.Store, prefix string) {
	t.Helper()
	page, err := s.List(context.Background(), prefix+"/", storagekit.WithRecursive(true))
	if err != nil {
		return
	}
	for _, it := range page.Items {
		_ = s.Delete(context.Background(), it.Key)
	}
}

// caseKeys collects every key referenced by steps + cleanup, so a runner can
// pre-clean leftovers of a previous failed run (Delete is idempotent).
func caseKeys(c Case) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range append(append([]map[string]any{}, c.Steps...), c.Cleanup...) {
		if k, ok := m["key"].(string); ok && k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func cleanCaseKeys(t *testing.T, s storagekit.Store, c Case) {
	t.Helper()
	for _, k := range caseKeys(c) {
		_ = s.Delete(context.Background(), k)
	}
}

func joinStrings(ss []string, sep string) string { return strings.Join(ss, sep) }

// TestConformanceFS runs the full 66-case catalog against the fs backend,
// or against the real integration backend when SK_IT_ENDPOINT is set.
func TestConformanceFS(t *testing.T) {
	cases := loadCases(t)
	cfg, integrationMode := integrationConfig()
	provider := "fs"
	if !integrationMode {
		cfg = fsConfig()
	} else {
		provider = cfg.Provider
	}
	out := os.Getenv("SK_CONFORMANCE_REPORT")
	if out == "" {
		out = "conformance-report-" + provider + ".json"
	}
	if abs, err := filepath.Abs(out); err == nil {
		out = abs
	}
	t.Chdir(t.TempDir())
	s, err := storagekit.Open(cfg)
	if err != nil {
		t.Fatalf("open %s store: %v", provider, err)
	}
	defer s.Close()
	caps := s.Capabilities()
	report := Report{Provider: provider, Language: "go", Total: len(cases), GeneratedAt: time.Now().UTC(), Results: make([]Result, 0, len(cases))}

	for _, c := range cases {
		// Clean isolated namespace per case.
		runCleanupPrefix(t, s, c.ID)
		cleanCaseKeys(t, s, c)
		if c.Env == "integration" && !integrationMode {
			report.IntegrationOnly++
			report.Results = append(report.Results, Result{ID: c.ID, Title: c.Title, Status: "integration_only", Reason: "requires HTTP presign or real cloud credentials"})
			continue
		}
		missing := []string{}
		for _, cap := range c.Requires {
			if !caps.Supports(storagekit.Capability(cap)) {
				missing = append(missing, cap)
			}
		}
		if len(missing) > 0 {
			reason := "capability not supported: " + joinStrings(missing, ",")
			if c.Core {
				t.Errorf("core case %s cannot skip: %s", c.ID, reason)
			}
			report.Skipped++
			report.Results = append(report.Results, Result{ID: c.ID, Title: c.Title, Status: "skipped", Reason: reason})
			continue
		}
		ok := t.Run(c.ID, func(t *testing.T) {
			executeCase(t, c, s, caps)
			runCleanup(t, s, c.Cleanup)
		})
		status := "passed"
		if !ok {
			status = "failed"
			report.Failed++
		} else {
			report.Passed++
		}
		report.Results = append(report.Results, Result{ID: c.ID, Title: c.Title, Status: status})
	}

	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if report.Failed > 0 {
		t.Fatalf("conformance: %d failed cases", report.Failed)
	}
}
