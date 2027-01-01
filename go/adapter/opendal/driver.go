// Package opendal is the Apache OpenDAL data-plane driver for storage-kit.
// It is a separate Go module so native libraries never enter core-only builds.
package opendal

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	od "github.com/apache/opendal/bindings/go"
	"github.com/storage-kit/storage-kit/go/storagekit"
)

var providerSchemes = map[string]string{
	"cos": "cos", "csp": "cos", "obs": "obs", "oss": "oss",
	"tos": "s3", "s3": "s3", "minio": "s3", "ceph-rgw": "s3",
	"fs": "fs", "memory": "memory",
}

var credentialKeys = map[string]struct{ id, secret, token string }{
	"cos":      {"secret_id", "secret_key", "security_token"},
	"csp":      {"secret_id", "secret_key", "security_token"},
	"obs":      {"access_key_id", "secret_access_key", "security_token"},
	"oss":      {"access_key_id", "access_key_secret", "security_token"},
	"tos":      {"access_key_id", "secret_access_key", "session_token"},
	"s3":       {"access_key_id", "secret_access_key", "session_token"},
	"minio":    {"access_key_id", "secret_access_key", "session_token"},
	"ceph-rgw": {"access_key_id", "secret_access_key", "session_token"},
}

func init() { Register() }

// Register installs the OpenDAL driver for every supported provider.
func Register() {
	for provider := range providerSchemes {
		storagekit.RegisterDriver(provider, driver{})
	}
}

type driver struct{}

func (driver) Open(cfg storagekit.StoreConfig) (storagekit.Store, error) {
	return driver{}.OpenWithOptions(cfg)
}

func (driver) OpenWithOptions(cfg storagekit.StoreConfig, opts ...storagekit.Option) (storagekit.Store, error) {
	scheme, ok := providerSchemes[cfg.Provider]
	if !ok {
		return nil, storagekit.NewError(storagekit.InvalidArgument, cfg.Provider, "Open", "", fmt.Errorf("unknown provider %q", cfg.Provider))
	}
	odOpts, err := buildOperatorOptions(cfg)
	if err != nil {
		return nil, err
	}
	op, err := od.NewOperator(scheme, odOpts, od.WithTimeout(5*time.Second, 60*time.Second))
	if err != nil {
		return nil, mapError(err, cfg.Provider, "Open", "")
	}
	caps := declaredIntersectProbed(cfg.Provider, op.Info().GetCapability())
	backend := &backend{op: op, provider: cfg.Provider, scheme: scheme, caps: caps}
	return storagekit.NewStore(cfg, backend, opts...)
}

func buildOperatorOptions(cfg storagekit.StoreConfig) (od.OperatorOptions, error) {
	opts := od.OperatorOptions{}
	if cfg.Root != "" {
		opts["root"] = cfg.Root
	} else if cfg.Provider == "fs" {
		if wd, err := os.Getwd(); err == nil {
			opts["root"] = wd
		}
	}
	if cfg.Credentials.AccessKeyID != "" || cfg.Credentials.SecretAccessKey != "" {
		if cfg.Provider == "fs" || cfg.Provider == "memory" {
			// fs/memory ignore credentials; skip kernel config to avoid unknown-key errors.
		} else {
			keys := credentialKeys[cfg.Provider]
			opts[keys.id] = cfg.Credentials.AccessKeyID
			opts[keys.secret] = cfg.Credentials.SecretAccessKey
			if cfg.Credentials.SessionToken != "" {
				opts[keys.token] = cfg.Credentials.SessionToken
			}
		}
	}
	opts["disable_config_load"] = boolString(!cfg.AmbientCredentialsAllowed())

	endpoint := cfg.Endpoint
	if endpoint == "" {
		switch cfg.Provider {
		case "cos":
			endpoint = "https://cos." + cfg.Region + ".myqcloud.com"
		case "obs":
			endpoint = "https://obs." + cfg.Region + ".myhuaweicloud.com"
		case "oss":
			endpoint = "https://oss-" + cfg.Region + ".aliyuncs.com"
		case "tos":
			endpoint = "https://tos-" + cfg.Region + ".volces.com"
		}
	}
	if endpoint != "" {
		opts["endpoint"] = strings.TrimSuffix(endpoint, "/")
	}
	if cfg.Bucket != "" {
		opts["bucket"] = cfg.Bucket
	}
	if cfg.Region != "" && cfg.Provider != "cos" {
		opts["region"] = cfg.Region
	}
	if cfg.Provider == "minio" || cfg.Provider == "ceph-rgw" {
		opts["provider"] = cfg.Provider
	}
	if cfg.Options.DisableListObjectsV2 != nil && *cfg.Options.DisableListObjectsV2 {
		opts["disable_list_objects_v2"] = "true"
	}
	if cfg.Options.CAFile != "" {
		opts["ca_file"] = cfg.Options.CAFile
	}
	if err := applyAddressing(cfg, opts); err != nil {
		return nil, err
	}
	return opts, nil
}

func applyAddressing(cfg storagekit.StoreConfig, opts od.OperatorOptions) error {
	addr := cfg.Addressing
	if addr == "" {
		addr = "auto"
	}
	switch cfg.Provider {
	case "obs", "s3", "tos", "minio", "ceph-rgw":
		virtual := false
		switch addr {
		case "virtual":
			virtual = true
		case "path":
			virtual = false
		case "auto":
			virtual = isVirtualHostDefault(cfg)
		}
		if virtual && isLiteralIP(opts["endpoint"]) {
			return storagekit.NewError(storagekit.InvalidArgument, cfg.Provider, "Open", "", fmt.Errorf("literal IP endpoint requires addressing: path"))
		}
		opts["enable_virtual_host_style"] = boolString(virtual)
	case "oss":
		if addr == "virtual" || addr == "path" {
			opts["addressing_style"] = addr
		}
	case "cos", "csp":
		// COS uses endpoint/bucket conventions; no explicit addressing option.
	}
	return nil
}

func isVirtualHostDefault(cfg storagekit.StoreConfig) bool {
	if cfg.Provider == "s3" && cfg.Endpoint == "" {
		return true
	}
	if cfg.Provider == "obs" && cfg.Endpoint != "" &&
		(strings.Contains(cfg.Endpoint, ".myhuaweicloud.com") || strings.Contains(cfg.Endpoint, ".huaweicloud.com")) {
		return true
	}
	// 火山引擎 TOS (tos) requires virtual-hosted style: bucket.endpoint/key
	if cfg.Provider == "tos" {
		return true
	}
	return false
}

func isLiteralIP(endpoint string) bool {
	host := endpoint
	if idx := strings.Index(host, "://"); idx >= 0 {
		host = host[idx+3:]
	}
	if idx := strings.IndexByte(host, '/'); idx >= 0 {
		host = host[:idx]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return net.ParseIP(host) != nil
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
