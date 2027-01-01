#!/usr/bin/env python3
"""Generate spec/conformance/*.yaml from the RFC-002 66-case catalog.

The generated YAML files are the runtime single source of truth consumed by the
Go / Python / Node conformance runners. This script only materializes edits to
the catalog in a deterministic, reviewable form.
"""
from __future__ import annotations

import json
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent / "spec" / "conformance"


def case(cid, title, requires=None, *, core=True, steps=None, assert_="", cleanup=None, env="local"):
    return {
        "id": cid,
        "title": title,
        "core": core,
        "requires": requires or [],
        "steps": steps or [],
        "assert": assert_,
        "cleanup": cleanup or [],
        "env": env,
    }


def w(key, body="hello", **opts):
    return {"op": "put", "key": key, "body": body, **opts}


def g(key, **opts):
    return {"op": "get", "key": key, **opts}


def d(key):
    return {"op": "delete", "key": key}


CATALOG = {
    "cfg": [
        case("CFG-01", "最小合法 COS 配置可构建 Store 并成功 Close",
             steps=[{"op": "open", "provider": "cos", "bucket": "example-1250000000", "region": "ap-guangzhou"}, {"op": "close"}],
             assert_="Open 返回非 nil Store，Close 返回 nil"),
        case("CFG-02", "缺少 bucket 返回 InvalidArgument 且不泄露其他凭证",
             steps=[{"op": "open", "provider": "cos", "omit_bucket": True, "secret_access_key": "TOP_SECRET_CFK2"}],
             assert_="code=InvalidArgument，错误串不含 TOP_SECRET_CFK2"),
        case("CFG-03", "未知 provider 返回 InvalidArgument",
             steps=[{"op": "open", "provider": "unknown-cloud"}],
             assert_="code=InvalidArgument"),
        case("CFG-04", "${VAR} 插值生效；未定义且无默认值直接报错且不泄露凭证",
             steps=[{"op": "open", "provider": "memory", "env": {"SK_TEST_KEY": "interpolated"}, "access_key_id": "${SK_TEST_KEY}", "secret_access_key": "TOP_SECRET_CFK4"},
                    {"op": "open", "provider": "memory", "access_key_id": "${SK_UNDEFINED_XYZ}", "secret_access_key": "TOP_SECRET_CFK4"}],
             assert_="首次 Open 成功且凭证来自环境变量；第二次 InvalidArgument，错误串不含 TOP_SECRET_CFK4"),
        case("CFG-05", "默认 disable_config_load=true，不读取环境凭证",
             steps=[{"op": "open", "provider": "memory", "ambient_env": {"AWS_ACCESS_KEY_ID": "AMBIENT_KEY", "AWS_SECRET_ACCESS_KEY": "AMBIENT_SECRET"}}],
             assert_="allow_ambient_credentials 默认 false，显式配置生效"),
        case("CFG-06", "配置对象、String/repr/toJSON 与错误串不含凭证明文",
             steps=[{"op": "open", "provider": "memory", "secret_access_key": "TOP_SECRET_CFK6", "session_token": "TOP_TOKEN_CFK6"}, {"op": "redact"}],
             assert_="序列化与错误串均只出现 ***"),
    ],
    "obj": [
        case("OBJ-01", "Put 小对象返回 ObjectInfo，size 一致且 etag 非空",
             requires=["write", "stat"], steps=[w("obj/basic.bin", "hello-world"), {"op": "stat", "key": "obj/basic.bin"}],
             assert_="size=11，etag非空", cleanup=[d("obj/basic.bin")]),
        case("OBJ-02", "Put 空对象成功；不支持时返回 Unsupported",
             requires=["write_empty"], steps=[w("obj/empty.bin", ""), g("obj/empty.bin")],
             assert_="size=0，读取为空", cleanup=[d("obj/empty.bin")]),
        case("OBJ-03", "Get 读取整对象，SHA-256 与写入一致",
             requires=["write", "read"], steps=[w("obj/sha.bin", "content-for-sha"), g("obj/sha.bin")],
             assert_="SHA-256 一致", cleanup=[d("obj/sha.bin")]),
        case("OBJ-04", "Get 指定 offset+size 返回切片一致",
             requires=["write", "read", "read_range"], steps=[w("obj/range.bin", "0123456789"), g("obj/range.bin", offset=3, size=4)],
             assert_="内容为 3456", cleanup=[d("obj/range.bin")]),
        case("OBJ-05", "Get 从 offset 读到对象末尾",
             requires=["write", "read", "read_range"], steps=[w("obj/range2.bin", "0123456789"), g("obj/range2.bin", offset=7)],
             assert_="内容为 789", cleanup=[d("obj/range2.bin")]),
        case("OBJ-06", "Get 不存在的 key 返回 NotFound",
             requires=["read"], steps=[g("obj/missing.bin")], assert_="code=NotFound"),
        case("OBJ-07", "Stat 返回 size/last_modified/content_type/etag",
             requires=["write", "stat"], steps=[w("obj/meta.bin", "abc", content_type="text/plain"), {"op": "stat", "key": "obj/meta.bin"}],
             assert_="size=3，last_modified 为 RFC3339，content_type 一致，etag 不透明", cleanup=[d("obj/meta.bin")]),
        case("OBJ-08", "Copy 同 Store 内复制，源对象仍存在",
             requires=["write", "read", "copy"], steps=[w("obj/src.bin", "copy-me"), {"op": "copy", "src_key": "obj/src.bin", "dst_key": "obj/dst.bin"}, g("obj/dst.bin"), g("obj/src.bin")],
             assert_="目标与源内容一致", cleanup=[d("obj/src.bin"), d("obj/dst.bin")]),
        case("OBJ-09", "Delete 后 Get 与 Stat 均返回 NotFound",
             requires=["write", "read", "stat", "delete"], steps=[w("obj/del.bin", "x"), d("obj/del.bin"), g("obj/del.bin"), {"op": "stat", "key": "obj/del.bin"}],
             assert_="Get/Stat 均为 NotFound"),
        case("OBJ-10", "Delete 不存在的 key 返回成功（幂等）",
             requires=["delete"], steps=[d("obj/never-existed.bin")], assert_="无错误"),
        case("OBJ-11", "含中文、空格、+、#、?、& 的 key 全链路",
             requires=["write", "read", "stat", "delete"], steps=[w("obj/中文 空+格#?&.bin", "special"), g("obj/中文 空+格#?&.bin"), {"op": "stat", "key": "obj/中文 空+格#?&.bin"}],
             assert_="内容一致", cleanup=[d("obj/中文 空+格#?&.bin")]),
        case("OBJ-12", "覆盖写同 key 后仅最后一次内容可见",
             requires=["write", "read"], steps=[w("obj/over.bin", "first"), w("obj/over.bin", "second"), g("obj/over.bin")],
             assert_="内容为 second", cleanup=[d("obj/over.bin")]),
    ],
    "list": [
        case("LIST-01", "指定 prefix 只返回该前缀下对象",
             requires=["write", "list"], core=True, steps=[w("list/a/1"), w("list/b/1"), {"op": "list", "prefix": "list/a/"}],
             assert_="仅包含 list/a/1", cleanup=[d("list/a/1"), d("list/b/1")]),
        case("LIST-02", "recursive=true 返回嵌套层级全部对象",
             requires=["write", "list", "list_recursive"], core=True, steps=[w("list/r/1"), w("list/r/sub/2"), {"op": "list", "prefix": "list/r/", "recursive": True}],
             assert_="包含两个对象", cleanup=[d("list/r/1"), d("list/r/sub/2")]),
        case("LIST-03", "recursive=false 只返回当前层级对象",
             requires=["write", "list", "list_recursive"], core=True, steps=[w("list/n/1"), w("list/n/sub/2"), {"op": "list", "prefix": "list/n/", "recursive": False}],
             assert_="只含 list/n/1", cleanup=[d("list/n/1"), d("list/n/sub/2")]),
        case("LIST-04", "page_size=2 多页遍历无重复无遗漏，最终 next_token 为空",
             requires=["write", "list"], core=True, steps=[w("list/p/1"), w("list/p/2"), w("list/p/3"), w("list/p/4"), w("list/p/5"), {"op": "list", "prefix": "list/p/", "page_size": 2, "all_pages": True}],
             assert_="5 个对象各出现一次，尾页 next_token 为空", cleanup=[d(f"list/p/{i}") for i in range(1, 6)]),
        case("LIST-05", "page_size 大于 provider 上限时被裁剪不报错",
             requires=["write", "list"], core=True, steps=[w("list/cap/1"), {"op": "list", "prefix": "list/cap/", "page_size": 100000}],
             assert_="成功返回 1 个对象", cleanup=[d("list/cap/1")]),
        case("LIST-06", "列举结果不包含目录占位项（/ 结尾）",
             requires=["write", "list", "list_recursive"], core=True, steps=[w("list/dir/a"), {"op": "list", "prefix": "list/dir/", "recursive": True}],
             assert_="不含以 / 结尾的 key", cleanup=[d("list/dir/a")]),
        case("LIST-07", "prefix 以 / 结尾与不以 / 结尾均能正确匹配",
             requires=["write", "list"], core=True, steps=[w("list/slash/a"), {"op": "list", "prefix": "list/slash", "recursive": True}, {"op": "list", "prefix": "list/slash/", "recursive": True}],
             assert_="两次均包含 list/slash/a", cleanup=[d("list/slash/a")]),
        case("LIST-08", "含中文/空格前缀的列举结果正确",
             requires=["write", "list"], core=True, steps=[w("列表 中文/一"), {"op": "list", "prefix": "列表 中文/"}],
             assert_="包含 列表 中文/一", cleanup=[d("列表 中文/一")]),
    ],
    "pre": [
        case("PRE-01", "PresignGet 返回 method=GET、url、expires_at，不含 Authorization",
             requires=["presign_get"], core=False, steps=[w("pre/1", "x"), {"op": "presign_get", "key": "pre/1", "ttl": 60}],
             assert_="method=GET，url非空，headers无Authorization", cleanup=[d("pre/1")]),
        case("PRE-02", "用独立 HTTP 客户端请求 PresignGet URL，200 且 SHA-256 一致",
             requires=["presign_get"], core=False, env="integration", steps=[w("pre/2", "signed"), {"op": "presign_get_http", "key": "pre/2", "ttl": 60}],
             assert_="HTTP 200 且内容一致", cleanup=[d("pre/2")]),
        case("PRE-03", "PresignPut 返回 method=PUT 和必需 headers，按 headers 上传成功",
             requires=["presign_put"], core=False, env="integration", steps=[{"op": "presign_put_http", "key": "pre/3", "ttl": 60}, g("pre/3")],
             assert_="上传成功且 Get 内容一致", cleanup=[d("pre/3")]),
        case("PRE-04", "ttl<=0 或 ttl>上限返回 InvalidArgument；合法 TTL 的 expires_at 误差 <=2s",
             requires=["presign_get"], core=False, steps=[w("pre/4", "x"), {"op": "presign_ttl", "key": "pre/4"}],
             assert_="越界 InvalidArgument，合法 expires_at 误差<=2s", cleanup=[d("pre/4")]),
        case("PRE-05", "能力为 false 的 provider 调用 presign 返回 Unsupported 且不发请求",
             core=False, steps=[{"op": "presign_unsupported"}], assert_="code=Unsupported"),
        case("PRE-06", "TTL=2s 的预签名 URL 在 3s 后被拒绝",
             requires=["presign_get"], core=False, env="integration", steps=[{"op": "presign_short_ttl"}],
             assert_="3s 后 HTTP 403"),
    ],
    "mp": [
        case("MP-01", "写入大于 16MiB 对象触发分片路径，SHA-256 一致",
             requires=["write_multipart"], core=False, steps=[w("mp/large.bin", "size:17MiB"), g("mp/large.bin")],
             assert_="SHA-256 一致", cleanup=[d("mp/large.bin")]),
        case("MP-02", "恰好等于 part_size 与 part_size+1 的对象均上传成功",
             requires=["write_multipart"], core=False, steps=[w("mp/exact.bin", "size:part_size"), w("mp/plus1.bin", "size:part_size+1")],
             assert_="内容一致", cleanup=[d("mp/exact.bin"), d("mp/plus1.bin")]),
        case("MP-03", "concurrency=1 与 concurrency=4 上传同一 32MiB 对象结果一致",
             requires=["write_multipart"], core=False, steps=[w("mp/c1.bin", "size:32MiB", concurrency=1), w("mp/c4.bin", "size:32MiB", concurrency=4)],
             assert_="两者 SHA-256 一致", cleanup=[d("mp/c1.bin"), d("mp/c4.bin")]),
        case("MP-04", "上传中模拟失败：对象不可见、无半成品残留、abort 被调用",
             requires=["write_multipart"], core=False, steps=[{"op": "mp_abort"}],
             assert_="abort_count>=1 且 Stat 返回 NotFound"),
        case("MP-05", "已知大小 Reader 与未知长度流式 Reader 上传同一内容结果一致",
             requires=["write_stream"], core=False, steps=[w("mp/known.bin", "stream-data"), {"op": "put_unknown_length", "key": "mp/unknown.bin", "body": "stream-data"}, g("mp/known.bin"), g("mp/unknown.bin")],
             assert_="两者内容一致", cleanup=[d("mp/known.bin"), d("mp/unknown.bin")]),
        case("MP-06", "0 字节对象不触发分片路径且上传成功",
             requires=["write_empty"], core=False, steps=[w("mp/zero.bin", ""), g("mp/zero.bin")],
             assert_="size=0", cleanup=[d("mp/zero.bin")]),
    ],
    "cond_meta": [
        case("COND-01", "if_not_exists=true 首次写入成功",
             requires=["write_if_not_exists"], core=False, steps=[w("cond/1", "first", if_not_exists=True), g("cond/1")],
             assert_="内容为 first", cleanup=[d("cond/1")]),
        case("COND-02", "if_not_exists=true 对已存在 key 返回 PreconditionFailed，原内容不变",
             requires=["write_if_not_exists"], core=False, steps=[w("cond/2", "orig"), w("cond/2", "new", if_not_exists=True), g("cond/2")],
             assert_="第二次 code=PreconditionFailed，内容仍为 orig", cleanup=[d("cond/2")]),
        case("COND-03", "write_if_not_exists=false 时传 if_not_exists=true 返回 Unsupported",
             core=False, steps=[{"op": "cond_unsupported"}], assert_="code=Unsupported，无网络请求"),
        case("META-01", "写入 content_type 后 Stat 读回一致",
             requires=["write", "stat", "user_metadata"], core=False, steps=[w("meta/1", "x", content_type="application/json"), {"op": "stat", "key": "meta/1"}],
             assert_="content_type=application/json", cleanup=[d("meta/1")]),
        case("META-02", "写入用户元数据后 Stat 读回一致",
             requires=["write", "stat", "user_metadata"], core=False, steps=[w("meta/2", "x", metadata={"owner": "team-a"}), {"op": "stat", "key": "meta/2"}],
             assert_="metadata.owner=team-a", cleanup=[d("meta/2")]),
        case("META-03", "user_metadata=false 时传 metadata 返回 Unsupported",
             core=False, steps=[{"op": "meta_unsupported"}], assert_="code=Unsupported，不静默丢弃"),
    ],
    "err": [
        case("ERR-01", "不存在的 key Get 返回 NotFound", requires=["read"], steps=[g("err/missing")], assert_="code=NotFound"),
        case("ERR-02", "错误凭证返回 AccessDenied", core=True, env="integration", steps=[{"op": "bad_credentials"}], assert_="code=AccessDenied"),
        case("ERR-03", "非法 key（空串/NUL/./../>1024字节）返回 InvalidArgument 且不发请求",
             core=True, steps=[{"op": "invalid_keys"}], assert_="全部 code=InvalidArgument"),
        case("ERR-04", "Capabilities 为 false 的操作返回 Unsupported",
             core=True, steps=[{"op": "unsupported_op"}], assert_="code=Unsupported"),
        case("ERR-05", "故障注入一次 429/503 后恢复：最终成功且尝试次数 >=2 <=max_attempts",
             core=True, steps=[{"op": "fault", "sequence": ["Throttled", "OK"], "max_attempts": 3}],
             assert_="最终成功，2<=attempts<=3"),
        case("ERR-06", "持续返回 500：达到 max_attempts 后返回 Internal，尝试次数恰好等于上限",
             core=True, steps=[{"op": "fault", "sequence": ["Internal", "Internal", "Internal", "Internal"], "max_attempts": 3}],
             assert_="code=Internal，attempts=3"),
        case("ERR-07", "极短 deadline 触发超时：返回 Timeout，不继续重试",
             core=True, steps=[{"op": "fault", "sequence": ["Timeout", "OK"], "max_attempts": 3, "deadline_ms": 1}],
             assert_="code=Timeout，attempts=1"),
        case("ERR-08", "取消 context：返回 Cancelled，随后新建正常请求成功",
             core=True, steps=[{"op": "fault", "sequence": ["Cancelled", "OK"], "max_attempts": 3}],
             assert_="首次 code=Cancelled，随后请求成功"),
    ],
    "conc": [
        case("CONC-01", "16 个并发 Put 不同 key 全部成功，逐一 Get 内容正确",
             requires=["write", "read"], steps=[{"op": "concurrent_put", "count": 16}],
             assert_="全部成功且内容一致", cleanup=[{"op": "delete_prefix", "prefix": "conc/put/"}]),
        case("CONC-02", "8 个并发 Get 同一 key，SHA-256 全部一致",
             requires=["write", "read"], steps=[w("conc/get/shared", "shared-payload"), {"op": "concurrent_get", "key": "conc/get/shared", "count": 8}],
             assert_="8 次 SHA-256 一致", cleanup=[d("conc/get/shared")]),
        case("CONC-03", "并发覆盖写同一 key，最终内容为某一次完整写入",
             requires=["write", "read"], steps=[{"op": "concurrent_overwrite", "count": 8}],
             assert_="最终内容属于写入集合且无撕裂", cleanup=[d("conc/overwrite/shared")]),
        case("CONC-04", "Close 后调用任意操作返回 Closed；重复 Close 安全",
             steps=[{"op": "close_twice"}], assert_="所有操作 code=Closed，重复 Close 无异常"),
    ],
    "adm": [
        case("ADM-01", "AdminCapabilities 声明与实际可执行操作一致",
             requires=["admin_lifecycle", "admin_cors"], core=False, steps=[{"op": "adm_caps"}], assert_="声明与实现一致"),
        case("ADM-02", "PutLifecycle/GetLifecycle 前缀+过期天数往返一致",
             requires=["admin_lifecycle"], core=False, steps=[{"op": "adm_lifecycle_roundtrip"}], assert_="往返一致"),
        case("ADM-03", "PutCORS/GetCORS 允许源、方法、头、MaxAge 往返一致",
             requires=["admin_cors"], core=False, steps=[{"op": "adm_cors_roundtrip"}], assert_="往返一致"),
        case("ADM-04", "DeleteLifecycle/DeleteCORS 后查询为空",
             requires=["admin_lifecycle", "admin_cors"], core=False, steps=[{"op": "adm_delete"}], assert_="查询为空/NotFound"),
        case("ADM-05", "对不支持的管理能力返回 Unsupported，不静默成功",
             core=False, steps=[{"op": "adm_unsupported"}], assert_="code=Unsupported"),
        case("ADM-06", "管理面操作不改变已有数据对象",
             requires=["admin_lifecycle", "admin_cors"], core=False, steps=[{"op": "adm_isolation"}], assert_="数据对象未变化"),
    ],
    "sec": [
        case("SEC-01", "预签名 URL、签名串不出现在日志与错误字符串中",
             steps=[{"op": "sec_no_url_leak"}], assert_="日志/错误串不含 URL 与签名"),
        case("SEC-02", "尝试 /a/../b、//b、绝对路径逃逸 root 均被拒绝或归一化在 root 内",
             steps=[{"op": "sec_root_escape"}], assert_="code=InvalidArgument 或归一化后仍位于 root"),
        case("SEC-03", "错误摘要包含 provider、op、request_id（若有），不含凭证",
             steps=[{"op": "sec_error_summary"}], assert_="格式匹配且不含凭证"),
        case("SEC-04", "TTL 超过 7 天上限返回 InvalidArgument，不发请求",
             steps=[{"op": "sec_ttl_upper"}], assert_="code=InvalidArgument"),
    ],
}


def main():
    ROOT.mkdir(parents=True, exist_ok=True)
    total = 0
    for name, cases in CATALOG.items():
        payload = {"version": 1, "group": name.upper(), "cases": cases}
        text = json.dumps(payload, ensure_ascii=False, indent=2) + "\n"
        # Emit YAML using PyYAML if available, otherwise JSON-compatible YAML
        # (JSON is valid YAML 1.2, but we prefer readable block YAML).
        try:
            import yaml
            text = yaml.safe_dump(payload, allow_unicode=True, sort_keys=False, default_flow_style=False)
        except ImportError:
            pass
        (ROOT / f"{name}.yaml").write_text(text, encoding="utf-8")
        total += len(cases)
    assert total == 66, f"expected 66 cases, got {total}"
    print(f"generated {total} conformance cases in {ROOT}")


if __name__ == "__main__":
    main()
