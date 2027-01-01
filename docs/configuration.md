# 配置参考

三语言共用同一份 YAML 配置，Schema 见 `spec/config.schema.json`。

## 顶层结构

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version` | int | 必须为 `1` |
| `default` | string | 默认 store 名，可选；若指定必须存在于 `stores` |
| `stores` | map<string, StoreConfig> | 命名 store 集合，至少 1 个 |

## StoreConfig

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `provider` | string | `cos` / `csp` / `obs` / `oss` / `tos` / `s3` / `minio` / `ceph-rgw` / `fs` / `memory` |
| `bucket` | string | 除 `fs`、`memory` 外必填 |
| `region` | string | 区域；`cos` 在未指定 `endpoint` 时必填 |
| `endpoint` | string | `csp` / `tos` / `minio` / `ceph-rgw` 必填；不得包含凭证、bucket 路径、query 或 fragment |
| `root` | string | 逻辑根目录，用于限制 key 范围；最终传给 OpenDAL operator |
| `addressing` | string | `auto` / `path` / `virtual`，默认 `auto`；literal IP + `virtual` 返回 `InvalidArgument` |
| `credentials` | Credentials | 见下 |
| `options` | StoreOptions | 见下 |

## Credentials

| 字段 | 说明 |
| --- | --- |
| `access_key_id` | 必填（三语言 core 均要求非空；`fs` / `memory` 的 adapter 会忽略它） |
| `secret_access_key` | 必填 |
| `session_token` | 可选，映射到 COS `security_token` 等临时凭证字段 |

凭证对象在 `String()` / `GoString()` / `repr()` / `toJSON()` / `MarshalJSON()` 中一律输出 `***`。

## StoreOptions

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `part_size` | 8MiB | 分片大小；按 provider 的 `min_part` / `max_part` clamp |
| `concurrency` | 4 | 并发度，范围 1..64 |
| `max_attempts` | 3 | 最大尝试次数，范围 1..5 |
| `allow_ambient_credentials` | `false` | 是否允许从环境变量 / 实例元数据读取凭证 |
| `disable_list_objects_v2` | `false` | 兼容开关 |
| `ca_file` | `""` | 自定义 CA 证书路径 |
| `log_key` | `false` | 观测事件是否记录原始 key（默认仅记录 SHA-256 前 16 位 hex） |
| `max_presign_ttl_seconds` | provider 上限 | 预签名 TTL 上限覆盖 |

## 环境变量插值

`credentials` 下的 `access_key_id` / `secret_access_key` / `session_token` 支持 `${VAR}` 与 `${VAR:-default}`（其他字段按字面值解析）：

- 变量未设置且无默认值：`InvalidArgument`，且错误消息不包含配置中的其他凭证。
- 插值后仍残留 `${` 的凭证字段：`InvalidArgument`。
- 安全性：默认 `disable_config_load=true` 传给 OpenDAL，禁止内核自行读取环境配置。

## Key 与 Root 规则

- `root` 同时作为 OpenDAL operator 的 root 选项与用户视角的逻辑 key 前缀。归一化规则为「去掉前导 `/` 与尾部 `/`，补一个尾部 `/`」，例如 `/tmp/data` → `tmp/data/`、`tenant-a/` → `tenant-a/`、`""` 或 `/` → `""`。
- 用户 key 需包含归一化后的 root 前缀，例如 root 为 `/tmp/storage-kit-example` 时，用户 key 为 `tmp/storage-kit-example/examples/hello.txt`，传给 OpenDAL 的 backend-relative key 为 `examples/hello.txt`。
- 用户 key 不得为空、不得包含 NUL、必须为合法 UTF-8、不得超过 1024 字节。
- 拒绝 `.`、`..` 分段以及前导 `/`、`//`；归一化后不得逃逸 `root`。
- core 将用户 key 转换为 backend-relative key 后传给 OpenDAL；返回的 `ObjectInfo.key` 与 `ListPage.items[].key` 会还原为用户视角的 key。
- `List` 的 `prefix` 同样做 `..` 与 root 逃逸校验。
- 三语言均提供 `NormalizeRoot` / `normalize_root` / `normalizeRoot` 辅助函数，可从配置推算 key 前缀。

## 命令与选项

| 操作 | 选项 |
| --- | --- |
| `Put` | `content_type`、`metadata`、`if_not_exists`、`part_size`、`concurrency` |
| `Get` | `offset`、`size` |
| `List` | `recursive`、`page_size`、`token` |
| `Copy` | 预留 `CopyOptions` |
| `PresignGet` / `PresignPut` | `ttl`（Go 为 `time.Duration`，Python 为秒 float，Node 为秒 number） |

预签名 TTL 必须 `1s <= ttl <= max_ttl`，否则返回 `InvalidArgument`。
