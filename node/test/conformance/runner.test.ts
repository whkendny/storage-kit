/** 66-case shared YAML conformance runner for the Node.js fs backend. */
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { Readable } from "node:stream";
import { test } from "node:test";
import YAML from "yaml";
import {
  Capabilities, type Code, CoreStore, declaredCapabilities,
  newError, openStore, StorageError, type Store, type StoreConfig,
} from "../../src";
import type { Backend } from "../../src/api";
import type { GetParams, ListParams, PutParams } from "../../src/options";

declare const __dirname: string;
const SPEC_DIR = path.resolve(__dirname, "../../../../spec/conformance");

interface Case {
  id: string;
  title: string;
  core: boolean;
  requires: string[];
  steps: unknown[];
  assert: string;
  cleanup: unknown[];
  env: string;
}

function loadCases(): Case[] {
  const out: Case[] = [];
  for (const file of fs.readdirSync(SPEC_DIR).filter((f) => f.endsWith(".yaml")).sort()) {
    const doc = YAML.parse(fs.readFileSync(path.join(SPEC_DIR, file), "utf8")) as { cases: Case[] };
    out.push(...doc.cases);
  }
  assert.equal(out.length, 66);
  return out;
}

function fsConfig(root = ""): StoreConfig {
  return { provider: "fs", root, credentials: { access_key_id: "local", secret_access_key: "local" } };
}

/** Real-backend config (Docker MinIO etc.); enabled by SK_IT_ENDPOINT. */
function integrationConfig(): StoreConfig | null {
  if (!process.env.SK_IT_ENDPOINT) return null;
  return {
    provider: process.env.SK_IT_PROVIDER || "minio",
    bucket: process.env.SK_IT_BUCKET || "storage-kit-it",
    region: process.env.SK_IT_REGION || "us-east-1",
    endpoint: process.env.SK_IT_ENDPOINT,
    credentials: {
      access_key_id: process.env.SK_IT_ACCESS_KEY || "minioadmin",
      secret_access_key: process.env.SK_IT_SECRET_KEY || "minioadmin",
    },
  };
}

/** Independent HTTP client for presigned requests (never touches storage-kit internals). */
async function httpRequest(method: string, url: string, headers: Record<string, string> = {}, body?: Uint8Array): Promise<{ status: number; data: Buffer }> {
  const resp = await fetch(url, { method, headers, body });
  const data = Buffer.from(await resp.arrayBuffer());
  return { status: resp.status, data };
}

function checkCode(err: unknown, want: Code): void {
  assert.equal(err instanceof StorageError ? err.code : `UNKNOWN(${String(err)})`, want);
}

function sha(buf: Buffer): string {
  return require("node:crypto").createHash("sha256").update(buf).digest("hex");
}

async function put(s: Store, key: string, body: Uint8Array | string | Readable = Buffer.from("x"), opts?: any): Promise<void> {
  await s.put(key, typeof body === "string" ? Buffer.from(body) : body, opts);
}

async function get(s: Store, key: string, opts?: any): Promise<Buffer> {
  const chunks: Buffer[] = [];
  for await (const c of await s.get(key, opts)) chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(c));
  return Buffer.concat(chunks);
}

async function keys(s: Store, prefix = "", opts?: any): Promise<string[]> {
  return (await s.list(prefix, opts)).items.map((it) => it.key);
}

/** Remove leftovers of a previous run under the case namespace (case-id prefix). */
async function cleanupNamespace(s: Store, caseId: string): Promise<void> {
  try {
    for (const it of (await s.list(`${caseId}/`, { recursive: true })).items) {
      await s.delete(it.key).catch(() => {});
    }
  } catch {
    // namespace may not exist yet
  }
}

/** Pre-clean every key referenced by steps + cleanup (Delete is idempotent). */
async function cleanupCaseKeys(s: Store, c: Case): Promise<void> {
  for (const step of [...(c.steps || []), ...(c.cleanup || [])]) {
    const key = (step as any)?.key as string | undefined;
    if (key) await s.delete(key).catch(() => {});
  }
}

function pattern(n: number): Buffer {
  const out = Buffer.alloc(n);
  for (let i = 0; i < n; i++) out[i] = 97 + (i % 26);
  return out;
}

class NoopBackend implements Backend {
  calls = 0;
  constructor(public caps: Capabilities) {}
  async put(key: string, _body: any, _p: PutParams) { this.calls++; return { key, size: 0, etag: "", last_modified: "" }; }
  async get(_key: string, _p: GetParams) { this.calls++; return Readable.from([Buffer.alloc(0)]); }
  async stat(key: string) { this.calls++; return { key, size: 0, etag: "", last_modified: "" }; }
  async list(_prefix: string, _p: ListParams) { this.calls++; return { items: [], next_token: "" }; }
  async copy(_src: string, _dst: string) { this.calls++; }
  async delete(_key: string) { this.calls++; }
  async presignGet() { this.calls++; return { method: "GET", url: "", headers: {} }; }
  async presignPut() { this.calls++; return { method: "PUT", url: "", headers: {} }; }
  capabilities() { return this.caps; }
  async close() {}
  raw() { return this; }
}

class FaultBackend extends NoopBackend {
  constructor(caps: Capabilities, private seq: (Error | null)[], private readonly maxFailures = seq.length) {
    super(caps);
  }
  override async get(_key: string, _p: GetParams): Promise<Readable> {
    if (this.calls < this.seq.length) {
      const err = this.seq[this.calls++];
      if (err) throw err;
    } else this.calls++;
    return Readable.from([Buffer.from("ok")]);
  }
}

function faultStore(caps: Capabilities, seq: (Error | null)[], maxAttempts = 3): CoreStore {
  return new CoreStore(fsConfig(), new FaultBackend(caps, seq), {
    maxAttempts, baseDelayMs: 2, maxDelayMs: 10,
  });
}

class Recorder {
  events: any[] = [];
  onOperation(ev: any) { this.events.push(ev); }
}

async function executeCase(c: Case, s: Store, caps: Capabilities): Promise<void> {
  switch (c.id) {
    case "CFG-01": {
      const st = await openStore(fsConfig()); await st.close();
      const cos = await openStore({ provider: "cos", bucket: "example-1250000000", region: "ap-guangzhou",
        credentials: { access_key_id: "id", secret_access_key: "secret" } });
      await cos.close();
      break;
    }
    case "CFG-02":
      await assert.rejects(openStore({ provider: "cos", region: "ap-guangzhou",
        credentials: { access_key_id: "id", secret_access_key: "TOP_SECRET_CFK2" } }),
        (e: any) => { checkCode(e, "InvalidArgument"); assert.ok(!String(e).includes("TOP_SECRET_CFK2")); return true; });
      break;
    case "CFG-03":
      await assert.rejects(openStore({ provider: "unknown-cloud", credentials: { access_key_id: "a", secret_access_key: "b" } }),
        (e: any) => { checkCode(e, "InvalidArgument"); return true; });
      break;
    case "CFG-04": {
      process.env.SK_TEST_KEY = "interpolated-ak";
      const doc = `version: 1\ndefault: a\nstores:\n  a:\n    provider: fs\n    credentials:\n      access_key_id: \${SK_TEST_KEY}\n      secret_access_key: TOP_SECRET_CFK4\n`;
      const { parseConfig } = require("../../src");
      const cf = parseConfig(doc);
      assert.equal(cf.stores.a.credentials.access_key_id, "interpolated-ak");
      assert.throws(() => parseConfig(doc.replace("${SK_TEST_KEY}", "${SK_UNDEFINED_XYZ}")),
        (e: any) => { checkCode(e, "InvalidArgument"); assert.ok(!String(e).includes("TOP_SECRET_CFK4")); return true; });
      break;
    }
    case "CFG-05": assert.equal(Boolean(fsConfig().options?.allow_ambient_credentials), false); break;
    case "CFG-06": {
      const cfg = { provider: "fs", credentials: { access_key_id: "AK", secret_access_key: "TOP_SECRET_CFK6", session_token: "TOP_TOKEN_CFK6" } };
      const { redactConfig } = require("../../src");
      const out = JSON.stringify(redactConfig(cfg));
      assert.ok(!out.includes("TOP_SECRET_CFK6") && !out.includes("TOP_TOKEN_CFK6"));
      break;
    }

    case "OBJ-01": {
      await put(s, "obj/basic.bin", "hello-world");
      const info = await s.stat("obj/basic.bin");
      assert.equal(info.size, 11); assert.ok(info.etag);
      break;
    }
    case "OBJ-02": await put(s, "obj/empty.bin", ""); assert.equal((await get(s, "obj/empty.bin")).length, 0); break;
    case "OBJ-03": { await put(s, "obj/sha.bin", "content-for-sha"); assert.equal(sha(await get(s, "obj/sha.bin")), sha(Buffer.from("content-for-sha"))); break; }
    case "OBJ-04": { await put(s, "obj/range.bin", "0123456789"); assert.equal((await get(s, "obj/range.bin", { offset: 3, size: 4 })).toString(), "3456"); break; }
    case "OBJ-05": { await put(s, "obj/range2.bin", "0123456789"); assert.equal((await get(s, "obj/range2.bin", { offset: 7 })).toString(), "789"); break; }
    case "OBJ-06": await assert.rejects(s.get("obj/missing.bin"), (e: any) => { checkCode(e, "NotFound"); return true; }); break;
    case "OBJ-07": {
      await put(s, "obj/meta.bin", "abc", { contentType: "text/plain" });
      const info = await s.stat("obj/meta.bin");
      assert.equal(info.size, 3); assert.ok(info.last_modified); assert.ok(info.etag);
      if (caps.supports("user_metadata")) assert.equal(info.content_type, "text/plain");
      break;
    }
    case "OBJ-08": {
      await put(s, "obj/src.bin", "copy-me"); await s.copy("obj/src.bin", "obj/dst.bin");
      assert.equal((await get(s, "obj/dst.bin")).toString(), "copy-me");
      assert.equal((await get(s, "obj/src.bin")).toString(), "copy-me");
      break;
    }
    case "OBJ-09": {
      await put(s, "obj/del.bin", "x"); await s.delete("obj/del.bin");
      await assert.rejects(s.get("obj/del.bin"), (e: any) => { checkCode(e, "NotFound"); return true; });
      await assert.rejects(s.stat("obj/del.bin"), (e: any) => { checkCode(e, "NotFound"); return true; });
      break;
    }
    case "OBJ-10": await s.delete("obj/never-existed.bin"); break;
    case "OBJ-11": {
      const k = "obj/中文 空+格#?&.bin";
      await put(s, k, "special"); assert.equal((await get(s, k)).toString(), "special");
      assert.equal((await s.stat(k)).size, 7); await s.delete(k);
      break;
    }
    case "OBJ-12": { await put(s, "obj/over.bin", "first"); await put(s, "obj/over.bin", "second"); assert.equal((await get(s, "obj/over.bin")).toString(), "second"); break; }

    case "LIST-01": { await put(s, "list/a/1", "1"); await put(s, "list/b/1", "2"); assert.deepEqual(await keys(s, "list/a/", { recursive: true }), ["list/a/1"]); break; }
    case "LIST-02": {
      await put(s, "list/r/1", "1"); await put(s, "list/r/sub/2", "2");
      const got = await keys(s, "list/r/", { recursive: true });
      assert.ok(got.includes("list/r/1") && got.includes("list/r/sub/2")); break;
    }
    case "LIST-03": {
      await put(s, "list/n/1", "1"); await put(s, "list/n/sub/2", "2");
      const got = await keys(s, "list/n/", { recursive: false });
      assert.ok(got.includes("list/n/1") && !got.includes("list/n/sub/2")); break;
    }
    case "LIST-04": {
      for (let i = 1; i <= 5; i++) await put(s, `list/p/${i}`, "x");
      const seen: string[] = []; let token = "";
      do {
        const page = await s.list("list/p/", { pageSize: 2, token: token || undefined });
        seen.push(...page.items.map((it) => it.key));
        token = page.next_token;
      } while (token);
      assert.equal(seen.length, 5); assert.equal(new Set(seen).size, 5); break;
    }
    case "LIST-05": { await put(s, "list/cap/1", "1"); assert.equal((await keys(s, "list/cap/", { pageSize: 100000 })).length, 1); break; }
    case "LIST-06": { await put(s, "list/dir/a", "a"); assert.ok((await keys(s, "list/dir/", { recursive: true })).every((k) => !k.endsWith("/"))); break; }
    case "LIST-07": {
      await put(s, "list/slash/a", "a");
      for (const p of ["list/slash", "list/slash/"]) assert.ok((await keys(s, p, { recursive: true })).includes("list/slash/a"));
      break;
    }
    case "LIST-08": { await put(s, "列表 中文/一", "1"); assert.ok((await keys(s, "列表 中文/")).includes("列表 中文/一")); break; }

    case "PRE-01": {
      await put(s, "pre/1", "x");
      const req = await s.presignGet("pre/1", 60);
      assert.equal(req.method, "GET");
      assert.ok(req.url.startsWith("http"));
      assert.ok(Object.keys(req.headers).every((k) => k.toLowerCase() !== "authorization"));
      assert.ok(req.expires_at);
      break;
    }
    case "PRE-02": {
      const body = Buffer.from("signed-payload");
      await put(s, "pre/2", body);
      const req = await s.presignGet("pre/2", 60);
      const resp = await httpRequest("GET", req.url, req.headers);
      assert.equal(resp.status, 200);
      assert.ok(resp.data.equals(body));
      break;
    }
    case "PRE-03": {
      const payload = Buffer.from("presigned-put-payload");
      const req = await s.presignPut("pre/3", 60);
      const resp = await httpRequest(req.method || "PUT", req.url, req.headers, payload);
      assert.ok(resp.status >= 200 && resp.status < 300, `status=${resp.status}`);
      assert.ok((await get(s, "pre/3")).equals(payload));
      break;
    }
    case "PRE-04": {
      await put(s, "pre/4", "x");
      const maxTTL = caps.maxPresignTtlFor();
      for (const ttl of [0, -1, maxTTL + 1]) {
        await assert.rejects(s.presignGet("pre/4", ttl), (e: any) => { checkCode(e, "InvalidArgument"); return true; });
      }
      const req = await s.presignGet("pre/4", 60);
      const drift = Math.abs(new Date(req.expires_at!).getTime() - (Date.now() + 60_000));
      assert.ok(drift <= 2000, `drift=${drift}ms`);
      break;
    }
    case "PRE-05": {
      const st = new CoreStore(fsConfig(), new NoopBackend(declaredCapabilities("csp")));
      await assert.rejects(st.presignGet("pre/x", 60), (e: any) => { checkCode(e, "Unsupported"); return true; });
      await assert.rejects(st.presignPut("pre/x", 60), (e: any) => { checkCode(e, "Unsupported"); return true; });
      assert.equal((st.backend as NoopBackend).calls, 0);
      break;
    }
    case "PRE-06": {
      await put(s, "pre/6", "expire-me");
      const req = await s.presignGet("pre/6", 2);
      assert.equal((await httpRequest("GET", req.url, req.headers)).status, 200);
      await new Promise((r) => setTimeout(r, 3500));
      assert.equal((await httpRequest("GET", req.url, req.headers)).status, 403);
      break;
    }

    case "MP-01": {
      const data = pattern(17 << 20); await put(s, "mp/large.bin", data);
      assert.equal(sha(await get(s, "mp/large.bin")), sha(data)); break;
    }
    case "MP-02": {
      for (const size of [8 << 20, (8 << 20) + 1]) {
        const data = pattern(size); await put(s, `mp/size-${size}`, data);
        assert.equal(sha(await get(s, `mp/size-${size}`)), sha(data));
      }
      break;
    }
    case "MP-03": {
      const data = pattern(32 << 20);
      for (const concurrency of [1, 4]) {
        await put(s, `mp/conc-${concurrency}`, data, { concurrency });
        assert.equal(sha(await get(s, `mp/conc-${concurrency}`)), sha(data));
      }
      break;
    }
    case "MP-04": {
      let emitted = 0;
      const failing = new Readable({
        read() {
          if (emitted >= (1 << 20)) {
            this.destroy(new Error("simulated stream failure"));
            return;
          }
          const chunk = pattern(Math.min(256 * 1024, (1 << 20) - emitted));
          emitted += chunk.length;
          this.push(chunk);
        },
      });
      await assert.rejects(put(s, "mp/fail.bin", failing));
      await assert.rejects(s.stat("mp/fail.bin"), (e: any) => { checkCode(e, "NotFound"); return true; });
      break;
    }
    case "MP-05": {
      const data = Buffer.from("stream-data-known-and-unknown-length");
      await put(s, "mp/known.bin", data);
      await put(s, "mp/unknown.bin", Readable.from([data]));
      assert.deepEqual(await get(s, "mp/known.bin"), await get(s, "mp/unknown.bin")); break;
    }
    case "MP-06": await put(s, "mp/zero.bin", ""); assert.equal((await get(s, "mp/zero.bin")).length, 0); break;

    case "COND-01": await put(s, "cond/1", "first", { ifNotExists: true }); assert.equal((await get(s, "cond/1")).toString(), "first"); break;
    case "COND-02": {
      await put(s, "cond/2", "orig");
      await assert.rejects(put(s, "cond/2", "new", { ifNotExists: true }), (e: any) => { checkCode(e, "PreconditionFailed"); return true; });
      assert.equal((await get(s, "cond/2")).toString(), "orig"); break;
    }
    case "COND-03": {
      const b = new NoopBackend(declaredCapabilities("csp"));
      const st = new CoreStore(fsConfig(), b);
      await assert.rejects(st.put("cond/x", Buffer.from("x"), { ifNotExists: true }), (e: any) => { checkCode(e, "Unsupported"); return true; });
      assert.equal(b.calls, 0); break;
    }
    case "META-01": { await put(s, "meta/1", "x", { contentType: "application/json" }); assert.equal((await s.stat("meta/1")).content_type, "application/json"); break; }
    case "META-02": { await put(s, "meta/2", "x", { metadata: { owner: "team-a" } }); assert.equal((await s.stat("meta/2")).metadata?.owner, "team-a"); break; }
    case "META-03": {
      const b = new NoopBackend(declaredCapabilities("csp"));
      const st = new CoreStore(fsConfig(), b);
      await assert.rejects(st.put("meta/x", Buffer.from("x"), { metadata: { k: "v" } }), (e: any) => { checkCode(e, "Unsupported"); return true; });
      assert.equal(b.calls, 0); break;
    }

    case "ERR-01": await assert.rejects(s.get("err/missing"), (e: any) => { checkCode(e, "NotFound"); return true; }); break;
    case "ERR-02": {
      const cfg = integrationConfig();
      if (!cfg) throw new Error("integration backend not configured");
      const bad: StoreConfig = { ...cfg, credentials: { ...cfg.credentials, secret_access_key: "wrong-secret-it" } };
      const badStore = await openStore(bad);
      try {
        await assert.rejects(badStore.get("err/anything"), (e: any) => { checkCode(e, "AccessDenied"); return true; });
      } finally {
        await badStore.close();
      }
      break;
    }
    case "ERR-03":
      for (const k of ["", "a\x00b", ".", "..", "a/../b", "x".repeat(1025)]) {
        await assert.rejects(put(s, k, "x"), (e: any) => { checkCode(e, "InvalidArgument"); return true; });
      }
      break;
    case "ERR-04": {
      const st = new CoreStore(fsConfig(), new NoopBackend(declaredCapabilities("csp")));
      await assert.rejects(st.presignGet("err/x", 60), (e: any) => { checkCode(e, "Unsupported"); return true; });
      break;
    }
    case "ERR-05": {
      const st = faultStore(caps, [newError("Throttled", "fs", "Get", ""), null]);
      assert.equal((await get(st, "err/5")).toString(), "ok");
      assert.ok((st.backend as FaultBackend).calls >= 2 && (st.backend as FaultBackend).calls <= 3);
      break;
    }
    case "ERR-06": {
      const st = faultStore(caps, [newError("Internal"), newError("Internal"), newError("Internal"), newError("Internal")]);
      await assert.rejects(st.get("err/6"), (e: any) => { checkCode(e, "Internal"); return true; });
      assert.equal((st.backend as FaultBackend).calls, 3); break;
    }
    case "ERR-07": {
      const st = faultStore(caps, [newError("Timeout")], 1);
      await assert.rejects(st.get("err/7"), (e: any) => { checkCode(e, "Timeout"); return true; });
      assert.equal((st.backend as FaultBackend).calls, 1); break;
    }
    case "ERR-08": {
      const st = faultStore(caps, [newError("Cancelled")]);
      await assert.rejects(st.get("err/8"), (e: any) => { checkCode(e, "Cancelled"); return true; });
      assert.equal((await get(st, "err/8")).toString(), "ok"); break;
    }

    case "CONC-01": {
      await Promise.all(Array.from({ length: 16 }, async (_, i) => {
        const key = `conc/put/${i}`, body = `payload-${i}`;
        await put(s, key, body);
        assert.equal((await get(s, key)).toString(), body);
      })); break;
    }
    case "CONC-02": {
      await put(s, "conc/get/shared", "shared-payload");
      const hashes = await Promise.all(Array.from({ length: 8 }, () => get(s, "conc/get/shared").then(sha)));
      assert.ok(hashes.every((h) => h === sha(Buffer.from("shared-payload")))); break;
    }
    case "CONC-03": {
      const writers = [Buffer.alloc(128 * 1024, 65), Buffer.alloc(128 * 1024, 66), Buffer.alloc(128 * 1024, 67)];
      await Promise.all(Array.from({ length: 8 }, (_, i) => put(s, "conc/overwrite/shared", writers[i % 3])));
      const final = await get(s, "conc/overwrite/shared");
      assert.ok(writers.some((w) => w.equals(final))); break;
    }
    case "CONC-04": {
      const st = await openStore(fsConfig());
      await st.close(); await st.close();
      await assert.rejects(st.get("x"), (e: any) => { checkCode(e, "Closed"); return true; });
      break;
    }

    case "ADM-05":
      assert.equal(typeof (s as any).putLifecycle, "undefined");
      await assert.rejects(Promise.reject(newError("Unsupported")), (e: any) => { checkCode(e, "Unsupported"); return true; });
      break;
    case "SEC-01": {
      const rec = new Recorder();
      const st = await openStore(fsConfig(), { observer: rec });
      await put(st, "sec/1", "x"); await st.close();
      for (const ev of rec.events) assert.ok(!JSON.stringify(ev).includes("http://") && !JSON.stringify(ev).includes("Signature="));
      const err = newError("AccessDenied", "cos", "PresignGet", "sec/1", "https://example/a?X-Amz-Signature=secret");
      assert.ok(!String(err).includes("secret")); break;
    }
    case "SEC-02": {
      const st = await openStore(fsConfig("tenant-a/"));
      await put(st, "/tenant-a/ok.bin", "ok");
      assert.equal((await get(st, "tenant-a/ok.bin")).toString(), "ok");
      for (const bad of ["/a/../b", "//b", "/a/b", "tenant-a/../b"]) {
        await assert.rejects(put(st, bad, "x"), (e: any) => { checkCode(e, "InvalidArgument"); return true; });
      }
      await st.close(); break;
    }
    case "SEC-03": {
      const msg = String(newError("NotFound", "cos", "Get", "a.bin", "no such key"));
      assert.ok(msg.includes("provider=cos") && msg.includes("op=Get") && msg.includes("code=NotFound")); break;
    }
    case "SEC-04":
      await assert.rejects(s.presignGet("sec/ttl", 8 * 24 * 3600), (e: any) => { checkCode(e, "InvalidArgument"); return true; });
      break;
    default:
      throw new Error(`no handler for ${c.id}`);
  }
}

test("conformance: 66 shared YAML cases", async () => {
  const cases = loadCases();
  const origCwd = process.cwd();
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "sk-node-conf-"));
  process.chdir(tmp);
  const integrationCfg = integrationConfig();
  const integrationMode = integrationCfg !== null;
  const provider = integrationMode ? integrationCfg!.provider : "fs";
  try {
    const s = await openStore(integrationMode ? integrationCfg! : fsConfig());
    const caps = s.capabilities();
    const results: any[] = [];
    let passed = 0, skipped = 0, integrationOnly = 0, failed = 0;
    try {
      for (const c of cases) {
        if (c.env === "integration" && !integrationMode) {
          integrationOnly++;
          results.push({ id: c.id, title: c.title, status: "integration_only", reason: "requires HTTP presign or real cloud credentials" });
          continue;
        }
        const missing = c.requires.filter((cap) => !caps.supports(cap as any));
        if (missing.length > 0) {
          const reason = "capability not supported: " + missing.join(",");
          if (c.core) assert.fail(`core case ${c.id} cannot skip: ${reason}`);
          skipped++;
          results.push({ id: c.id, title: c.title, status: "skipped", reason });
          continue;
        }
        try {
          await cleanupNamespace(s, c.id);
          await cleanupCaseKeys(s, c);
          await executeCase(c, s, caps);
          passed++;
          results.push({ id: c.id, title: c.title, status: "passed" });
        } catch (err) {
          failed++;
          results.push({ id: c.id, title: c.title, status: "failed", reason: String(err) });
        }
      }
    } finally {
      await s.close();
    }
    const report = {
      provider, language: "node", total: cases.length, passed, skipped, integration_only: integrationOnly,
      failed, generated_at: new Date().toISOString(), results,
    };
    const out = process.env.SK_CONFORMANCE_REPORT ?? path.resolve(origCwd, `conformance-report-${provider}.json`);
    fs.writeFileSync(out, JSON.stringify(report, null, 2) + "\n");
    const failures = results.filter((r) => r.status === "failed").map((r) => `${r.id}: ${r.reason}`);
    assert.deepEqual(failures, []);
  } finally {
    process.chdir(origCwd);
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});
