package storagekit

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func specPath(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "spec", rel)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("spec file missing: %s: %v", p, err)
	}
	return p
}

func TestSpecConsistency(t *testing.T) {
	data, err := os.ReadFile(specPath(t, "capabilities.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var caps struct {
		Capabilities []string                       `yaml:"capabilities"`
		Profiles     map[string]map[string]any      `yaml:"profiles"`
	}
	if err := yaml.Unmarshal(data, &caps); err != nil {
		t.Fatal(err)
	}
	if len(caps.Capabilities) != len(AllCapabilities) {
		t.Fatalf("capability count mismatch: spec=%d go=%d", len(caps.Capabilities), len(AllCapabilities))
	}
	for i, name := range caps.Capabilities {
		if string(AllCapabilities[i]) != name {
			t.Fatalf("capability[%d] mismatch: spec=%s go=%s", i, name, AllCapabilities[i])
		}
	}
	for provider, prof := range caps.Profiles {
		declared := DeclaredCapabilities(provider)
		for _, cap := range AllCapabilities {
			want, _ := prof[string(cap)].(bool)
			if declared.Supports(cap) != want {
				t.Errorf("%s capability %s mismatch: spec=%v go=%v", provider, cap, want, declared.Supports(cap))
			}
		}
	}

	errData, err := os.ReadFile(specPath(t, "errors.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var errSpec struct {
		Codes map[string]struct {
			Retryable bool `yaml:"retryable"`
		} `yaml:"codes"`
	}
	if err := yaml.Unmarshal(errData, &errSpec); err != nil {
		t.Fatal(err)
	}
	for code, def := range errSpec.Codes {
		e := NewError(Code(code), "test", "Op", "", nil)
		if e.Temporary != def.Retryable {
			t.Errorf("error %s temporary mismatch: spec=%v code=%v", code, def.Retryable, e.Temporary)
		}
	}

	files, err := filepath.Glob(filepath.Join("..", "..", "spec", "conformance", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Cases []struct {
				ID string `yaml:"id"`
			} `yaml:"cases"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		for _, c := range doc.Cases {
			if seen[c.ID] {
				t.Fatalf("duplicate conformance case %s", c.ID)
			}
			seen[c.ID] = true
		}
	}
	if len(seen) != 66 {
		t.Fatalf("expected 66 conformance cases, got %d", len(seen))
	}
}
