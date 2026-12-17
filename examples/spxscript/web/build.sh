#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p dist
GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o dist/ixgo2.wasm .
# Cached Go toolchains ship read-only files. Keep repeated builds writable.
install -m 644 "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/wasm_exec.js
cp index.html style.css playground.js dist/
install -m 644 "$(go env GOROOT)/LICENSE" dist/GO-LICENSE
