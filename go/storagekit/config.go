package storagekit

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigFile is the multi-store YAML configuration (spec/config.schema.json).
type ConfigFile struct {
	Version int                    `yaml:"version" json:"version"`
	Default string                 `yaml:"default,omitempty" json:"default,omitempty"`
	Stores  map[string]StoreConfig `yaml:"stores" json:"stores"`
}

// StoreConfig is a single named store configuration.
type StoreConfig struct {
	Provider    string            `yaml:"provider" json:"provider"`
	Bucket      string            `yaml:"bucket,omitempty" json:"bucket,omitempty"`
	Region      string            `yaml:"region,omitempty" json:"region,omitempty"`
	Endpoint    string            `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Root        string            `yaml:"root,omitempty" json:"root,omitempty"`
	Addressing  string            `yaml:"addressing,omitempty" json:"addressing,omitempty"`
	Credentials Credentials       `yaml:"credentials" json:"credentials"`
	Options     StoreOptions      `yaml:"options,omitempty" json:"options,omitempty"`
}

// Credentials holds access keys; String/GoString/MarshalJSON always redact.
type Credentials struct {
	AccessKeyID     string `yaml:"access_key_id" json:"access_key_id"`
	SecretAccessKey string `yaml:"secret_access_key" json:"secret_access_key"`
	SessionToken    string `yaml:"session_token,omitempty" json:"session_token,omitempty"`
}

// StoreOptions holds tunables with defaults from spec/errors.yaml and §11.
type StoreOptions struct {
	PartSize                 *int64 `yaml:"part_size,omitempty" json:"part_size,omitempty"`
	Concurrency              *int   `yaml:"concurrency,omitempty" json:"concurrency,omitempty"`
	MaxAttempts              *int   `yaml:"max_attempts,omitempty" json:"max_attempts,omitempty"`
	AllowAmbientCredentials  *bool  `yaml:"allow_ambient_credentials,omitempty" json:"allow_ambient_credentials,omitempty"`
	DisableListObjectsV2     *bool  `yaml:"disable_list_objects_v2,omitempty" json:"disable_list_objects_v2,omitempty"`
	CAFile                   string `yaml:"ca_file,omitempty" json:"ca_file,omitempty"`
	LogKey                   *bool  `yaml:"log_key,omitempty" json:"log_key,omitempty"`
	MaxPresignTTLSeconds     *int   `yaml:"max_presign_ttl_seconds,omitempty" json:"max_presign_ttl_seconds,omitempty"`
}

const redacted = "***"

func (c Credentials) String() string  { return "Credentials{access_key_id:***, secret_access_key:***, session_token:***}" }
func (c Credentials) GoString() string { return c.String() }

func (c Credentials) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{
		"access_key_id": redacted, "secret_access_key": redacted, "session_token": redacted,
	})
}

func (c StoreConfig) String() string {
	return fmt.Sprintf("StoreConfig{provider:%s bucket:%s region:%s endpoint:%s root:%s credentials:%s}",
		c.Provider, c.Bucket, c.Region, c.Endpoint, c.Root, c.Credentials.String())
}
func (c StoreConfig) GoString() string { return c.String() }

// Redacted returns a copy with secrets replaced by ***.
func (c StoreConfig) Redacted() StoreConfig {
	c.Credentials = Credentials{AccessKeyID: redacted, SecretAccessKey: redacted, SessionToken: redacted}
	return c
}

// MarshalJSON never emits plaintext credentials.
func (c StoreConfig) MarshalJSON() ([]byte, error) {
	type alias StoreConfig
	return json.Marshal(alias(c.Redacted()))
}

var envVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// InterpolateEnv expands ${VAR} and ${VAR:-default} in configuration strings.
// Missing variables without a default return InvalidArgument (never the literal).
func InterpolateEnv(s string, lookup func(string) (string, bool)) (string, error) {
	var firstErr error
	out := envVarPattern.ReplaceAllStringFunc(s, func(match string) string {
		sub := envVarPattern.FindStringSubmatch(match)
		name, def := sub[1], sub[2]
		if val, ok := lookup(name); ok {
			return val
		}
		if strings.Contains(match, ":-") {
			return def
		}
		if firstErr == nil {
			firstErr = NewError(InvalidArgument, "", "Config", "", fmt.Errorf("environment variable %s is not set", name))
		}
		return ""
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

// LoadConfig parses and validates a multi-store YAML configuration.
func LoadConfig(r io.Reader) (*ConfigFile, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, NewError(InvalidArgument, "", "Config", "", err)
	}
	return ParseConfig(data)
}

// LoadFile reads a YAML configuration from disk.
func LoadFile(path string) (*ConfigFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, NewError(InvalidArgument, "", "Config", "", err)
	}
	return ParseConfig(data)
}

// ParseConfig validates version, interpolates credentials and checks each store.
func ParseConfig(data []byte) (*ConfigFile, error) {
	var cf ConfigFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		return nil, NewError(InvalidArgument, "", "Config", "", err)
	}
	if cf.Version != 1 {
		return nil, NewError(InvalidArgument, "", "Config", "", fmt.Errorf("unsupported config version %d", cf.Version))
	}
	if len(cf.Stores) == 0 {
		return nil, NewError(InvalidArgument, "", "Config", "", fmt.Errorf("stores must not be empty"))
	}
	if cf.Default != "" {
		if _, ok := cf.Stores[cf.Default]; !ok {
			return nil, NewError(InvalidArgument, "", "Config", "", fmt.Errorf("default store %q does not exist", cf.Default))
		}
	}
	lookup := os.LookupEnv
	for name, cfg := range cf.Stores {
		interpolated, err := interpolateCredentials(cfg, lookup)
		if err != nil {
			return nil, NewError(InvalidArgument, cfg.Provider, "Config", "", fmt.Errorf("store %s: %w", name, err))
		}
		if err := interpolated.Validate(); err != nil {
			if e, ok := AsError(err); ok {
				e.Cause = fmt.Errorf("store %s: %v", name, e.Cause)
			}
			return nil, err
		}
		cf.Stores[name] = interpolated
	}
	return &cf, nil
}

func interpolateCredentials(cfg StoreConfig, lookup func(string) (string, bool)) (StoreConfig, error) {
	fields := []*string{
		&cfg.Credentials.AccessKeyID,
		&cfg.Credentials.SecretAccessKey,
		&cfg.Credentials.SessionToken,
	}
	for _, f := range fields {
		if *f == "" {
			continue
		}
		v, err := InterpolateEnv(*f, lookup)
		if err != nil {
			return cfg, err
		}
		*f = v
	}
	return cfg, nil
}

// Validate checks a single StoreConfig per RFC §7.2 and §7.4.
func (c StoreConfig) Validate() error {
	p := c.Provider
	fail := func(msg string) error {
		return NewError(InvalidArgument, p, "Config", "", fmt.Errorf("%s", msg))
	}
	if !knownProvider(p) {
		return fail("unknown provider " + quote(p))
	}
	if p != "fs" && p != "memory" {
		if c.Bucket == "" {
			return fail("bucket is required for provider " + p)
		}
	}
	if c.Addressing != "" && c.Addressing != "auto" && c.Addressing != "path" && c.Addressing != "virtual" {
		return fail("invalid addressing " + quote(c.Addressing))
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fail("invalid endpoint")
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fail("endpoint must not contain credentials, bucket path, query or fragment")
		}
	}
	if endpointRequired(p) && c.Endpoint == "" {
		return fail("endpoint is required for provider " + p)
	}
	if p == "cos" && c.Endpoint == "" && c.Region == "" {
		return fail("region or endpoint is required for provider cos")
	}
	if strings.Contains(c.Credentials.AccessKeyID, "${") || strings.Contains(c.Credentials.SecretAccessKey, "${") {
		return fail("unresolved credential interpolation")
	}
	if c.Credentials.AccessKeyID == "" || c.Credentials.SecretAccessKey == "" {
		return fail("credentials.access_key_id and credentials.secret_access_key are required")
	}
	if c.Options.MaxAttempts != nil && (*c.Options.MaxAttempts < 1 || *c.Options.MaxAttempts > 5) {
		return fail("max_attempts must be 1..5")
	}
	if c.Options.Concurrency != nil && (*c.Options.Concurrency < 1 || *c.Options.Concurrency > 64) {
		return fail("concurrency must be 1..64")
	}
	if c.Options.PartSize != nil && *c.Options.PartSize < 0 {
		return fail("part_size must be non-negative")
	}
	return nil
}

// AmbientCredentialsAllowed returns options.allow_ambient_credentials (default false).
func (c StoreConfig) AmbientCredentialsAllowed() bool {
	return c.Options.AllowAmbientCredentials != nil && *c.Options.AllowAmbientCredentials
}

func knownProvider(p string) bool {
	switch p {
	case "cos", "csp", "obs", "oss", "tos", "s3", "minio", "ceph-rgw", "fs", "memory":
		return true
	}
	return false
}

func endpointRequired(p string) bool {
	// tos 已在 adapter 层配置 endpoint 模板（https://tos-{region}.volces.com），
	// 与 cos/obs/oss 一样允许只靠 region 自动拼接，不再强制显式 endpoint。
	switch p {
	case "csp", "minio", "ceph-rgw":
		return true
	}
	return false
}

func quote(s string) string { return strconv.Quote(s) }

// ParseSize parses size strings such as "8MiB", "100KiB", "5GiB" or plain bytes.
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	units := []struct {
		suffix string
		mult   int64
	}{
		{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
		{"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			n, err := strconv.ParseInt(strings.TrimSuffix(s, u.suffix), 10, 64)
			if err != nil {
				return 0, err
			}
			return n * u.mult, nil
		}
	}
	return strconv.ParseInt(s, 10, 64)
}
