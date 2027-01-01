package storagekit

import (
	"slices"
	"time"
)

// Capability names come from spec/capabilities.yaml (single source of truth).
type Capability string

const (
	CapStat              Capability = "stat"
	CapRead              Capability = "read"
	CapReadRange         Capability = "read_range"
	CapWrite             Capability = "write"
	CapWriteEmpty        Capability = "write_empty"
	CapWriteStream       Capability = "write_stream"
	CapWriteMultipart    Capability = "write_multipart"
	CapList              Capability = "list"
	CapListRecursive     Capability = "list_recursive"
	CapCopy              Capability = "copy"
	CapDelete            Capability = "delete"
	CapPresignGet        Capability = "presign_get"
	CapPresignPut        Capability = "presign_put"
	CapWriteIfNotExists  Capability = "write_if_not_exists"
	CapUserMetadata      Capability = "user_metadata"
	CapChecksum          Capability = "checksum"
	CapAdminLifecycle    Capability = "admin_lifecycle"
	CapAdminCORS         Capability = "admin_cors"
)

var AllCapabilities = []Capability{
	CapStat, CapRead, CapReadRange, CapWrite, CapWriteEmpty, CapWriteStream,
	CapWriteMultipart, CapList, CapListRecursive, CapCopy, CapDelete,
	CapPresignGet, CapPresignPut, CapWriteIfNotExists, CapUserMetadata,
	CapChecksum, CapAdminLifecycle, CapAdminCORS,
}

const (
	DefaultPartSize    int64 = 8 * 1024 * 1024
	DefaultConcurrency int   = 4
	DefaultListPageMax int   = 1000
	MaxPresignTTL            = 7 * 24 * time.Hour
	MinPresignTTL            = time.Second
	MultipartThreshold int64 = 16 * 1024 * 1024
)

// Capabilities is the queryable capability model of a Store.
type Capabilities struct {
	Provider      string
	Scheme        string
	Source        string // "declared" | "probed"
	caps          map[Capability]bool
	MinPart       int64
	MaxPart       int64
	ListPageMax   int
	DeleteMaxSize int
	PresignMaxTTL time.Duration
}

func NewCapabilities(provider, scheme, source string, caps map[Capability]bool) Capabilities {
	copyCaps := make(map[Capability]bool, len(caps))
	for k, v := range caps {
		copyCaps[k] = v
	}
	return Capabilities{
		Provider:      provider,
		Scheme:        scheme,
		Source:        source,
		caps:          copyCaps,
		MaxPart:       5 * 1024 * 1024 * 1024,
		ListPageMax:   DefaultListPageMax,
		PresignMaxTTL: MaxPresignTTL,
	}
}

func (c Capabilities) Supports(cap Capability) bool {
	return c.caps != nil && c.caps[cap]
}

func (c Capabilities) List() []Capability {
	out := make([]Capability, 0, len(AllCapabilities))
	for _, cap := range AllCapabilities {
		if c.Supports(cap) {
			out = append(out, cap)
		}
	}
	slices.Sort(out)
	return out
}

// Intersect returns the effective capabilities (declared ∩ probed).
func (c Capabilities) Intersect(other Capabilities) Capabilities {
	out := NewCapabilities(c.Provider, c.Scheme, "probed", map[Capability]bool{})
	for _, cap := range AllCapabilities {
		out.caps[cap] = c.Supports(cap) && other.Supports(cap)
	}
	out.MinPart = max(c.MinPart, other.MinPart)
	if c.MaxPart > 0 && other.MaxPart > 0 {
		out.MaxPart = min(c.MaxPart, other.MaxPart)
	} else if c.MaxPart > 0 {
		out.MaxPart = c.MaxPart
	} else {
		out.MaxPart = other.MaxPart
	}
	out.ListPageMax = minPositive(c.ListPageMax, other.ListPageMax)
	out.DeleteMaxSize = minPositive(c.DeleteMaxSize, other.DeleteMaxSize)
	out.PresignMaxTTL = minPositiveDuration(c.PresignMaxTTL, other.PresignMaxTTL)
	return out
}

func minPositive(a, b int) int {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}

func minPositiveDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}

// ClampPartSize clamps requested part size to provider [min_part, max_part].
func (c Capabilities) ClampPartSize(size int64) int64 {
	if size <= 0 {
		return 0
	}
	lo := max(c.MinPart, 1)
	hi := c.MaxPart
	if hi <= 0 {
		hi = 5 * 1024 * 1024 * 1024
	}
	return min(max(size, lo), hi)
}

// MaxPresignTTLFor returns min(7d, provider cap).
func (c Capabilities) MaxPresignTTLFor() time.Duration {
	if c.PresignMaxTTL <= 0 {
		return MaxPresignTTL
	}
	return min(c.PresignMaxTTL, MaxPresignTTL)
}

// DeclaredCapabilities returns the declared profile from spec/capabilities.yaml.
func DeclaredCapabilities(provider string) Capabilities {
	return declaredProfile(provider)
}

// declaredProfile mirrors spec/capabilities.yaml; checked by spec_test.go.
func declaredProfile(provider string) Capabilities {
	profiles := map[string]map[Capability]bool{
		"cos": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"csp": {},
		"obs": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapUserMetadata: true,
		},
		"oss": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"eos": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"s3": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"minio": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"ceph-rgw": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapPresignGet: true, CapPresignPut: true,
			CapWriteIfNotExists: true, CapUserMetadata: true,
		},
		"fs": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapWriteMultipart: true, CapList: true, CapListRecursive: true,
			CapCopy: true, CapDelete: true, CapWriteIfNotExists: true,
		},
		"memory": {
			CapStat: true, CapRead: true, CapReadRange: true, CapWrite: true, CapWriteEmpty: true,
			CapWriteStream: true, CapList: true, CapListRecursive: true, CapDelete: true,
			CapWriteIfNotExists: true,
		},
	}
	profile, ok := profiles[provider]
	if !ok {
		return NewCapabilities(provider, provider, "declared", map[Capability]bool{})
	}
	c := NewCapabilities(provider, provider, "declared", profile)
	switch provider {
	case "cos", "csp":
		c.MinPart = 1024 * 1024
	case "obs", "eos", "s3", "minio", "ceph-rgw":
		c.MinPart = 5 * 1024 * 1024
	case "oss":
		c.MinPart = 100 * 1024
		c.DeleteMaxSize = 1000
	}
	return c
}
