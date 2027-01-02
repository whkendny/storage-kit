# storage-kit

跨语言（Go / Python / Node.js）多云对象存储统一适配库。

以 **Apache OpenDAL** 为数据面内核，在其之上提供一层薄封装：统一 YAML 配置、显式能力矩阵、归一化错误与重试、安全校验、脱敏观测，以及三语言共享的 66 条契约测试。

> License: Apache-2.0

---

## 目录

- [适用场景](#适用场景)
- [核心特性](#核心特性)
- [支持后端](#支持后端)
- [安装](#安装)
- [快速开始](#快速开始)
- [统一配置](#统一配置)
- [API 参考](#api-参考)
- [错误处理与重试](#错误处理与重试)
- [能力矩阵](#能力矩阵)
- [测试](#测试)
- [项目结构](#项目结构)
- [设计理念](#设计理念)

---

## 适用场景

- 同一份业务代码需要在 **Go / Python / Node.js** 三种运行时之间迁移或并行使用，且需要一致的存储语义
- 需要在本地开发（`fs` / `memory`）与生产云存储（COS / OSS / OBS / TOS / S3）之间无痛切换
- 需要统一的错误码、重试策略与脱敏观测，避免各后端 SDK 行为不一致带来的隐患

## 核心特性

| 特性 | 说明 |
| --- | --- |
| 统一 API | 三语言共享同一套数据面操作：`Put` / `Get` / `Stat` / `List` / `Copy` / `Delete` / `Presign*` |
| 统一配置 | 一份 YAML 供三语言共用，支持 `${VAR}` 环境变量插值 |
| 显式能力 | 运行时能力 = `声明能力 ∩ 探测能力`，不支持的操作返回 `Unsupported` 而非静默降级 |
| 安全默认 | 凭证对象序列化一律输出 `***`；观测事件仅记录 key 的 SHA-256 摘要 |
| 幂等重试 | 仅对可重试错误（`Throttled` / `Timeout` / `Internal`）与幂等操作启用指数退避 + full jitter |
| 契约测试 | 66 条共享用例由 `spec/conformance/*.yaml` 驱动，三语言 runner 自动对齐 |

## 支持后端

| provider | 云服务 | 协议 | 验证状态 |
| --- | --- | --- | --- |
| `cos` | 腾讯云 COS | cos | ✅ 已验证 |
| `oss` | 阿里云 OSS | oss | ✅ 已验证 |
| `obs` | 华为云 OBS | obs | ✅ 已验证 |
| `tos` | 火山引擎 TOS | s3 (vhost) | ✅ 已验证 |
| `s3` | 标准 S3 | s3 | 📄 已文档化 |
| `minio` | MinIO | s3 | ✅ 已验证（本地集成） |
| `ceph-rgw` | Ceph RGW | s3 | ⚠️ 未验证 |
| `csp` | 腾讯云 COS 私有化 | cos | ⚠️ 未验证 |
| `fs` | 本地文件系统 | fs | 🧪 参考实现 |
| `memory` | 内存 | memory | 🧪 参考实现 |

## 安装

### Go

Go core 与 OpenDAL adapter 是两个独立 module：

```bash
# core（零第三方 native 依赖）
go get github.com/storage-kit/storage-kit/go/storagekit

# OpenDAL adapter（独立 module，需显式 import 以注册驱动）
go get github.com/storage-kit/storage-kit/go/adapter/opendal
```

要求 Go ≥ 1.22。

### Python

```bash
# 仅 core（PyYAML 依赖）
pip install storagekit

# 含 OpenDAL 驱动
pip install "storagekit[opendal]"
```

要求 Python ≥ 3.11，OpenDAL 绑定版本 `0.48.0`。

### Node.js

```bash
npm install storage-kit
```

要求 Node.js ≥ 20。OpenDAL 绑定版本 `0.50.0`。

## 快速开始

以下示例使用 `examples/config.yaml` 中的 `local`（fs）后端，可直接运行。

### Go

```go
package main

import (
    "context"
    "fmt"
    "io"
    "os"
    "strings"

    _ "github.com/storage-kit/storage-kit/go/adapter/opendal" // 注册驱动
    "github.com/storage-kit/storage-kit/go/storagekit"
)

func main() {
    f, _ := os.Open("examples/config.yaml")
    defer f.Close()

    cfg, _ := storagekit.LoadConfig(f)
    store, _ := storagekit.Open(cfg.Stores[cfg.Default])
    defer store.Close()

    ctx := context.Background()
    key := storagekit.NormalizeRoot(cfg.Stores[cfg.Default].Root) + "hello.txt"

    // 写入
    if _, err := store.Put(ctx, key, strings.NewReader("hello")); err != nil {
        panic(err)
    }

    // 读取
    r, _ := store.Get(ctx, key)
    body, _ := io.ReadAll(r)
    r.Close()
    fmt.Println(string(body)) // hello

    // 删除
    store.Delete(ctx, key)
}
```

> **注意**：Go 与 Python 要求显式 import adapter 以注册 provider 驱动；Node.js 入口自动注册。

### Python（同步）

```python
from storagekit import load_file, open_store
from storagekit.adapters import opendal  # noqa: F401 - 注册驱动
from storagekit.keys import normalize_root

cfg = load_file("examples/config.yaml")
with open_store(cfg.stores[cfg.default]) as store:
    prefix = normalize_root(cfg.stores[cfg.default].root)

    # 写入
    key = prefix + "hello.txt"
    store.put(key, b"hello")

    # 读取
    with store.get(key) as r:
        print(r.read().decode())  # hello

    # 列出
    page = store.list(prefix)
    for item in page.items:
        print(item.key, item.size)

    # 删除
    store.delete(key)
```

### Python（异步）

```python
import asyncio
from storagekit import load_file, open_async_store
from storagekit.adapters import opendal  # noqa: F401

async def main():
    cfg = load_file("examples/config.yaml")
    store = open_async_store(cfg.stores[cfg.default])
    try:
        key = normalize_root(cfg.stores[cfg.default].root) + "hello.txt"
        await store.aput(key, b"hello")
        with await store.aget(key) as r:
            print(r.read().decode())
        await store.adelete(key)
    finally:
        await store.aclose()

asyncio.run(main())
```

### Node.js

```javascript
const { loadConfigFile, normalizeRoot, openStore } = require("storage-kit");

async function main() {
    const cfg = loadConfigFile("examples/config.yaml");
    const store = await openStore(cfg.stores[cfg.default]);
    try {
        const prefix = normalizeRoot(cfg.stores[cfg.default].root || "");

        // 写入
        const key = prefix + "hello.txt";
        await store.put(key, Buffer.from("hello"));

        // 读取
        const chunks = [];
        for await (const chunk of await store.get(key)) chunks.push(chunk);
        console.log(Buffer.concat(chunks).toString()); // hello

        // 列出
        const page = await store.list(prefix);
        for (const item of page.items) {
            console.log(item.key, item.size);
        }

        // 删除
        await store.delete(key);
    } finally {
        await store.close();
    }
}

main().catch(console.error);
```

完整可运行示例见 [`examples/`](examples/)。

## 统一配置

一份 YAML 供三语言共用：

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
    bucket: my-bucket-1250000000
    region: ap-guangzhou
    credentials:
      access_key_id: ${COS_SECRET_ID}
      secret_access_key: ${COS_SECRET_KEY}
```

**环境变量插值**：`credentials` 下的字段支持 `${VAR}` 与 `${VAR:-default}` 语法，其余字段按字面值解析。

**endpoint 缺省模板**：当 `endpoint` 留空时，adapter 会按 provider 自动拼接公有云域名（region 必填）：

| provider | 缺省 endpoint | addressing 默认 |
| --- | --- | --- |
| `cos` | `https://cos.{region}.myqcloud.com` | path |
| `oss` | `https://oss-{region}.aliyuncs.com` | virtual |
| `obs` | `https://obs.{region}.myhuaweicloud.com` | virtual（匹配 myhuaweicloud.com 域名时） |
| `tos` | `https://tos-{region}.volces.com` | **强制 virtual-hosted style**（OpenDAL 默认 path style 会 403） |
| `s3` | 无（必须显式指定，或留空走 AWS 全局域名） | virtual（留空时） |

`minio` / `ceph-rgw` / `csp` 没有公有云域名模板，必须显式 `endpoint`；`addressing` 可在 `auto`（默认）/ `virtual` / `path` 三档之间切换，`virtual` 与「字面 IP endpoint」不兼容，会直接报 `InvalidArgument`。

**root 的语义**：`root` 同时作为 OpenDAL operator 的根目录与用户 key 的逻辑前缀。归一化规则为「去掉前导 `/` 与尾部 `/`，补一个尾部 `/`」——例如 `/tmp/data` → `tmp/data/`。用户 key 需包含此前缀，core 会自动剥离后传给后端。

完整字段参考：[`spec/config.schema.json`](spec/config.schema.json)、[`docs/configuration.md`](docs/configuration.md)。

## API 参考

### Store 接口（三语言语义对齐）

| 操作 | 说明 | 关键选项 |
| --- | --- | --- |
| `Put(key, body)` | 写入对象 | `content_type`、`metadata`、`if_not_exists`、`part_size`、`concurrency` |
| `Get(key)` | 返回可读流 | `offset`、`size`（范围读取） |
| `Stat(key)` | 查询元数据 | — |
| `List(prefix)` | 分页列出 | `recursive`、`page_size`、`token` |
| `Copy(src, dst)` | 服务端拷贝 | — |
| `Delete(key)` | 删除（幂等） | — |
| `PresignGet(key, ttl)` | 预签名下载 URL | — |
| `PresignPut(key, ttl)` | 预签名上传 URL | `content_type`、`metadata` |
| `Capabilities()` | 当前能力集 | — |
| `Close()` | 释放连接 | — |

### 辅助函数

三语言均提供 root 归一化与 key 校验：

| Go | Python | Node.js |
| --- | --- | --- |
| `storagekit.NormalizeRoot(root)` | `normalize_root(root)` | `normalizeRoot(root)` |

### 错误码

统一 11 种错误码，三语言一致：

| 错误码 | 含义 |
| --- | --- |
| `NotFound` | 对象不存在 |
| `AccessDenied` | 凭证或权限不足 |
| `AlreadyExists` | 对象已存在（配合 `if_not_exists`） |
| `PreconditionFailed` | 前置条件不满足 |
| `InvalidArgument` | 参数校验失败 |
| `Unsupported` | 后端不支持该操作 |
| `Throttled` | 服务端限流 |
| `Timeout` | 请求超时 |
| `Internal` | 服务端内部错误 |
| `Cancelled` | 请求被取消 |
| `Closed` | Store 已关闭 |

## 错误处理与重试

- **仅 `Throttled` / `Timeout` / `Internal`** 视为可重试错误
- **仅幂等操作**（`Get` / `Stat` / `List` / `Delete`）自动重试；`Put` / `Copy` 默认不重试
- 退避策略：指数退避 + full jitter，`max_attempts=3`（上限 5），`base_delay_ms=200`，`max_delay_ms=2000`
- 尊重服务端 `Retry-After` 响应头
- 错误摘要固定包含 `provider`、`op`、`code`，并自动剥离 query string 与 `Authorization` / `Signature` / token 字段

## 能力矩阵

运行时能力 = `声明能力（spec/capabilities.yaml）∩ 探测能力（OpenDAL 内核）`。

核心差异速览：

- `fs` / `memory` 不支持 `presign_get` / `presign_put`
- `memory` 不支持 `copy`
- `fs` / `memory` 的 `user_metadata=false`（无法稳定回读 `content_type`）
- `obs` 不支持 `write_if_not_exists`
- `csp` 声明能力为空集，任何数据面操作返回 `Unsupported`
- 控制面（`LifecycleAdmin` / `CORSAdmin`）仅保留接口，当前未实现

完整矩阵见 [`docs/capabilities.md`](docs/capabilities.md)。

## 测试

```bash
# 校验 spec 并重新生成能力矩阵文档
make spec-check

# 各语言单元 + 契约测试
make test-go
make test-python
make test-node

# 全量
make test

# 仅跑三语言契约套件
make conformance

# 本地 MinIO 集成测试（4 条 env=integration 用例）
make conformance-integration

# 运行三语言示例
make examples
```

三语言在 `fs` 后端上的契约测试结果一致（66 条）：

| 语言 | 通过 | 跳过 | 仅集成 | 失败 |
| --- | ---: | ---: | ---: | ---: |
| Go | 53 | 9 | 4 | 0 |
| Python | 53 | 9 | 4 | 0 |
| Node.js | 53 | 9 | 4 | 0 |

> 在 MinIO（S3 协议）上：66 total / 61 passed / 5 skipped（均为 admin 控制面）/ 0 failed。

### 集成测试环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SK_IT_ENDPOINT` | — | 设置后启用集成模式 |
| `SK_IT_PROVIDER` | `minio` | 后端类型 |
| `SK_IT_BUCKET` | `storage-kit-it` | 存储桶 |
| `SK_IT_ACCESS_KEY` | `minioadmin` | Access Key |
| `SK_IT_SECRET_KEY` | `minioadmin` | Secret Key |
| `SK_IT_REGION` | `us-east-1` | 区域 |

## 项目结构

```
storage-kit/
├── spec/                     单一事实源
│   ├── providers.yaml        provider 定义
│   ├── capabilities.yaml     声明能力矩阵
│   ├── config.schema.json    配置 JSON Schema
│   ├── errors.yaml           错误码定义
│   └── conformance/          66 条契约用例 YAML
├── scripts/
│   ├── check_spec.py         校验 spec 一致性
│   └── gen_conformance.py    生成契约用例
├── docs/
│   ├── architecture.md      架构说明
│   ├── configuration.md      配置参考
│   └── capabilities.md        能力矩阵（自动生成）
├── go/
│   ├── storagekit/           Go core
│   ├── adapter/opendal/      Go OpenDAL 驱动（独立 module）
│   └── conformance/          Go 契约测试 runner
├── python/src/storagekit/    Python core + OpenDAL 驱动
├── node/src/                 Node/TS core + OpenDAL 驱动
└── examples/                 三语言最小可运行示例
```

## 设计理念

1. **薄封装，不重复造轮子**：数据面交给 OpenDAL；控制面（生命周期、CORS）保留可选接口，不静默降级。
2. **单一事实源**：`spec/` 下的 YAML / JSON Schema 定义 provider、能力矩阵、错误码与契约用例，三语言实现均与 `spec/` 对齐。
3. **能力显式化**：不支持的操作返回 `Unsupported`，而不是伪装成功。
4. **安全默认**：默认 `disable_config_load=true`、`allow_ambient_credentials=false`；凭证与观测事件均脱敏。
5. **可观测但不泄密**：默认仅记录 key 的 SHA-256 摘要，观测事件不含 URL、Header 或签名。

更多架构细节见 [`docs/architecture.md`](docs/architecture.md)。
