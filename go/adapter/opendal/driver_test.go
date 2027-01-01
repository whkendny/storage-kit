package opendal

import (
	"testing"

	"github.com/storage-kit/storage-kit/go/storagekit"
)

func baseCfg(provider string) storagekit.StoreConfig {
	return storagekit.StoreConfig{
		Provider: provider,
		Bucket:   "example-bucket",
		Region:   "ap-guangzhou",
		Credentials: storagekit.Credentials{
			AccessKeyID: "AKID", SecretAccessKey: "SECRET", SessionToken: "TOKEN",
		},
	}
}

func TestBuildOperatorOptions(t *testing.T) {
	cases := []struct {
		name    string
		cfg     storagekit.StoreConfig
		want    map[string]string
		wantErr bool
	}{
		{
			name: "cos derives endpoint without region key",
			cfg:  baseCfg("cos"),
			want: map[string]string{
				"secret_id": "AKID", "secret_key": "SECRET", "security_token": "TOKEN",
				"bucket": "example-bucket", "endpoint": "https://cos.ap-guangzhou.myqcloud.com",
				"disable_config_load": "true",
			},
		},
		{
			name: "oss maps secret to access_key_secret",
			cfg:  baseCfg("oss"),
			want: map[string]string{
				"access_key_id": "AKID", "access_key_secret": "SECRET", "security_token": "TOKEN",
				"bucket": "example-bucket", "endpoint": "https://oss-ap-guangzhou.aliyuncs.com",
				"region": "ap-guangzhou", "disable_config_load": "true",
			},
		},
		{
			name: "minio path style with explicit endpoint",
			cfg: func() storagekit.StoreConfig {
				c := baseCfg("minio")
				c.Endpoint = "http://127.0.0.1:9000"
				c.Addressing = "path"
				return c
			}(),
			want: map[string]string{
				"endpoint": "http://127.0.0.1:9000", "provider": "minio",
				"enable_virtual_host_style": "false", "bucket": "example-bucket",
				"region": "ap-guangzhou", "disable_config_load": "true",
			},
		},
		{
			name: "literal IP with virtual addressing rejected",
			cfg: func() storagekit.StoreConfig {
				c := baseCfg("ceph-rgw")
				c.Endpoint = "http://10.0.0.1:7480"
				c.Addressing = "virtual"
				return c
			}(),
			wantErr: true,
		},
		{
			name: "ambient credentials opt-in",
			cfg: func() storagekit.StoreConfig {
				c := baseCfg("s3")
				allow := true
				c.Options.AllowAmbientCredentials = &allow
				return c
			}(),
			want: map[string]string{"disable_config_load": "false"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildOperatorOptions(tc.cfg)
			if tc.wantErr {
				if err == nil || storagekit.CodeOf(err) != storagekit.InvalidArgument {
					t.Fatalf("want InvalidArgument, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("option %s = %q, want %q (all: %v)", k, got[k], v, got)
				}
			}
		})
	}
}

func TestCSPDeclaredEmpty(t *testing.T) {
	csp := storagekit.DeclaredCapabilities("csp")
	for _, cap := range storagekit.AllCapabilities {
		if csp.Supports(cap) {
			t.Errorf("csp must not declare %s", cap)
		}
	}
	cos := storagekit.DeclaredCapabilities("cos")
	if !cos.Supports(storagekit.CapPresignGet) || cos.MinPart != 1<<20 {
		t.Fatalf("cos profile unexpected: %+v", cos)
	}
}
