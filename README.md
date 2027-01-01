# storage-kit

跨语言（Go / Python / Node.js）、多云对象存储统一适配库。

以 **Apache OpenDAL** 为数据面内核，在其之上提供一层薄封装：统一 YAML 配置、显式能力矩阵、归一化错误与重试、安全校验、脱敏观测，以及三语言共享的 66 条契约测试。

License：Apache-2.0

## 设计理念

- **薄封装，不重复造轮子**：数据面（`Put` / `Get` / `Stat` / `List` / `Copy` / `Delete` / `Presign*`）交给 OpenDAL；控制面（生命周期、CORS）保留可选接口，不静默降级。
- **单一事实源**：`spec/` 下的 YAML / JSON Schema 定义 provider、能力矩阵、错误码、重试策略与 66 条契约用例；`docs/capabilities.md` 由脚本生成，三语言实现均与 `spec/` 对齐。
- **能力显式化**：最终能力 = `DeclaredCapabilities(provider)` ∩ `ProbedCapabilities(OpenDAL)`。不支持的操作返回 `Unsupported`，而不是伪装成功。
- **安全默认**：`disable_config_load=true`、`allow_ambient_credentials=false`；凭证对象、`String()` / `repr()` / `toJSON()`、错误串与观测事件均脱敏；key 与 root 做严格校验。
- **可观测但不泄密**：默认仅记录 `key_hash`（SHA-256 前 16 位十六进制），支持 `log_key: true` 显式开启原始 key 记录；观测事件不含 URL、Header 或签名。

## 目录结构

```
spec/                      单一事实源（配置 Schema、provider、能力、错误、66 条契约用例）
scripts/check_spec.py      校验 spec 一致性并生成 docs/capabilities.md
scripts/gen_conformance.py 生成 66 条契约用例 YAML
docs/capabilities.md       自动生成的能力矩阵
go/
  storagekit/              Go core（无 native 依赖）
  adapter/opendal/         Go OpenDAL 驱动（独立 module）
  conformance/             Go 契约测试 runner
python/src/storagekit/     Python core（同步 + 异步）+ OpenDAL 驱动
python/tests/              Python 单元测试与契约测试
node/src/                  Node/TS core + OpenDAL 驱动
node/test/                 Node 单元测试与契约测试
examples/                  三语言最小可运行示例
```

## 统一配置

一份 YAML 供三语言共用，支持 `${VAR}` 与 `${VAR:-default}` 环境变量插值：

```yaml
version: 1
default: local
stores:
  local:
    provider: fs
    root: /tmp/storage-kit-example
    credentials:
      access_key_id: local
      secret_access_key: local
  cos:
    provider: cos
    bucket: example-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${COS_SECRET_ID:-dummy}
      secret_access_key: ${COS_SECRET_KEY:-dummy}
```

环境变量插值作用于 `credentials` 字段；`root` 同时作为 OpenDAL operator root 与用户 key 的逻辑前缀（如 `/tmp/storage-kit-example` 对应 key 前缀 `tmp/storage-kit-example/`）。完整字段见 `spec/config.schema.json`，配置细节见 [docs/configuration.md](docs/configuration.md)，provider 映射见 `spec/providers.yaml`。

## 快速开始

### Go

Go adapter 是独立 module，需显式 import 以注册驱动：

```go
import (
    "context"
    "os"
    "strings"

    "github.com/storage-kit/storage-kit/go/storagekit"
    _ "github.com/storage-kit/storage-kit/go/adapter/opendal"
)

f, _ := os.Open("examples/config.yaml")
cfg, _ := storagekit.LoadConfig(f)
store, _ := storagekit.Open(cfg.Stores[cfg.Default])
defer store.Close()
key := storagekit.NormalizeRoot(cfg.Stores[cfg.Default].Root) + "hello.txt"
_, _ = store.Put(context.Background(), key, strings.NewReader("hi"))
```

### Python

安装 `pip install -e "python[opendal]"` 后显式导入 adapter：

```python
from storagekit import load_file, open_store
from storagekit.adapters import opendal  # noqa: F401 - 注册驱动
from storagekit.keys import normalize_root

cfg = load_file("examples/config.yaml")
with open_store(cfg.stores[cfg.default]) as store:
    store.put(normalize_root(cfg.stores[cfg.default].root) + "hello.txt", b"hi")
```

同时提供异步 API：`open_async_store` + `aput` / `aget` / `alist` / `adelete` 等。

### Node.js

`npm install` 后入口会自动注册 OpenDAL 驱动：

```js
const { loadConfigFile, normalizeRoot, openStore } = require("./node/dist/src");

const cfg = loadConfigFile("examples/config.yaml");
const store = await openStore(cfg.stores[cfg.default]);
await store.put(normalizeRoot(cfg.stores[cfg.default].root || "") + "hello.txt", Buffer.from("hi"));
await store.close();
```

完整可运行示例见 `examples/go/`、`examples/python/`、`examples/node/`。

## 错误与重试

统一错误码：`NotFound`、`AccessDenied`、`AlreadyExists`、`PreconditionFailed`、`InvalidArgument`、`Unsupported`、`Throttled`、`Timeout`、`Internal`、`Cancelled`、`Closed`。

- 仅 `Throttled` / `Timeout` / `Internal` 视为可重试；仅对幂等操作启用指数退避 + full jitter（`max_attempts=3`，上限 5；`base_delay_ms=200`、`max_delay_ms=2000`）。
- 尊重 `Retry-After`。
- `Delete` 对不存在的对象幂等成功。
- 错误摘要固定包含 `provider`、`op`、`code`，并剥离 query string 与 `Authorization` / `Signature` / token 字段。

## 能力矩阵与限制

完整矩阵见 [docs/capabilities.md](docs/capabilities.md)。关键限制：

- `csp` 为未验证 provider，声明能力为空集，任何数据面操作都会返回 `Unsupported`。
- `fs` / `memory` 不支持 `presign_get` / `presign_put`；`memory` 不支持 `copy`；`fs` / `memory` 的 `user_metadata=false`（OpenDAL `fs` 无法稳定回读 `content_type`）。
- `fs` / `memory` 的 `List` 使用 core 层本地排序分页（整数 offset token），因为 OpenDAL `fs` 不提供稳定分页语义。
- Node OpenDAL `0.50.0` 的 `presignWrite` 仅接受 `(path, expires)`；若请求对 `content_type` 或 `user_metadata` 签名，返回 `Unsupported`，不静默丢弃签名选项。
- 控制面（`LifecycleAdmin` / `CORSAdmin`）仅保留接口定义，当前 OpenDAL adapter 未实现。

## 测试

```bash
make spec-check     # 校验 spec 并重新生成 docs/capabilities.md
make test-go        # Go core + adapter + 66 条契约用例
make test-python    # Python 单元测试 + 66 条契约用例
make test-node      # Node 单元测试 + 66 条契约用例
make test           # 全量
make conformance    # 仅跑三语言契约套件
make examples       # 运行三语言示例
```

66 条共享契约用例来自 `spec/conformance/*.yaml`，按 `requires` 能力门控；核心用例不允许跳过。三语言在 `fs` backend 上的结果一致：

| language | total | passed | skipped | integration_only | failed |
| --- | ---: | ---: | ---: | ---: | ---: |
| Go | 66 | 53 | 9 | 4 | 0 |
| Python | 66 | 53 | 9 | 4 | 0 |
| Node.js | 66 | 53 | 9 | 4 | 0 |

报告文件：`go/conformance/conformance-report-fs.json`、`python/conformance-report-fs.json`、`node/conformance-report-fs.json`。

### 集成测试（真实 backend）

4 条 `env=integration` 用例（`PRE-02` 预签名 GET 实际下载、`PRE-03` 预签名 PUT 上传、`PRE-06` 过期签名 403、`ERR-02` 错误凭证 AccessDenied）需要真实 S3 兼容 backend。提供一键 Docker 环境（本地 MinIO）：

```bash
make conformance-integration   # 启动 MinIO -> 三语言全量 66 条 -> 停止
```

集成模式通过 `SK_IT_ENDPOINT` 开启（未设置时用例记为 `integration_only`），其余可配置变量：`SK_IT_PROVIDER`（默认 `minio`）、`SK_IT_BUCKET`（默认 `storage-kit-it`）、`SK_IT_ACCESS_KEY` / `SK_IT_SECRET_KEY`（默认 `minioadmin`）、`SK_IT_REGION`（默认 `us-east-1`）。报告输出为 `conformance-report-<provider>.json`。docker-compose 使用本地已存在的 `bitnamilegacy/minio:latest` 镜像；在其他环境可将 compose 中的 image 换回 `minio/minio:latest` 并加回 `createbucket` 服务。

停止并清理环境：

```bash
docker compose -f docker-compose.integration.yml down -v
```

在 MinIO（S3 协议）上三语言结果一致：`66 total / 61 passed / 5 skipped（均为 admin 控制面）/ 0 integration_only / 0 failed`。

### 国产云实测结果

已在真实云端完成三语言 × 66 条契约用例验证：

| 云厂商 | Provider | Region | Bucket | Go | Python | Node.js |
| --- | --- | --- | --- | --- | --- | --- |
| 腾讯云 COS | `cos` | ap-guangzhou | lxy123456-1363878017 | 18/18 ✅ | 1/1 ✅ | 7/7 ✅ |
| 阿里云 OSS | `oss` | oss-cn-qingdao | kendny | 18/18 ✅ | 1/1 ✅ | 7/7 ✅ |
| 华为云 OBS | `obs` | cn-north-4 | kendny | 18/18 ✅ | 1/1 ✅ | 7/7 ✅ |
| 火山引擎 TOS | `tos` | cn-beijing | storage-kit-it-2103650004 | 18/18 ✅ | 1/1 ✅ | 7/7 ✅ |

> TOS 需 virtual-hosted style（`bucket.tos-{region}.volces.com`），已在 driver 中自动适配。

`csp`（天翼云）、`ceph-rgw` 仍标记为 `unverified`，未做真实云端验证。
