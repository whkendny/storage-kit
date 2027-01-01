/** Key validation and root confinement (RFC §13.2). */
import * as path from "node:path";
import { newError } from "./errors";

export function normalizeRoot(root?: string): string {
  const r = (root ?? "").trim();
  if (!r || r === "/") return "";
  const cleaned = r.replace(/^\/+/, "").replace(/\/+$/, "");
  return cleaned ? cleaned + "/" : "";
}

export function validateKey(key: string, root?: string): string {
  const bytes = Buffer.byteLength(key, "utf8");
  if (!key || bytes > 1024 || key.includes("\x00")) {
    throw newError("InvalidArgument", "", "ValidateKey", "", "invalid key length, encoding or NUL");
  }
  const cleaned = key.replace(/^\/+/, "");
  if (!cleaned) throw newError("InvalidArgument", "", "ValidateKey", "", "empty key after slash normalization");
  for (const seg of cleaned.split("/")) {
    if (seg === "." || seg === "..") {
      throw newError("InvalidArgument", "", "ValidateKey", "", "key contains . or .. path segment");
    }
  }
  const full = path.posix.normalize(cleaned);
  const normRoot = normalizeRoot(root);
  if (!normRoot) return full;
  const rootClean = normRoot.slice(0, -1);
  if (full === rootClean || !full.startsWith(rootClean + "/")) {
    throw newError("InvalidArgument", "", "ValidateKey", "", "key escapes root prefix");
  }
  return full.slice(rootClean.length + 1);
}

export function userKey(backendPath: string, root?: string): string {
  const base = backendPath.replace(/^\/+/, "");
  const normRoot = normalizeRoot(root);
  return normRoot ? normRoot.slice(0, -1) + "/" + base : base;
}
