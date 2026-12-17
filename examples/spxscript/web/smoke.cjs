// Run after ./build.sh with Node 22+. Exercise the real browser bridge.
const assert = require("node:assert/strict");
const fs = require("node:fs");
process.chdir(__dirname);
require("./dist/wasm_exec.js");

async function check() {
  const go = new Go();
  const wasm = fs.readFileSync("dist/ixgo2.wasm");
  const { instance } = await WebAssembly.instantiate(wasm, go.importObject);
  go.run(instance).catch(error => { throw error; });

  const html = fs.readFileSync("dist/index.html", "utf8");
  const source = html.match(/<textarea[^>]*>([\s\S]+?)<\/textarea>/)[1].replaceAll("&lt;", "<");
  assert.equal(glider.load(source), "");
  for (let i = 1; i <= 648; i++) {
    const [x, y, heading, done] = glider.step(6, 5);
    assert.equal(done, false);
    assert.equal(heading, (90 + i * 5 + Math.floor((i - 1) / 72) * 40) % 360);
    if (i % 72 === 0) assert.ok(Math.hypot(x, y) < 1e-8);
  }

  assert.match(glider.load("onStart => { missing 1 }"), /missing/);
  assert.equal(glider.load("onStart => { for {} }"), "");
  assert.match(glider.step(6, 5), /waitNextFrame/);
  assert.equal(glider.load("onStart => { setXYpos 5, 12; move 3 }"), "");
  assert.deepEqual(glider.step(6, 5), [8, 12, 90, true]);
  console.log("Glider.spx passed 648 frames plus error, budget and restart checks.");
}

check().catch(error => { console.error(error); process.exitCode = 1; });
