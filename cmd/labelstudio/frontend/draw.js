"use strict";
// The Draw tab: a canvas at the real dot resolution (1 canvas pixel = 1 printed dot) with
// eight gray levels. The gray picture is kept here in `dr.g`; what it will look like on paper
// (dithered, masked to the label shape) is computed by Go (DitherDrawing) and shown next to it.

const GRAYS = [255, 219, 182, 146, 109, 73, 36, 0];
const UNDO_CAP = 30;
const dr = {
  w: 0, h: 0, g: null, undo: [], redo: [],
  tool: "brush", color: 7, size: 3, soft: false, filled: false, zoom: 2,
  target: "label", element: -1, saved: null, // saved: the label drawing while an element image is edited
  guide: "", info: null, tune: null, // tune: the ImageTune of the drawing (null = none)
  baPrev: "dither",
  drawing: false, base: null, start: null, last: null, pan: null, space: false,
  inflight: false, dirty: false, lastReq: 0, timer: 0,
};
const drCanvas = $("#dr-canvas");
const drCtx = drCanvas.getContext("2d", { willReadFrequently: true });

// ---- palette and controls -----------------------------------------------------------
GRAYS.forEach((v, i) => {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "swatch";
  b.style.background = `rgb(${v},${v},${v})`;
  b.title = `Level ${i} (${v})`;
  b.onclick = () => { dr.color = i; if (dr.tool === "eraser" || dr.tool === "picker") setTool("brush"); markControls(); };
  $("#dr-palette").append(b);
});
function setTool(t) { dr.tool = t; markControls(); }
function markControls() {
  $$("#dr-tools button").forEach(b => b.classList.toggle("on", b.dataset.tool === dr.tool));
  $$("#dr-palette .swatch").forEach((b, i) => b.classList.toggle("on", i === dr.color));
  $("#dr-stage").style.cursor = dr.tool === "pan" ? "grab" : "crosshair";
  $("#dr-undo").disabled = !dr.undo.length;
  $("#dr-redo").disabled = !dr.redo.length;
  $("#dr-level-box").hidden = $("#dr-method").value !== "threshold";
}
$$("#dr-tools button").forEach(b => b.onclick = () => setTool(b.dataset.tool));
$("#dr-size").oninput = () => { dr.size = Number($("#dr-size").value); $("#dr-size-n").textContent = dr.size; };
$("#dr-soft").onchange = () => { dr.soft = $("#dr-soft").checked; };
$("#dr-filled").onchange = () => { dr.filled = $("#dr-filled").checked; };
$("#dr-zoom").onchange = () => { dr.zoom = Number($("#dr-zoom").value); applyLayout(); };
for (const id of ["dr-guide", "dr-dither-on", "dr-view", "dr-method", "dr-level"]) {
  $("#" + id).onchange = () => { markControls(); applyLayout(); scheduleDither(); };
}
$("#dr-method").value = localStorage.getItem("drMethod") || "bayer";
$("#dr-method").addEventListener("change", () => { localStorage.setItem("drMethod", $("#dr-method").value); drTune.refresh(); });
try { dr.tune = JSON.parse(localStorage.getItem("drTune") || "null"); } catch (e) { dr.tune = null; }

// the Tuning section: adjustments, tone curve, dithering options, dot cleanup
const drTune = buildTunePanel({
  get: () => dr.tune,
  set: (t, why) => {
    dr.tune = t;
    if (dr.target === "label") localStorage.setItem("drTune", JSON.stringify(t));
    scheduleDither();
  },
  getMethod: () => [$("#dr-method").value, 128],
  setMethod: (m, level) => {
    $("#dr-method").value = m;
    localStorage.setItem("drMethod", m);
    if (level) $("#dr-level").value = level;
    markControls();
  },
});
$("#dr-tune").append(drTune.el);
document.addEventListener("curveschanged", () => drTune.refresh());

// before / after: flips between the gray picture and the dots
$("#dr-ba").onclick = () => {
  const v = $("#dr-view");
  if (v.value === "both") v.value = "dither";
  else v.value = v.value === "dither" ? "gray" : "dither";
  $("#dr-dither-on").checked = true;
  applyLayout(); scheduleDither();
  $("#dr-ba").textContent = v.value === "gray" ? "Before (gray)" : "After (dots)";
};

const paintValue = () => (dr.tool === "eraser" ? 255 : GRAYS[dr.color]);
const ditherLevel = () => Math.max(1, Math.min(255, parseInt($("#dr-level").value, 10) || 128));

// ---- canvas ---------------------------------------------------------------------------
function newCanvas(w, h) {
  dr.w = w; dr.h = h;
  dr.g = new Uint8ClampedArray(w * h).fill(255);
  dr.undo = []; dr.redo = [];
  drCanvas.width = w; drCanvas.height = h;
  dr.img = drCtx.createImageData(w, h);
  redraw();
  applyLayout();
  markControls();
}
function redraw() {
  const px = dr.img.data, g = dr.g;
  for (let i = 0, j = 0; i < g.length; i++, j += 4) { px[j] = px[j + 1] = px[j + 2] = g[i]; px[j + 3] = 255; }
  drCtx.putImageData(dr.img, 0, 0);
}
function applyLayout() {
  const wpx = dr.w * dr.zoom + "px", hpx = dr.h * dr.zoom + "px";
  const view = $("#dr-view").value, dith = $("#dr-dither-on").checked;
  for (const el of [drCanvas, $("#dr-dither"), $("#dr-guide-gray"), $("#dr-guide-dither")]) {
    el.style.width = wpx; el.style.height = hpx;
  }
  $("#dr-pane-gray").style.width = wpx; $("#dr-pane-gray").style.height = hpx;
  $("#dr-pane-dither").style.width = wpx; $("#dr-pane-dither").style.height = hpx;
  $("#dr-pane-gray").hidden = dith && view === "dither";
  $("#dr-pane-dither").hidden = !dith || view === "gray";
  const guide = $("#dr-guide").checked && dr.target === "label" && dr.guide;
  for (const id of ["dr-guide-gray", "dr-guide-dither"]) {
    $("#" + id).hidden = !guide;
    if (guide && $("#" + id).src !== dr.guide) $("#" + id).src = dr.guide;
  }
  $("#dr-dims").textContent = dr.w ? `${dr.w} x ${dr.h} dots = ${dr.w / DOTS_PER_MM} x ${dr.h / DOTS_PER_MM} mm` : "";
}

function pushUndo(snapshot) {
  dr.undo.push(snapshot);
  if (dr.undo.length > UNDO_CAP) dr.undo.shift();
  dr.redo = [];
}
function drUndo() {
  if (!dr.undo.length) return;
  dr.redo.push(dr.g.slice());
  dr.g.set(dr.undo.pop());
  redraw(); markControls(); scheduleDither();
}
function drRedo() {
  if (!dr.redo.length) return;
  dr.undo.push(dr.g.slice());
  dr.g.set(dr.redo.pop());
  redraw(); markControls(); scheduleDither();
}
$("#dr-undo").onclick = drUndo;
$("#dr-redo").onclick = drRedo;
$("#dr-clear").onclick = () => {
  pushUndo(dr.g.slice());
  dr.g.fill(255);
  redraw(); markControls(); scheduleDither();
};

// ---- painting ---------------------------------------------------------------------------
function stamp(x, y, v) {
  const { w, h, g, size } = dr;
  if (size <= 1) {
    if (x >= 0 && y >= 0 && x < w && y < h) g[y * w + x] = v;
    return;
  }
  const r = size / 2, rr = r + 0.5;
  const x0 = Math.max(0, Math.floor(x - rr)), x1 = Math.min(w - 1, Math.ceil(x + rr));
  const y0 = Math.max(0, Math.floor(y - rr)), y1 = Math.min(h - 1, Math.ceil(y + rr));
  for (let py = y0; py <= y1; py++) {
    for (let px = x0; px <= x1; px++) {
      const d2 = (px - x) * (px - x) + (py - y) * (py - y);
      const i = py * w + px;
      if (!dr.soft) {
        if (d2 <= r * r) g[i] = v;
      } else {
        const d = Math.sqrt(d2);
        if (d < rr) g[i] = Math.round(g[i] + (v - g[i]) * Math.pow(1 - d / rr, 1.5) * 0.35);
      }
    }
  }
}
function strokeLine(x0, y0, x1, y1, v) {
  const step = dr.soft ? Math.max(1, dr.size / 6) : 1;
  const n = Math.max(1, Math.ceil(Math.hypot(x1 - x0, y1 - y0) / step));
  for (let i = 0; i <= n; i++) stamp(Math.round(x0 + (x1 - x0) * i / n), Math.round(y0 + (y1 - y0) * i / n), v);
}
function fillRows(x0, x1, y, v) {
  if (y < 0 || y >= dr.h) return;
  for (let x = Math.max(0, x0); x <= Math.min(dr.w - 1, x1); x++) dr.g[y * dr.w + x] = v;
}
function drawRect(a, b, v) {
  const x0 = Math.min(a[0], b[0]), x1 = Math.max(a[0], b[0]), y0 = Math.min(a[1], b[1]), y1 = Math.max(a[1], b[1]);
  if (dr.filled) for (let y = y0; y <= y1; y++) fillRows(x0, x1, y, v);
  strokeLine(x0, y0, x1, y0, v); strokeLine(x1, y0, x1, y1, v);
  strokeLine(x1, y1, x0, y1, v); strokeLine(x0, y1, x0, y0, v);
}
function drawEllipse(a, b, v) {
  const x0 = Math.min(a[0], b[0]), x1 = Math.max(a[0], b[0]), y0 = Math.min(a[1], b[1]), y1 = Math.max(a[1], b[1]);
  const cx = (x0 + x1) / 2, cy = (y0 + y1) / 2, rx = (x1 - x0) / 2, ry = (y1 - y0) / 2;
  if (dr.filled && ry > 0) {
    for (let y = y0; y <= y1; y++) {
      const t = 1 - ((y - cy) / ry) ** 2;
      if (t >= 0) { const hw = rx * Math.sqrt(t); fillRows(Math.round(cx - hw), Math.round(cx + hw), y, v); }
    }
  }
  const n = Math.max(24, Math.ceil(2 * Math.PI * Math.max(rx, ry)));
  let prev = [Math.round(cx + rx), Math.round(cy)];
  for (let i = 1; i <= n; i++) {
    const t = 2 * Math.PI * i / n;
    const p = [Math.round(cx + rx * Math.cos(t)), Math.round(cy + ry * Math.sin(t))];
    strokeLine(prev[0], prev[1], p[0], p[1], v);
    prev = p;
  }
}
function floodFill(x, y, v) {
  const { w, h, g } = dr;
  const t = g[y * w + x];
  if (t === v) return;
  const stack = [x, y];
  while (stack.length) {
    const cy = stack.pop(), cx = stack.pop();
    if (g[cy * w + cx] !== t) continue;
    let l = cx, r = cx;
    while (l > 0 && g[cy * w + l - 1] === t) l--;
    while (r < w - 1 && g[cy * w + r + 1] === t) r++;
    for (let i = l; i <= r; i++) g[cy * w + i] = v;
    for (const ny of [cy - 1, cy + 1]) {
      if (ny < 0 || ny >= h) continue;
      let run = false;
      for (let i = l; i <= r; i++) {
        const match = g[ny * w + i] === t;
        if (match && !run) stack.push(i, ny);
        run = match;
      }
    }
  }
}
function nearestLevel(v) {
  let best = 0;
  GRAYS.forEach((gv, i) => { if (Math.abs(gv - v) < Math.abs(GRAYS[best] - v)) best = i; });
  return best;
}

const pane = $("#dr-pane-gray");
function canvasPoint(ev) {
  const r = drCanvas.getBoundingClientRect();
  const x = Math.floor((ev.clientX - r.left) / dr.zoom), y = Math.floor((ev.clientY - r.top) / dr.zoom);
  return [Math.max(0, Math.min(dr.w - 1, x)), Math.max(0, Math.min(dr.h - 1, y))];
}
const panning = ev => ev.button === 1 || dr.tool === "pan" || dr.space;

pane.addEventListener("pointerdown", ev => {
  if (panning(ev) || ev.button !== 0 || !dr.g) return;
  const p = canvasPoint(ev);
  if (dr.tool === "picker") {
    dr.color = nearestLevel(dr.g[p[1] * dr.w + p[0]]);
    setTool("brush");
    return;
  }
  dr.base = dr.g.slice();
  dr.start = dr.last = p;
  dr.drawing = true;
  pane.setPointerCapture(ev.pointerId);
  const v = paintValue();
  if (dr.tool === "fill") floodFill(p[0], p[1], v);
  else if (dr.tool === "brush" || dr.tool === "eraser") stamp(p[0], p[1], v);
  redraw();
  if (dr.tool === "fill") endStroke();
});
pane.addEventListener("pointermove", ev => {
  if (!dr.drawing) return;
  const p = canvasPoint(ev);
  const v = paintValue();
  if (dr.tool === "brush" || dr.tool === "eraser") {
    strokeLine(dr.last[0], dr.last[1], p[0], p[1], v);
    dr.last = p;
  } else if (["line", "rect", "ellipse"].includes(dr.tool)) {
    dr.g.set(dr.base);
    if (dr.tool === "line") strokeLine(dr.start[0], dr.start[1], p[0], p[1], v);
    else if (dr.tool === "rect") drawRect(dr.start, p, v);
    else drawEllipse(dr.start, p, v);
  } else return;
  redraw();
  scheduleDither();
});
function endStroke() {
  if (!dr.drawing) return;
  dr.drawing = false;
  let changed = false;
  for (let i = 0; i < dr.g.length && !changed; i++) changed = dr.g[i] !== dr.base[i];
  if (changed) { pushUndo(dr.base); markControls(); scheduleDither(); }
  dr.base = null;
}
pane.addEventListener("pointerup", endStroke);
pane.addEventListener("pointercancel", endStroke);

// pan: the Pan tool, the middle button, or Space held down
const stageEl = $("#dr-stage");
stageEl.addEventListener("pointerdown", ev => {
  if (!panning(ev)) return;
  dr.pan = { x: ev.clientX, y: ev.clientY, left: stageEl.scrollLeft, top: stageEl.scrollTop };
  stageEl.setPointerCapture(ev.pointerId);
  stageEl.style.cursor = "grabbing";
  ev.preventDefault();
});
stageEl.addEventListener("pointermove", ev => {
  if (!dr.pan) return;
  stageEl.scrollLeft = dr.pan.left - (ev.clientX - dr.pan.x);
  stageEl.scrollTop = dr.pan.top - (ev.clientY - dr.pan.y);
});
const endPan = () => { dr.pan = null; markControls(); };
stageEl.addEventListener("pointerup", endPan);
stageEl.addEventListener("pointercancel", endPan);

document.addEventListener("keydown", ev => {
  if (!$("#tab-draw").classList.contains("active") || modalDone || (ev.target && /^(INPUT|TEXTAREA|SELECT)$/.test(ev.target.tagName))) return;
  const k = ev.key.toLowerCase();
  if ((ev.ctrlKey || ev.metaKey) && k === "z") { ev.preventDefault(); ev.shiftKey ? drRedo() : drUndo(); return; }
  if ((ev.ctrlKey || ev.metaKey) && k === "y") { ev.preventDefault(); drRedo(); return; }
  if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
  if (k === " ") { dr.space = true; stageEl.style.cursor = "grab"; ev.preventDefault(); return; }
  const tool = { b: "brush", e: "eraser", l: "line", r: "rect", o: "ellipse", f: "fill", i: "picker", h: "pan" }[k];
  if (tool) setTool(tool);
});
document.addEventListener("keyup", ev => { if (ev.key === " ") { dr.space = false; markControls(); } });

// ---- the dithered preview (Go) -----------------------------------------------------------
function scheduleDither() {
  if (!$("#dr-dither-on").checked || !dr.g || dr.timer) return;
  const wait = Math.max(0, 150 - (Date.now() - dr.lastReq));
  dr.timer = setTimeout(() => { dr.timer = 0; sendDither(); }, wait);
}
async function sendDither() {
  if (dr.inflight) { dr.dirty = true; return; }
  dr.inflight = true;
  dr.lastReq = Date.now();
  try {
    const res = await api().DitherDrawing({
      image: drCanvas.toDataURL("image/png"), method: $("#dr-method").value, level: ditherLevel(), tune: dr.tune,
      target: dr.target === "label" ? "label" : "box",
    });
    if (res.error) $("#dr-hint").textContent = res.error;
    else { $("#dr-hint").textContent = ""; $("#dr-dither").src = res.image; }
  } catch (e) {
    $("#dr-hint").textContent = errText(e);
  }
  dr.inflight = false;
  if (dr.dirty) { dr.dirty = false; scheduleDither(); }
}

// ---- pictures into the canvas -------------------------------------------------------------
function loadImage(src) {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error("The picture could not be read."));
    img.src = src;
  });
}
// draws the picture scaled to fit (never cropped), centred on white, as gray
function fitPicture(img, sw, sh) {
  const c = document.createElement("canvas");
  c.width = dr.w; c.height = dr.h;
  const x = c.getContext("2d", { willReadFrequently: true });
  x.fillStyle = "#fff";
  x.fillRect(0, 0, dr.w, dr.h);
  const k = Math.min(dr.w / sw, dr.h / sh);
  const dw = Math.max(1, Math.round(sw * k)), dh = Math.max(1, Math.round(sh * k));
  x.imageSmoothingQuality = "high";
  x.drawImage(img, Math.floor((dr.w - dw) / 2), Math.floor((dr.h - dh) / 2), dw, dh);
  const d = x.getImageData(0, 0, dr.w, dr.h).data;
  for (let i = 0, j = 0; i < dr.g.length; i++, j += 4) {
    dr.g[i] = Math.round(0.2126 * d[j] + 0.7152 * d[j + 1] + 0.0722 * d[j + 2]);
  }
}
async function setPicture(src) {
  const img = await loadImage(src);
  pushUndo(dr.g.slice());
  fitPicture(img, img.naturalWidth, img.naturalHeight);
  redraw(); markControls(); scheduleDither();
}
$("#dr-import").onclick = () => $("#dr-file").click();
$("#dr-file").onchange = async () => {
  const f = $("#dr-file").files[0];
  $("#dr-file").value = "";
  if (!f) return;
  const url = URL.createObjectURL(f);
  try { await setPicture(url); } catch (e) { await alertBox(errText(e)); }
  URL.revokeObjectURL(url);
};

// ---- target: the whole label, or the box of an image element ------------------------------------
async function loadLabelTarget() {
  let t;
  try { t = await api().GetDrawingTarget(); } catch (e) { $("#dr-hint").textContent = errText(e); return; }
  if (t.error) { $("#dr-hint").textContent = t.error; return; }
  dr.guide = t.guide;
  if (dr.w !== t.w || dr.h !== t.h) {
    const old = dr.g && dr.undo.length ? { c: drCanvas, w: dr.w, h: dr.h } : null; // something was drawn: keep it, fitted
    let copy = null;
    if (old) { copy = document.createElement("canvas"); copy.width = old.w; copy.height = old.h; copy.getContext("2d").drawImage(drCanvas, 0, 0); }
    newCanvas(t.w, t.h);
    if (copy) {
      fitPicture(copy, copy.width, copy.height);
      redraw();
      $("#dr-hint").textContent = "The label changed: the drawing was fitted to its new size.";
    }
  }
  applyLayout();
  scheduleDither();
}
function setMode(mode) {
  const el = mode === "element";
  $("#dr-label-actions").hidden = el;
  $("#dr-element-actions").hidden = !el;
  const sel = $("#dr-target");
  sel.textContent = "";
  sel.append(new Option(el ? `Image of element ${dr.element + 1}` : "Whole label", el ? "element" : "label"));
  sel.disabled = true;
}

async function drawForElement(i) {
  const b = editorBoxDots(i), e = editorElement(i);
  if (!b || !b.w || !b.h) { await alertBox("Give the image element a size first: it has no box on the label yet."); return; }
  if (dr.target === "label") dr.labelTune = dr.tune;
  if (dr.target === "label" && dr.g) dr.saved = { w: dr.w, h: dr.h, g: dr.g.slice(), undo: dr.undo, redo: dr.redo };
  dr.target = "element";
  dr.element = i;
  newCanvas(b.w, b.h);
  setMode("element");
  $("#dr-element-info").textContent = `The picture fills a box of ${b.w} x ${b.h} dots (${b.w / DOTS_PER_MM} x ${b.h / DOTS_PER_MM} mm). It prints exactly as the dithered view shows.`;
  $("#dr-method").value = (e.tune && e.tune.method) || e.dither || "bayer";
  if (e.level) $("#dr-level").value = e.level;
  dr.tune = e.tune ? JSON.parse(JSON.stringify(e.tune)) : null;
  delete (dr.tune || {}).method; // the method select decides
  if (dr.tune && !Object.keys(dr.tune).length) dr.tune = null;
  drTune.refresh();
  markControls();
  selectTab("draw");
  if (e.data) { try { await setPicture(e.data); dr.undo = []; markControls(); } catch (err) { /* a picture that cannot be shown: start blank */ } }
  scheduleDither();
}
async function endElementMode() {
  if (dr.target !== "label") { dr.tune = dr.labelTune || null; dr.labelTune = null; drTune.refresh(); }
  dr.target = "label";
  dr.element = -1;
  setMode("label");
  const s = dr.saved;
  dr.saved = null;
  if (s) {
    newCanvas(s.w, s.h);
    dr.g.set(s.g); dr.undo = s.undo; dr.redo = s.redo;
    redraw(); markControls();
  }
  await loadLabelTarget();
}
$("#dr-use").onclick = async () => {
  try {
    const data = await api().GrayPNG(drCanvas.toDataURL("image/png"));
    editorSetImage(dr.element, data, $("#dr-method").value, ditherLevel(), dr.tune);
    await endElementMode();
    selectTab("editor");
  } catch (e) { await alertBox(errText(e)); }
};
$("#dr-cancel").onclick = async () => { await endElementMode(); selectTab("editor"); };

// insert the whole drawing as an image element of the template being edited
$("#dr-to-editor").onclick = async () => {
  try {
    const data = await api().GrayPNG(drCanvas.toDataURL("image/png"));
    await editorInsertImage(data, $("#dr-method").value, ditherLevel(), dr.tune);
    selectTab("editor");
  } catch (e) { await alertBox(errText(e)); }
};

// ---- saved drawings -------------------------------------------------------------------------------
let drawings = [];
async function refreshDrawings() {
  try { drawings = (await api().ListDrawings()) || []; } catch (e) { drawings = []; }
  const sel = $("#dr-list");
  sel.textContent = "";
  for (const d of drawings) sel.append(new Option(`${d.name}  (${d.w}x${d.h}, ${d.when})`, d.file));
}
async function saveDrawing(name) {
  const image = drCanvas.toDataURL("image/png");
  let r = await api().SaveDrawing(name, image, false);
  if (r.exists) {
    if (!(await confirmBox(`A drawing named "${r.info.name}" already exists. Replace it?`))) return null;
    r = await api().SaveDrawing(name, image, true);
  }
  if (!r.ok) { await alertBox(r.error); return null; }
  await refreshDrawings();
  return r.info;
}
$("#dr-save").onclick = async () => {
  try {
    const info = await saveDrawing($("#dr-name").value);
    if (info) setStatus(`Drawing saved as ${info.file}`);
  } catch (e) { await alertBox(errText(e)); }
};
async function openDrawingFile(file) {
  if (dr.target !== "label") await endElementMode();
  await loadLabelTarget();
  try {
    const d = await api().LoadDrawing(file);
    await setPicture(d.image);
    $("#dr-name").value = file.replace(/\.png$/i, "");
    if (d.w !== dr.w || d.h !== dr.h) $("#dr-hint").textContent = `The drawing is ${d.w} x ${d.h} dots; the label needs ${dr.w} x ${dr.h}, so it was fitted.`;
  } catch (e) { await alertBox(errText(e)); }
}
$("#dr-load").onclick = () => { const f = $("#dr-list").value; if (f) openDrawingFile(f); };
$("#dr-list").ondblclick = $("#dr-load").onclick;
$("#dr-delete").onclick = async () => {
  const f = $("#dr-list").value;
  if (!f || !(await confirmBox(`Delete the drawing "${f}"? This cannot be undone.`))) return;
  try { await api().DeleteDrawing(f); await refreshDrawings(); } catch (e) { await alertBox(errText(e)); }
};
$("#dr-print").onclick = async () => {
  const n = Math.max(1, parseInt($("#dr-copies").value, 10) || 1);
  try {
    const info = await saveDrawing($("#dr-name").value);
    if (!info) return;
    const heat = id => { const v = parseInt($("#" + id).value, 10); return Number.isFinite(v) ? v : null; };
    await startPrint(() => api().PrintDrawingTuned({
      file: info.file, method: $("#dr-method").value, level: ditherLevel(), copies: n, tune: dr.tune,
      density: heat("dr-density"), speed: heat("dr-speed"),
    }));
  } catch (e) { await alertBox(errText(e)); }
};

document.addEventListener("tabshown", async ev => {
  if (ev.detail !== "draw") return;
  if (dr.target === "label") await loadLabelTarget();
  refreshDrawings();
  markControls();
});
document.addEventListener("settingschanged", () => { if (dr.target === "label" && $("#tab-draw").classList.contains("active")) loadLabelTarget(); });
setMode("label");
markControls();
