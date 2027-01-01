# 能力矩阵（由 spec/capabilities.yaml 自动生成，请勿手改）

运行时能力 = `declared`（本表）∩ `probed`（OpenDAL 内核声明）。

| provider | scheme | 状态 | stat | read | read_range | write | write_empty | write_stream | write_multipart | list | list_recursive | copy | delete | presign_get | presign_put | write_if_not_exists | user_metadata | checksum | 最小分片 | 最大分片 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| cos | cos | documented | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 1MiB | 5GiB |
| csp | cos | unverified | — | — | — | — | — | — | — | — | — | — | — | — | — | — | — | — | 1MiB | 5GiB |
| obs | obs | documented | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | ✅ | — | 5MiB | 5GiB |
| oss | oss | documented | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 100KiB | 5GiB |
| tos | s3 | unverified | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 5MiB | 5GiB |
| s3 | s3 | documented | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 5MiB | 5GiB |
| minio | s3 | documented | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 5MiB | 5GiB |
| ceph-rgw | s3 | unverified | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | 5MiB | 5GiB |
| fs | fs | reference | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | — | ✅ | — | — | 0 | 5GiB |
| memory | memory | reference | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | ✅ | ✅ | — | ✅ | — | — | ✅ | — | — | 0 | 5GiB |

## 契约用例统计

- 总用例数：66
- 核心用例（不允许跳过）：42
- 能力门控用例：24
- 集成环境用例（env=integration）：4
