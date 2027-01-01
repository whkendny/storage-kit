/** Exponential full-jitter retry (spec/errors.yaml §10.2). */
import { normalize } from "./errors";

export function parseRetryAfter(value?: string): number {
  if (!value) return 0;
  const n = Number(value);
  return Number.isFinite(n) && n >= 0 ? n * 1000 : 0;
}

export async function doRetry(
  op: string,
  provider: string,
  key: string,
  maxAttempts: number,
  baseDelayMs: number,
  maxDelayMs: number,
  idempotent: boolean,
  fn: (attempt: number) => Promise<unknown>,
): Promise<{ attempt: number; result?: unknown }> {
  const attempts = Math.max(1, maxAttempts);
  let lastErr: ReturnType<typeof normalize> | undefined;
  for (let attempt = 1; attempt <= attempts; attempt++) {
    try {
      return { attempt, result: await fn(attempt) };
    } catch (err) {
      lastErr = normalize(err, provider, op, key);
      if (!idempotent || !lastErr.temporary || attempt === attempts) throw lastErr;
      const cap = Math.min(maxDelayMs, baseDelayMs * Math.pow(2, attempt - 1));
      const delay = Math.random() * cap;
      const serverDelay = parseRetryAfter(lastErr.retryAfter);
      await new Promise((r) => setTimeout(r, Math.max(delay, serverDelay)));
    }
  }
  throw lastErr;
}
