module github.com/storage-kit/storage-kit/examples/go

go 1.26.0

require (
	github.com/storage-kit/storage-kit/go v0.0.0
	github.com/storage-kit/storage-kit/go/adapter/opendal v0.0.0
)

require (
	github.com/apache/opendal/bindings/go v0.2.0 // indirect
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	golang.org/x/sys v0.50.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	opendal.apache.org/go/artifacts/darwin-arm64 v0.60.0 // indirect
	opendal.apache.org/go/artifacts/linux-amd64 v0.60.0 // indirect
	opendal.apache.org/go/artifacts/linux-arm64 v0.60.0 // indirect
	opendal.apache.org/go/artifacts/windows-amd64 v0.60.0 // indirect
	opendal.apache.org/go/artifacts/windows-arm64 v0.60.0 // indirect
)

replace github.com/storage-kit/storage-kit/go => ../../go

replace github.com/storage-kit/storage-kit/go/adapter/opendal => ../../go/adapter/opendal
