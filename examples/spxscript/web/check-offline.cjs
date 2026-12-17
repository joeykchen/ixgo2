// Validate the self-contained bundle without a browser or network access.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const { join } = require("node:path");
const { gunzipSync } = require("node:zlib");
const html = fs.readFileSync(process.argv[2] || join(__dirname,"dist/offline.html"), "utf8");
const base64 = html.match(/<script id="wasm-gzip" type="application\/octet-stream">([A-Za-z0-9+/=]+)<\/script>/)[1];
const moduleBytes = gunzipSync(Buffer.from(base64, "base64"));
const read = name => fs.readFileSync(join(__dirname,"dist",name));
assert.ok(moduleBytes.equals(read("ixgo2.wasm")));
assert.ok(WebAssembly.validate(moduleBytes));
assert.doesNotMatch(html, /<(script|link)\s[^>]*(src|href)=/);
for (const name of ["wasm_exec.js", "playground.js", "style.css", "GO-LICENSE"]) {
  assert.ok(html.includes(read(name).toString()), name);
}
console.log("Offline package verified, WebAssembly bytes:", moduleBytes.length);
