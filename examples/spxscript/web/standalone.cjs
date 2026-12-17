// Run after build.sh. Include the Go SDK runtime license in the offline page.
const { readFileSync, writeFileSync } = require("node:fs");
const { gzipSync } = require("node:zlib");
const { join } = require("node:path");
const file = name => join(__dirname, "dist", name);
const read = name => readFileSync(file(name), "utf8");
const data = gzipSync(readFileSync(file("ixgo2.wasm")), { level: 9 }).toString("base64");
const html = read("index.html")
  .replace('<link rel="stylesheet" href="style.css">', () => '<style>' + read("style.css") + '</style>')
  .replace(/<script defer src=".*"><\/script>/g, "")
  .replace("</body>", () => [
    "<!-- Go SDK\n" + read("GO-LICENSE") + "\n-->",
    '<script id="wasm-gzip" type="application/octet-stream">' + data + '</script>',
    '<script>' + read("wasm_exec.js") + '</script>',
    '<script>' + read("playground.js") + '</script></body>'
  ].join("\n"));
writeFileSync(process.argv[2] || file("offline.html"), html);
