"use strict";
const el = id => document.getElementById(id);
const canvas = document.querySelector("canvas");
const ctx = canvas.getContext("2d");
const editor = el("source");
const speed = el("speed");
const bend = el("bend");
const trail = [];
const times = new Float64Array(60);
let request, count = 0;

function draw() {
  const scale = canvas.width / 480;
  ctx.setTransform(scale, 0, 0, scale, canvas.width / 2, canvas.height / 2);
  ctx.clearRect(-240, -160, 480, 320);
  // Draw the most recent nine loops in age bands. Skip jumps across edges.
  ctx.lineWidth = 1.5;
  ctx.lineCap = "round";
  for (let end = trail.length - 1, age = 0; end > 0; end -= 36, age++) {
    ctx.beginPath();
    ctx.strokeStyle = 'hsla(' + (161 + age * 4) + ', 88%, 74%, ' + (1 - age / 23) + ')';
    for (let i = end; i > 0 && i > end - 36; i--) {
      const [x, y] = trail[i], [px, py] = trail[i - 1];
      if (Math.abs(px - x) > 240 || Math.abs(py - y) > 160) continue;
      ctx.moveTo(px, -py);
      ctx.lineTo(x, -y);
    }
    ctx.stroke();
  }

  const [x, y, heading] = trail.at(-1) || [0, 0, 90];
  ctx.save();
  ctx.translate(x, -y);
  ctx.rotate(heading * Math.PI / 180);
  ctx.fillStyle = "#fff2be";
  ctx.beginPath();
  ctx.moveTo(0, -14);
  ctx.lineTo(9, 10);
  ctx.lineTo(0, 6);
  ctx.lineTo(-9, 10);
  ctx.closePath();
  ctx.fill();
  ctx.fillStyle = "#ffb469";
  ctx.beginPath();
  ctx.moveTo(0, -14);
  ctx.lineTo(9, 10);
  ctx.lineTo(0, 6);
  ctx.fill();
  ctx.restore();
}

new ResizeObserver(() => {
  canvas.width = Math.round(canvas.clientWidth * devicePixelRatio);
  canvas.height = Math.round(canvas.width * 2 / 3);
  draw();
}).observe(canvas);

function statusText(text, state = "") {
  el("status").textContent = text;
  el("status").className = state;
  el("stop").disabled = state !== "running";
}

function stop(reason) {
  cancelAnimationFrame(request);
  statusText(reason);
}

function fail(error) {
  cancelAnimationFrame(request);
  statusText("出错", "failed");
  el("error").hidden = false;
  el("error").textContent = String(error);
}

function tick() {
  const step = speed.valueAsNumber, turn = bend.valueAsNumber;
  const before = performance.now();
  let pose;
  try {
    pose = glider.step(step, turn);
  } catch (err) {
    return fail(err);
  }
  times[count % times.length] = performance.now() - before;
  if (typeof pose === "string") return fail(pose);
  const [x, y, heading, done] = pose;
  if (![x, y, heading].every(Number.isFinite)) return fail("坐标或角度不是有限数值。");
  trail.push(pose);
  if (trail.length > 649) trail.shift();
  draw();
  count++;
  if (count === 1 || count % 10 === 0 || done) {
    const mean = times.reduce((a, b) => a + b, 0) * 1000 / Math.min(times.length, count);
    el("time").textContent = mean > 0 ? mean.toFixed(1) : "—";
  }
  el("frames").textContent = count;
  el("position").textContent = Math.round(x) + ", " + Math.round(y);
  if (done) stop("已结束");
  else request = requestAnimationFrame(tick);
}

function run() {
  stop("编译中");
  el("error").hidden = true;
  try {
    const error = glider.load(editor.value);
    if (error) return fail(error);
  } catch (err) {
    return fail(err);
  }
  count = 0;
  trail.length = 0;
  times.fill(0);
  statusText("运行中", "running");
  request = requestAnimationFrame(tick);
}

function numberLines() {
  el("lines").textContent = editor.value.split("\n").map((_, i) => i + 1).join("\n");
}

function showValues() {
  el("speedValue").value = speed.value;
  el("bendValue").value = bend.value + "°";
}

editor.oninput = numberLines;
editor.onscroll = () => { el("lines").scrollTop = editor.scrollTop; };
editor.onkeydown = ev => {
  if (ev.key === "Enter" && (ev.ctrlKey || ev.metaKey)) {
    ev.preventDefault();
    el("run").click();
  }
};
speed.oninput = bend.oninput = showValues;
el("run").onclick = run;
el("stop").onclick = () => stop("已停止");
el("reset").onclick = () => {
  editor.value = editor.defaultValue;
  editor.scrollTop = editor.scrollLeft = 0;
  speed.value = speed.defaultValue;
  bend.value = bend.defaultValue;
  numberLines();
  showValues();
  run();
};

async function wasmResponse() {
  const inline = document.getElementById("wasm-gzip");
  if (inline) {
    const compressed = Uint8Array.from(atob(inline.textContent), c => c.charCodeAt(0));
    const stream = new Blob([compressed]).stream().pipeThrough(new DecompressionStream("gzip"));
    return new Response(stream, {headers: {"Content-Type": "application/wasm"}});
  }
  if (location.protocol === "file:") throw Error("请通过本地 HTTP 服务打开此页面，或使用单文件离线版。");
  return fetch("ixgo2.wasm");
}

async function boot() {
  numberLines();
  showValues();
  const go = new Go();
  const response = await wasmResponse();
  if (!response.ok) throw Error("加载 ixgo2.wasm 失败，HTTP " + response.status);
  const stream = WebAssembly.instantiateStreaming &&
    response.headers.get("Content-Type") === "application/wasm";
  const { instance } = stream
    ? await WebAssembly.instantiateStreaming(response, go.importObject)
    : await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
  go.run(instance).catch(fail);
  el("run").disabled = el("reset").disabled = false;
  run();
}

boot().catch(fail);
