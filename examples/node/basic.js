/** Minimal storage-kit example (Node.js). Run after `npm run build` in node/. */
"use strict";

const path = require("node:path");
const { loadConfigFile, normalizeRoot, openStore } = require("../../node/dist/src");

async function main() {
  const configPath = process.argv[2] || path.join(__dirname, "..", "config.yaml");
  const cfg = loadConfigFile(configPath);
  const store = await openStore(cfg.stores[cfg.default]);
  try {
    const prefix = normalizeRoot(cfg.stores[cfg.default].root || "");
    const key = prefix + "examples/hello.txt";
    await store.put(key, Buffer.from("hello storage-kit"));
    const info = await store.stat(key);
    console.log(`stat: key=${info.key} size=${info.size} capabilities=${store.capabilities().list().length}`);

    const chunks = [];
    for await (const chunk of await store.get(key)) chunks.push(chunk);
    console.log(`get: ${Buffer.concat(chunks).toString()}`);

    const page = await store.list(prefix + "examples/");
    for (const it of page.items) console.log(`list: ${it.key} (${it.size} bytes)`);

    await store.delete(key);
    console.log("deleted:", key);
  } finally {
    await store.close();
  }
}

main().catch((err) => {
  console.error("error:", String(err));
  process.exitCode = 1;
});
