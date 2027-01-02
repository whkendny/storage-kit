# storage-kit TODO

按优先级分类，后续逐步实现。

---

## P1 - 三语言一致性 Bug

### 1. Node.js / Python 缺失 TOS endpoint 模板 ✅ v0.2.0

已完成：Node.js [opendal.ts](../node/src/adapters/opendal.ts)、Python [opendal.py](../python/src/storagekit/adapters/opendal.py) 均补上 `tos` 的 `https://tos-{region}.volces.com` 模板分支；同时把 tos 从三语言的 ENDPOINT_REQUIRED 集合移除（Go config.go、Python config.py、Node config.ts），与 cos/obs/oss 一样允许只靠 region 自动拼接。配套单测覆盖缺省 endpoint、显式 endpoint、字面 IP 冲突三条路径。

### 2. Node.js / Python 的 `close()` 不真正释放 operator ✅ v0.2.0

已完成：核实 OpenDAL 三语言绑定的实际情况——
- **Go**：[backend.go:25](../go/adapter/opendal/backend.go#L25) 原本就有 `b.op.Close()`，正确释放 Rust operator；
- **Python** / **Node.js**：OpenDAL 绑定**未提供** operator.close()（Rust operator 由 GC 自动释放），无需也无法手动调用。已在三语言 close() 上加注释说明这一行为，避免后续误读。

### 3. Node.js `isLiteralIp` 误判 IPv6 ✅ v0.2.0

已完成：[opendal.ts:82](../node/src/adapters/opendal.ts#L82) 改用 `node:net.isIP()` 替代「正则 + `host.includes(":")`」，与 Go (net.ParseIP) / Python (ipaddress.ip_address) 行为对齐。新增单测覆盖 `example.com:8080` 带端口域名不再误判为 IP。

---

## P2 - 功能增强

### 4. Get 全量读入内存，大对象 OOM 风险

当前三语言的 `Get` 实现：

- Go [store.go:167-171](../go/storagekit/store.go#L167-L171)：依赖 OpenDAL 返回 `io.ReadCloser`，理论上是流式的，但需验证 adapter 是否真正流式
- Python [opendal.py:240](../python/src/storagekit/adapters/opendal.py#L240)：`io.BytesIO(self.op.read(key, **kw))` 全量读入
- Node.js [opendal.ts:196-197](../node/src/adapters/opendal.ts#L196-L197)：`const buf = await this.op.read(key, opts); return Readable.from([buf])` 全量读入

**修复**：Python 和 Node.js adapter 改用 OpenDAL 的 `reader` 流式 API（如 Python `op.open(key, "rb")`、Node `op.reader(key)`），返回真正的流式对象。

### 5. Put 全量聚合 body，大文件 OOM 风险

- Node.js [opendal.ts:139-144](../node/src/adapters/opendal.ts#L139-L144)：`toBuffer()` 将 Readable 全部聚合成 Buffer
- Python [opendal.py:188-193](../python/src/storagekit/adapters/opendal.py#L188-L193)：`_read_body()` 将 stream 全部读成 bytes

Go 的 `trackingReader` 已经是流式设计，但 Python / Node.js 的异步路径仍有全量聚合。

**修复**：Python 异步 Put 和 Node.js Put 改用 OpenDAL 的 `writer` 流式写入 API（分块 write），避免一次性聚合。

### 6. 缺少批量删除接口

三语言仅有单个 `Delete(key)`，没有 `Delete(keys []string)` 批量删除。S3 协议原生支持 DeleteObjects（一次最多 1000 个 key）。

**修复**：
- 在 `Store` 接口新增 `Delete(ctx, keys []string)` 或 `BatchDelete(ctx, keys []string)` 方法
- S3 类后端走原生批量 API；`fs` / `memory` 后端在 core 层循环调用单删
- 新增契约用例覆盖批量删除

### 7. 控制面接口（LifecycleAdmin / CORSAdmin）未实现

`api.go` 定义了 `LifecycleAdmin` 和 `CORSAdmin` 接口，但 OpenDAL adapter 三语言均未实现。

**修复**：
- 确认 OpenDAL 是否暴露 lifecycle / CORS 管理 API
- 如 OpenDAL 不支持，在 adapter 中直接调用各云厂商 SDK 或 REST API
- 至少先实现 S3 标准协议的生命周期规则管理

### 8. 缺少 bucket 管理接口

当前无法通过 storage-kit 创建/删除/列举 bucket，需手动在云控制台操作。

**修复**：新增 `BucketAdmin` 接口（`CreateBucket` / `DeleteBucket` / `ListBuckets` / `BucketExists`），S3 类后端通过 OpenDAL 或直接 REST 调用。

---

## P3 - 健壮性与可观测性

### 9. 缺少连通性健康检查接口

当前只能通过实际执行 `Stat` 或 `List` 来间接判断后端是否可用。

**修复**：新增 `HealthCheck(ctx) error` 方法，轻量探测后端连通性（如 S3 的 HeadBucket、fs 的 stat root 目录）。

### 10. 缺少 presignDelete 支持

预签名仅支持 GET / PUT，不支持 DELETE。某些场景（如临时授权客户端删除文件）需要预签名 DELETE URL。

**修复**：确认 OpenDAL 是否暴露 `presignDelete`，如不支持则在文档中明确标注为限制。

### 11. Python 流式 Put 异常路径未显式 abort

Python [opendal.py:224-227](../python/src/storagekit/adapters/opendal.py#L224-L227)：

```python
except Exception:
    del writer  # 仅丢弃引用，未显式 abort
    raise
```

**修复**：在异常路径显式调用 `writer.abort()`（如 OpenDAL Python 绑定支持），确保不产生半成品对象。

### 12. 错误码分类依赖消息字符串启发式

Go [errors.go:178-200](../go/storagekit/errors.go#L178-L200) 的 `ClassifyBackendError` 在无法获取 `BackendCode()` 时，退化为对错误消息做 `strings.Contains` 匹配。这种方式脆弱，消息措辞变化会导致分类错误。

**修复**：优先依赖 OpenDAL 的结构化错误码（`BackendCode()`），减少消息匹配的覆盖面。对无法结构化的错误，兜底为 `Internal` 而非猜测分类。

---

## P4 - 文档与工程化

### 13. 未验证 provider 需真实云端验证

`ceph-rgw`、`csp` 标记为 `unverified`，`tos` 虽已验证但需补充更完整的契约用例覆盖。

**修复**：
- 使用真实 Ceph RGW 部署跑全量 66 条契约用例
- 使用腾讯云 COS 私有化部署验证 `csp` provider
- 将验证结果更新到 `spec/providers.yaml` 的 `status` 字段

### 14. examples 中的 import 路径需更新为发布后包名

当前 [examples/go/main.go](../examples/go/main.go) 使用 `github.com/storage-kit/storage-kit/go/storagekit`，Python [basic.py](../examples/python/basic.py) 通过 `sys.path.insert` 引用本地源码，Node.js [basic.js](../examples/node/basic.js) 通过相对路径 `../../node/dist/src` 引用。

**修复**：发布到 npm / PyPI 后，更新 examples 为标准包名 import（如 `from storagekit import ...`、`require("storage-kit")`）。

### 15. CI/CD 流水线缺失

当前仅有 Makefile 本地测试，没有 GitHub Actions / Gitee Go 自动化流水线。

**修复**：
- 添加 `.github/workflows/test.yml`：三语言单元测试 + 契约测试 + spec 校验
- 添加 Release 自动打包（Go 交叉编译、Python wheel、Node npm 包）
- 双平台同步触发

### 16. OpenDAL 版本升级跟踪

当前固定使用 `opendal==0.48.0`（Python）和 `opendal@0.50.0`（Node），版本不一致。

**修复**：
- 统一三语言使用的 OpenDAL 版本
- 建立 OpenDAL 版本升级验证流程（升级后跑全量 66 条契约用例）
- 关注 Node.js `presignWrite` 是否在新版支持签名 content_type / metadata
