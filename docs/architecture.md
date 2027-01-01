# 架构说明

## 分层

```
应用层
  │  Store（Put/Get/Stat/List/Copy/Delete/PresignGet/PresignPut/Capabilities/Close）
  ▼
core（go/storagekit、python/src/storagekit、node/src）
  │  配置校验 · key/root 校验 · 能力门控 · 错误归一化 · 幂等重试 · 脱敏观测
  ▼
Backend 接口（驱动面原语）
  │
  ▼
OpenDAL adapter（go/adapter/opendal、python/.../adapters/opendal.py、node/src/adapters/opendal.ts）
  │
  ▼
Apache OpenDAL（cos / oss / obs / s3 / minio / ceph-rgw / fs / memory）
```

core 不依赖任何 native 库，可独立编译与测试；adapter 独立引入 OpenDAL 绑定，并通过 `RegisterDriver` / `register_driver` / `registerDriver` 注入。

Go 与 Python 要求显式导入 adapter 以注册 provider；Node 入口自动导入 adapter。

## 能力计算

1. `spec/capabilities.yaml` 给出每个 provider 的声明能力 profile（同时也是三语言 core 的镜像来源）。
2. adapter 打开 OpenDAL operator 后读取 `capability()`，映射为 18 个统一能力名。
3. 最终 `Capabilities = Declared ∩ Probed`，core 在每个操作前做门控，不支持即返回 `Unsupported`。

分片大小按 `spec/providers.yaml` 的 `min_part` / `max_part` 与运行时能力做 clamp；预签名 TTL 按 provider 上限校验。

## 调用链

以 `Put` 为例：

1. `checkOpen`：已关闭返回 `Closed`。
2. `validateKey(key, root)`：拒绝空 key、NUL、非法 UTF-8、超 1024 字节、`.` / `..`、root 逃逸；产出 backend-relative key。
3. 选项解析与能力门控（`if_not_exists`、`user_metadata`、`write_empty`）。
4. `doRetry`：仅对幂等操作、可重试错误码执行指数退避 + full jitter，尊重 `Retry-After`。
5. `backend.put`：OpenDAL 写入，错误经 `normalize` 映射为统一错误码并脱敏。
6. `observe`：发出一条 `OperationEvent`（`key_hash` 默认脱敏，含 `attempt` / `duration_seconds` / `code` / `request_id`）。

`Get` 返回流后由调用方消费；Go core 会跟踪已读字节数用于观测，Python / Node 在打开流后记录事件。

## 跨语言差异处理

| 差异 | 处理方式 |
| --- | --- |
| Go OpenDAL `fs` Reader 在首次 `Read` 才暴露 `NotFound` | Go adapter `Get` 先 `Stat` |
| OpenDAL `fs` 不回读 `content_type`、ETag 可能为空 | `fs`/`memory` `user_metadata=false`；ETag 为空时填充 `"opendal"` |
| OpenDAL `fs` 无稳定分页 | core 层本地排序分页，整数 offset token |
| Go `CodePermissioDenied` 拼写 / Python 异常类 / Node 消息前缀 | 各 adapter 单独映射到统一错误码 |
| Node `opendal@0.50.0` `presignWrite(path, expires)` 无 options | 若需签名 `content_type` 或 metadata 则显式返回 `Unsupported` |
| Python `AsyncOperator.list()` 返回 `AsyncLister` | 使用 `async for` 遍历 |
| Python 流式 `Put` 异常时 `close()` 会提交半成品对象 | 异常路径不调用 `close()`，丢弃 writer |

## 契约测试

`spec/conformance/*.yaml` 是三语言共享事实源，共 66 条用例（10 个分组）。runner 按 `env` 与 `requires` 门控：

- `env=integration` 的 4 条用例需要真实云端凭证，默认记为 `integration_only`。
- 能力门控未满足的用例记为 `skipped`（如 `fs` 上的 presign / user_metadata / admin）。
- 核心用例不允许跳过，失败即测试失败。

每个 runner 输出 `conformance-report-fs.json`，三语言报告结构一致。

## 集成模式

设置 `SK_IT_ENDPOINT`（如 `http://127.0.0.1:9000`）后，三语言 runner 改用真实 backend（`SK_IT_PROVIDER`，默认 `minio`），4 条 `env=integration` 用例从 `integration_only` 变为实际执行；报告文件名切换为 `conformance-report-<provider>.json`。`make conformance-integration` 通过 `docker-compose.integration.yml` 一键启动本地 MinIO 并运行三语言完整套件。

Runner 在每个用例开始前会预清理该用例 steps + cleanup 引用的全部 key（Delete 幂等），避免上一轮失败运行在持久化 backend 上留下脏数据。
