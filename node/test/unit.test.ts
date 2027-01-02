/** Unit tests for config, keys, errors, retry, observer and spec sync. */
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";
import { Readable } from "node:stream";
import { test } from "node:test";
import YAML from "yaml";
import {
  ALL_CAPABILITIES, CoreStore, declaredCapabilities, newError, parseConfig,
  redactConfig, redactedCredentials, StorageError, validateKey, normalizeRoot, userKey,
} from "../src";
import { buildOperatorOptions } from "../src/adapters/opendal";
import { classifyBackendError, BackendCodeError } from "../src/errors";
import type { Backend } from "../src/api";

declare const __dirname: string;
const SPEC = path.resolve(__dirname, "../../../spec");

test("spec consistency", () => {
  const caps = YAML.parse(fs.readFileSync(path.join(SPEC, "capabilities.yaml"), "utf8"));
  assert.deepEqual(caps.capabilities, ALL_CAPABILITIES);
  for (const [provider, prof] of Object.entries(caps.profiles as Record<string, Record<string, boolean>>)) {
    const declared = declaredCapabilities(provider);
    for (const cap of ALL_CAPABILITIES) assert.equal(declared.supports(cap), Boolean(prof[cap]), `${provider}.${cap}`);
  }
  const errs = YAML.parse(fs.readFileSync(path.join(SPEC, "errors.yaml"), "utf8"));
  for (const [code, def] of Object.entries(errs.codes as Record<string, { retryable: boolean }>)) {
    const e = newError(code as any);
    assert.equal(e.temporary, def.retryable);
  }
  let count = 0;
  for (const f of fs.readdirSync(path.join(SPEC, "conformance")).filter((x) => x.endsWith(".yaml"))) {
    count += (YAML.parse(fs.readFileSync(path.join(SPEC, "conformance", f), "utf8")) as { cases: unknown[] }).cases.length;
  }
  assert.equal(count, 66);
});

test("config interpolation and redaction", () => {
  process.env.SK_UNIT_KEY = "interpolated";
  const doc = `version: 1\ndefault: a\nstores:\n  a:\n    provider: cos\n    bucket: example-1250000000\n    region: ap-guangzhou\n    credentials:\n      access_key_id: \${SK_UNIT_KEY}\n      secret_access_key: TOP_SECRET_UNIT\n`;
  const cf = parseConfig(doc);
  assert.equal(cf.stores.a.credentials.access_key_id, "interpolated");
  const out = JSON.stringify(redactConfig(cf.stores.a));
  assert.ok(!out.includes("TOP_SECRET_UNIT"));
  assert.equal(redactedCredentials(cf.stores.a.credentials).secret_access_key, "***");
  assert.throws(() => parseConfig(doc.replace("${SK_UNIT_KEY}", "${SK_UNDEFINED_UNIT}")),
    (e: any) => { assert.equal(e.code, "InvalidArgument"); assert.ok(!String(e).includes("TOP_SECRET_UNIT")); return true; });
  assert.throws(() => parseConfig(doc.replace("version: 1", "version: 2")));
});

test("key validation and root confinement", () => {
  assert.equal(validateKey("/tenant-a/a.txt", "/tenant-a/"), "a.txt");
  assert.equal(userKey("a.txt", "/tenant-a/"), "tenant-a/a.txt");
  assert.equal(normalizeRoot("/"), "");
  for (const bad of ["", "a\x00b", ".", "..", "a/../b", "//b", "/a/b", "x".repeat(1025)]) {
    assert.throws(() => validateKey(bad, "/tenant-a/"), (e: any) => e.code === "InvalidArgument");
  }
});

test("error classification and redaction", () => {
  assert.equal(classifyBackendError(new BackendCodeError("ConditionNotMatch")), "PreconditionFailed");
  assert.equal(classifyBackendError(new BackendCodeError("RateLimited")), "Throttled");
  const err = newError("AccessDenied", "cos", "Get", "a.bin", "https://cos.example/a?X-Amz-Signature=abcdef Authorization=secret");
  assert.ok(!String(err).includes("abcdef") && !String(err).includes("Authorization=secret"));
  assert.ok(String(err).includes("provider=cos op=Get code=AccessDenied"));
});

test("provider option mapping", () => {
  const cfg = { provider: "cos", bucket: "example-1250000000", region: "ap-guangzhou",
    credentials: { access_key_id: "AK", secret_access_key: "SK", session_token: "TOK" } };
  const opts = buildOperatorOptions(cfg);
  assert.equal(opts.secret_id, "AK");
  assert.equal(opts.secret_key, "SK");
  assert.equal(opts.security_token, "TOK");
  assert.equal(opts.region, undefined);
  assert.equal(opts.endpoint, "https://cos.ap-guangzhou.myqcloud.com");
  assert.equal(opts.disable_config_load, "true");
  const oss = buildOperatorOptions({ provider: "oss", bucket: "b", region: "oss-cn-hangzhou",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } });
  assert.equal(oss.access_key_secret, "SK");
  assert.throws(() => buildOperatorOptions({ provider: "ceph-rgw", bucket: "b",
    endpoint: "http://10.0.0.1:7480", addressing: "virtual",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } }),
    (e: any) => e.code === "InvalidArgument");
  assert.deepEqual(declaredCapabilities("csp").list(), []);
});

test("tos endpoint template and virtual-hosted style", () => {
  const opts = buildOperatorOptions({ provider: "tos", bucket: "b", region: "cn-beijing",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } });
  assert.equal(opts.endpoint, "https://tos-cn-beijing.volces.com");
  assert.equal(opts.enable_virtual_host_style, "true");
  // 显式 endpoint 时 TOS 仍强制 virtual
  const custom = buildOperatorOptions({ provider: "tos", bucket: "b", region: "cn-beijing",
    endpoint: "https://custom-tos.example.com",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } });
  assert.equal(custom.enable_virtual_host_style, "true");
  // 字面 IP endpoint 与 virtual 冲突 → 报错（不能用 example.com:8080 这类带端口域名误触发）
  assert.throws(() => buildOperatorOptions({ provider: "tos", bucket: "b", region: "cn-beijing",
    endpoint: "http://10.0.0.5:8080",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } }),
    (e: any) => e.code === "InvalidArgument");
});

test("isLiteralIp via addressing behavior", () => {
  // 带端口的域名 example.com:8080 不应再被误判为 IP；
  // 走 s3+endpoint 路径，virtual=false，expect no throw.
  const opts = buildOperatorOptions({ provider: "s3", bucket: "b", region: "r",
    endpoint: "http://example.com:8080", addressing: "auto",
    credentials: { access_key_id: "AK", secret_access_key: "SK" } });
  assert.equal(opts.endpoint, "http://example.com:8080");
});

test("retry and observer", async () => {
  const events: any[] = [];
  let calls = 0;
  class B implements Backend {
    caps = declaredCapabilities("cos");
    async put() { return { key: "", size: 0, etag: "", last_modified: "" }; }
    async get() {
      calls++;
      if (calls === 1) throw newError("Throttled", "cos", "Get", "a.bin");
      return Readable.from([Buffer.from("ok")]);
    }
    async stat() { return { key: "", size: 0, etag: "", last_modified: "" }; }
    async list() { return { items: [], next_token: "" }; }
    async copy() {}
    async delete() {}
    async presignGet() { return { method: "GET", url: "", headers: {} }; }
    async presignPut() { return { method: "PUT", url: "", headers: {} }; }
    capabilities() { return this.caps; }
    async close() {}
    raw() { return this; }
  }
  const s = new CoreStore({ provider: "cos", bucket: "b", region: "r",
    credentials: { access_key_id: "ak", secret_access_key: "sk" } }, new B(),
    { observer: { onOperation: (ev) => events.push(ev) }, maxAttempts: 3, baseDelayMs: 2, maxDelayMs: 10 });
  const chunks: Buffer[] = [];
  for await (const c of await s.get("a.bin")) chunks.push(c as Buffer);
  assert.equal(Buffer.concat(chunks).toString(), "ok");
  assert.equal(calls, 2);
  assert.equal(events.length, 1);
  assert.equal(events[0].attempt, 2);
  assert.equal(events[0].code, "");
  assert.equal(events[0].key_hash.length, 16);
  await s.close();
  await s.close();
  await assert.rejects(s.get("a.bin"), (e: any) => e instanceof StorageError && e.code === "Closed");
});
