"use strict";
// UI glue only: every action calls a method of the Go App (window.go.main.App.*).
// Rendering, parsing, printing and settings rules all live in Go.

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const api = () => window.go.main.App;
const errText = e => String((e && e.message) || e);

const APP_NAME = "P1 Label Studio";
const DOTS_PER_MM = 8; // 203 dpi, for showing the preview at its real size
const SETTING_KEYS = ["mac", "channel", "com_port", "cloud_url", "cloud_token", "cloud_printer", "label_w_mm", "label_h_mm", "gap_mm",
  "paper", "density", "speed", "caption_size", "x_offset_mm", "body_mm", "face_w_mm", "tail_mm", "tail_w_mm"];
const SVGNS = "http://www.w3.org/2000/svg";

let history = [];
let settings = null; // the settings as last returned by Go
let typeList = null; // catalog and current selection
let selected = new Set(); // selected history rows (indexes)
let anchor = -1;
let busy = false;
let zoom = Number(localStorage.getItem("zoom")) || 1;
let gridOn = !!localStorage.getItem("grid");

// ---- status, dialogs ---------------------------------------------------------
function setStatus(text, isError = false) {
  const f = $("#status");
  f.textContent = text;
  f.classList.toggle("err", isError);
}

let modalDone = null;
function showModal(text, { confirm = false } = {}) {
  return new Promise(resolve => {
    $("#modal-text").textContent = text;
    $("#modal-ok").textContent = confirm ? "Yes" : "OK";
    $("#modal-cancel").hidden = !confirm;
    $("#modal").hidden = false;
    $("#modal-ok").focus();
    modalDone = ok => { $("#modal").hidden = true; modalDone = null; resolve(ok); };
  });
}
const alertBox = text => showModal(text);
const confirmBox = text => showModal(text, { confirm: true });
$("#modal-ok").onclick = () => modalDone && modalDone(true);
$("#modal-cancel").onclick = () => modalDone && modalDone(false);

document.addEventListener("keydown", e => {
  if (e.key === "Escape") {
    if (modalDone) modalDone(false);
    else if (!$("#types").hidden) closeTypes();
    else if (!$("#curves").hidden) closeCurves();
    else if (!$("#scanner").hidden) closeScanner();
  }
});

// ---- tabs --------------------------------------------------------------------
function selectTab(name) {
  $$("#tabs button").forEach(b => b.classList.toggle("active", b.dataset.tab === name));
  $$(".tab").forEach(t => t.classList.toggle("active", t.id === "tab-" + name));
  document.dispatchEvent(new CustomEvent("tabshown", { detail: name }));
}
$$("#tabs button").forEach(b => b.onclick = () => selectTab(b.dataset.tab));

// ---- preview -----------------------------------------------------------------
// The PNG is the exact bitmap that will be printed (1 pixel = 1 dot). It is shown at the
// label's real size: 8 dots per mm, so width_mm = dots / 8 (times the chosen zoom).
function showPreview(box, res) {
  box._res = res;
  box.textContent = "";
  if (res.error) {
    const p = document.createElement("div");
    p.className = "err";
    p.textContent = res.error;
    box.append(p);
    return;
  }
  if (!res.image) { box.textContent = box.dataset.empty; return; }
  const img = document.createElement("img");
  img.src = res.image;
  img.alt = "Label preview";
  const wmm = res.w / DOTS_PER_MM, hmm = res.h / DOTS_PER_MM;
  img.style.width = (wmm * zoom) + "mm";
  img.style.height = (hmm * zoom) + "mm";
  if (res.shape === "round") img.style.clipPath = `circle(${Math.min(wmm, hmm) / 2 * zoom}mm at 50% 50%)`;
  if (res.shape === "rounded") img.style.clipPath = `inset(0 round ${res.corner_mm * zoom}mm)`;
  const wrap = document.createElement("div");
  wrap.className = "outline";
  wrap.append(img, previewOverlay(res, wmm, hmm));
  const grid = dotGrid();
  if (grid) wrap.append(grid);
  const meta = document.createElement("div");
  meta.className = "meta";
  meta.append(`${res.w / DOTS_PER_MM} x ${res.h / DOTS_PER_MM} mm (${res.w} x ${res.h} dots) - `);
  const sel = document.createElement("select");
  for (const z of [1, 2, 3, 4, 6, 8]) {
    const o = new Option(z === 1 ? "real size" : `x${z}`, z);
    o.selected = z === zoom;
    sel.append(o);
  }
  sel.onchange = () => {
    zoom = Number(sel.value);
    localStorage.setItem("zoom", zoom);
    $$(".preview").forEach(b => b._res && showPreview(b, b._res));
  };
  meta.append(sel);
  if (zoom >= 2) {
    const l = document.createElement("label");
    l.className = "check inl";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = gridOn;
    cb.onchange = () => {
      gridOn = cb.checked;
      localStorage.setItem("grid", gridOn ? "1" : "");
      $$(".preview").forEach(b => b._res && showPreview(b, b._res));
    };
    l.append(cb, " dot grid");
    meta.append(" ", l);
  }
  box.append(wrap, meta);
}

// optional grid over a magnified preview: one line per dot when a dot is big enough to see,
// otherwise one per millimetre
function dotGrid() {
  if (!gridOn || zoom < 2) return null;
  const dotPx = zoom / DOTS_PER_MM * 96 / 25.4;
  const pitch = dotPx >= 3 ? zoom / DOTS_PER_MM : zoom;
  const d = document.createElement("div");
  d.className = "dotgrid";
  d.style.backgroundSize = `${pitch}mm ${pitch}mm`;
  return d;
}


// label outline over the true-size bitmap (millimetre units): the shape's edge, and for
// cable labels the two faces, the fold line and the tail strip
function previewOverlay(res, wmm, hmm) {
  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("class", "over");
  svg.setAttribute("viewBox", `0 0 ${wmm} ${hmm}`);
  svg.style.width = (wmm * zoom) + "mm";
  svg.style.height = (hmm * zoom) + "mm";
  const add = (name, attrs, cls) => el(name, { ...attrs, class: cls }, svg);
  if (res.shape === "round") {
    add("circle", { cx: wmm / 2, cy: hmm / 2, r: Math.min(wmm, hmm) / 2 - .2 }, "edge");
  } else if (res.shape === "rounded") {
    add("rect", { x: .2, y: .2, width: wmm - .4, height: hmm - .4, rx: res.corner_mm }, "edge");
  } else if (res.shape === "cable_flag") {
    const g = cableGeom({ ...res, width_mm: wmm }, res.tail_first, res.tail_side);
    add("rect", { x: g.tailX, y: g.yTail, width: res.tail_w_mm, height: res.tail_mm }, "tail");
    add("rect", { x: g.xA, y: g.yBody, width: res.face_w_mm, height: res.body_mm }, "edge");
    add("rect", { x: g.xB, y: g.yBody, width: res.face_w_mm, height: res.body_mm }, "edge");
    add("line", { x1: g.xFold, y1: g.yBody, x2: g.xFold, y2: g.yBody + res.body_mm }, "fold");
  } else {
    add("rect", { x: .2, y: .2, width: wmm - .4, height: hmm - .4 }, "edge");
  }
  return svg;
}

let seq = { single: 0, batch: 0 };
async function updateSingle() {
  const my = ++seq.single;
  const res = await api().PreviewTemplate(curTemplate, collectFields());
  if (my === seq.single) showPreview($("#prev-single"), res);
}
async function updateBatch() {
  const my = ++seq.batch;
  const info = await api().PreviewBatch($("#batch-text").value);
  if (my !== seq.batch) return;
  showPreview($("#prev-batch"), info.labels ? info.preview : {});
  if (info.labels) setStatus(`${info.labels} label(s), ${info.prints} print(s) in batch`);
}
function debounce(fn, ms = 120) {
  let t;
  return () => { clearTimeout(t); t = setTimeout(fn, ms); };
}
const updateSingleSoon = debounce(updateSingle);
const updateBatchSoon = debounce(updateBatch);
$("#batch-text").oninput = updateBatchSoon;

// ---- printing ----------------------------------------------------------------
function setBusy(b) {
  busy = b;
  $$(".needs-idle").forEach(el => el.disabled = b);
  updateHistoryButtons();
}

// call() adds labels to the print queue in Go; the queue prints them (see queue.js).
async function startPrint(call) {
  try {
    await call();
    setStatus("Added to the print queue");
  } catch (e) {
    await alertBox(errText(e));
  }
}

// labels were added to the front of the history: keep the same rows selected
window.runtime.EventsOn("history:changed", ev => {
  selected = new Set([...selected].map(i => i + (ev.added || 0)));
  history = ev.history || [];
  renderHistory();
});

$("#btn-print").onclick = () => {
  const n = Math.max(1, parseInt($("#copies").value, 10) || 1);
  startPrint(() => api().PrintTemplate(curTemplate, collectFields(), n));
};

// ---- templates ---------------------------------------------------------------
// The form is generated from the placeholders of the chosen template (Go: ListTemplates).
let tplList = { templates: [], errors: [], payloads: [] };
let curTemplate = localStorage.getItem("template") || "classic";
const tplValues = {}; // what was typed, per template
const currentTemplate = () => tplList.templates.find(t => t.name === curTemplate);
function collectFields() {
  const out = {};
  $$("#tpl-form [data-key]").forEach(e => out[e.dataset.key] = e.value);
  return out;
}
function rememberFields() { tplValues[curTemplate] = collectFields(); }

function buildForm() {
  const t = currentTemplate();
  const form = $("#tpl-form");
  form.textContent = "";
  $("#tpl-desc").textContent = t ? t.description + (t.uses_counter ? ` Next number: ${t.next_counter}.` : "") : "";
  let qrField = null;
  for (const f of (t ? t.fields : [])) {
    const label = document.createElement("label");
    label.textContent = f.label;
    const input = document.createElement(f.multiline ? "textarea" : "input");
    if (f.multiline) input.rows = 4; else input.type = "text";
    input.spellcheck = false;
    input.dataset.key = f.key;
    input.id = "f-" + f.key.replace(/[^A-Za-z0-9_-]/g, "_");
    label.htmlFor = input.id;
    input.value = (tplValues[curTemplate] || {})[f.key] || "";
    input.oninput = () => { rememberFields(); updateSingleSoon(); };
    form.append(label, input);
    if (f.qr && !qrField) qrField = input;
  }
  $("#qr-helper").hidden = !qrField;
  $("#qr-helper")._target = qrField;
}

async function refreshTemplates() {
  tplList = await api().ListTemplates();
  if (!currentTemplate()) curTemplate = "classic";
  const sel = $("#tpl-select");
  sel.textContent = "";
  for (const t of tplList.templates) sel.append(new Option(t.name + (t.builtin ? "" : " (mine)"), t.name, false, t.name === curTemplate));
  const bad = tplList.errors || [];
  $("#tpl-errors").hidden = !bad.length;
  $("#tpl-errors").textContent = bad.map(e => `${e.file}: ${e.error}`).join("\n");
  buildForm();
  document.dispatchEvent(new CustomEvent("templateschanged"));
}
$("#tpl-select").onchange = () => {
  rememberFields();
  curTemplate = $("#tpl-select").value;
  localStorage.setItem("template", curTemplate);
  buildForm();
  updateSingle();
};

// QR helper forms: build the text of a Wi-Fi, contact, mail or SMS code
const HELPERS = {
  wifi: [["ssid", "Network name (SSID)"], ["password", "Password"], ["security", "Security (WPA, WEP, nopass)", "WPA"], ["hidden", "Hidden network (true/false)", "false"]],
  vcard: [["name", "Full name"], ["org", "Organisation"], ["phone", "Phone"], ["email", "E-mail"], ["url", "Web site"]],
  mailto: [["to", "To"], ["subject", "Subject"], ["body", "Message", "", true]],
  sms: [["number", "Phone number"], ["message", "Message", "", true]],
};
function buildHelper() {
  const box = $("#qh-fields");
  box.textContent = "";
  for (const [key, label, def, multi] of HELPERS[$("#qh-kind").value]) {
    const l = document.createElement("label");
    l.textContent = label;
    const input = document.createElement(multi ? "textarea" : "input");
    if (multi) input.rows = 3; else input.type = "text";
    input.dataset.param = key;
    input.value = def || "";
    l.append(input);
    box.append(l);
  }
}
$("#qh-kind").onchange = buildHelper;
buildHelper();
$("#qh-insert").onclick = async () => {
  const params = {};
  $$("#qh-fields [data-param]").forEach(e => params[e.dataset.param] = e.value);
  try {
    const text = await api().QRPayload($("#qh-kind").value, params);
    const target = $("#qr-helper")._target;
    if (target) { target.value = text; rememberFields(); updateSingle(); }
  } catch (e) {
    await alertBox(errText(e));
  }
};

// ---- batch -------------------------------------------------------------------
$("#btn-load-csv").onclick = async () => {
  try {
    const text = await api().LoadCSV();
    if (text === "") return; // cancelled (an empty file also gives "")
    $("#batch-text").value = text;
    updateBatch();
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#btn-print-all").onclick = async () => {
  const text = $("#batch-text").value;
  const info = await api().PreviewBatch(text);
  if (!info.labels) { await alertBox("The batch is empty."); return; }
  if (await confirmBox(`Print ${info.prints} label(s)?`)) startPrint(() => api().PrintBatch(text));
};

// ---- history -----------------------------------------------------------------
function renderHistory() {
  const body = $("#history-table tbody");
  body.textContent = "";
  selected = new Set([...selected].filter(i => i < history.length));
  updateHistoryButtons();
  history.forEach((e, i) => {
    const tr = document.createElement("tr");
    tr.dataset.i = i;
    tr.classList.toggle("sel", selected.has(i));
    for (const v of [e.when, e.qr, e.caption, e.copies, e.ok ? "OK" : "Failed"]) {
      const td = document.createElement("td");
      td.textContent = v;
      td.title = String(v);
      tr.append(td);
    }
    body.append(tr);
  });
}
$("#history-table tbody").addEventListener("click", e => {
  const tr = e.target.closest("tr");
  if (!tr) return;
  const i = Number(tr.dataset.i);
  if (e.shiftKey && anchor >= 0) {
    if (!e.ctrlKey) selected.clear();
    for (let k = Math.min(anchor, i); k <= Math.max(anchor, i); k++) selected.add(k);
  } else if (e.ctrlKey) {
    selected.has(i) ? selected.delete(i) : selected.add(i);
    anchor = i;
  } else {
    selected = new Set([i]);
    anchor = i;
  }
  $$("#history-table tbody tr").forEach(r => r.classList.toggle("sel", selected.has(Number(r.dataset.i))));
  updateHistoryButtons();
});
$("#history-table tbody").addEventListener("dblclick", editSelected);

const selectedIndexes = () => [...selected].sort((a, b) => a - b);
$("#btn-reprint").onclick = () => {
  const idx = selectedIndexes();
  if (idx.length) startPrint(() => api().Reprint(idx));
};
function editSelected() {
  const idx = selectedIndexes();
  if (!idx.length) return;
  const e = history[idx[0]];
  if ((e.template || "").startsWith("drawing:")) { // a saved drawing: open it in the Draw tab
    selectTab("draw");
    openDrawingFile(e.template.slice("drawing:".length));
    return;
  }
  curTemplate = e.template || "classic";
  tplValues[curTemplate] = e.template ? { ...(e.fields || {}) } : { qr: e.qr, caption: e.caption };
  localStorage.setItem("template", curTemplate);
  $("#tpl-select").value = curTemplate;
  buildForm();
  selectTab("single");
  updateSingle();
}
$("#btn-edit").onclick = editSelected;

function updateHistoryButtons() {
  $("#btn-delete").disabled = busy || selected.size === 0;
  $("#btn-clear").disabled = busy || history.length === 0;
}
async function removeHistory(confirmText, call) {
  if (busy || !(await confirmBox(confirmText))) return;
  try {
    history = (await call()) || [];
    selected = new Set();
    anchor = -1;
    renderHistory();
    setStatus("History updated");
  } catch (e) {
    await alertBox(errText(e));
  }
}
function deleteSelected() {
  const idx = selectedIndexes();
  if (!idx.length) return;
  removeHistory(`Delete ${idx.length} history ${idx.length === 1 ? "entry" : "entries"}? This cannot be undone.`,
    () => api().DeleteHistory(idx));
}
$("#btn-delete").onclick = deleteSelected;
$("#btn-clear").onclick = () => {
  if (!history.length) return;
  removeHistory(`Delete all ${history.length} history ${history.length === 1 ? "entry" : "entries"}? This cannot be undone.`,
    () => api().ClearHistory());
};
$("#history-wrap").addEventListener("keydown", e => {
  if (e.key === "Delete" && !modalDone) { e.preventDefault(); deleteSelected(); }
});
$("#btn-export").onclick = async () => {
  try {
    const path = await api().ExportHistory();
    if (path) setStatus(`Exported history to ${path}`);
  } catch (e) {
    await alertBox(errText(e));
  }
};

// ---- settings ----------------------------------------------------------------
function fillSettings(s) {
  $$("input[name=connection]").forEach(r => r.checked = r.value === s.connection);
  for (const k of SETTING_KEYS) $("#s-" + k).value = String(s[k]);
  $("#s-fold_line").checked = !!s.fold_line;
}
function collectForm() {
  const f = { connection: ($("input[name=connection]:checked") || {}).value || "bluetooth" };
  for (const k of SETTING_KEYS) f[k] = $("#s-" + k).value;
  f.fold_line = $("#s-fold_line").checked;
  return f;
}
function settingsChanged(s) {
  settings = s;
  document.dispatchEvent(new CustomEvent("settingschanged"));
  fillSettings(s);
  updateLabelInfo();
  updateSingle();
  updateBatch();
  if (!$("#types").hidden) renderTypes();
}
$("#btn-save").onclick = async () => {
  try {
    settingsChanged(await api().SaveSettings(collectForm()));
    setStatus("Settings saved");
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#btn-cloud-push").onclick = async () => {
  try {
    settingsChanged(await api().SaveSettings(collectForm()));
    await api().CloudPushSettings();
    setStatus("Label settings sent to the server printer");
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#btn-test").onclick = () => startPrint(async () => {
  settingsChanged(await api().TestPrint(collectForm()));
});


// the density hint points to the gray calibration template
$("#btn-graycal").onclick = () => {
  if (!tplList.templates.some(t => t.name === "gray calibration")) return;
  rememberFields();
  curTemplate = "gray calibration";
  localStorage.setItem("template", curTemplate);
  $("#tpl-select").value = curTemplate;
  buildForm();
  selectTab("single");
  updateSingle();
};

// ---- label types -------------------------------------------------------------
function el(name, attrs, parent) {
  const e = document.createElementNS(SVGNS, name);
  for (const [k, v] of Object.entries(attrs || {})) if (v !== undefined) e.setAttribute(k, v);
  if (parent) parent.append(e);
  return e;
}

// Geometry of a cable label in mm: face A carries the tail strip; the body is first on the
// roll unless tail_first. Row 0 of the bitmap prints first and is drawn at the top.
function cableGeom(t, tailFirst, tailSide) {
  const fw = t.face_w_mm;
  const x0 = (t.width_mm - 2 * fw) / 2;
  const right = tailSide === "right";
  const xA = x0 + (right ? fw : 0), xB = x0 + (right ? 0 : fw);
  return {
    xA, xB, xFold: x0 + fw,
    yBody: tailFirst ? t.tail_mm : 0, yTail: tailFirst ? 0 : t.body_mm,
    tailX: xA + (fw - t.tail_w_mm) / 2,
  };
}

// The picture of a label type: the liner strip, the label at true proportions, the gap to
// its neighbours, the feed direction, and the mini render of the user's content on top.
function labelSVG(t, o) {
  const W = t.width_mm, H = t.height_mm;
  const gap = t.paper === "continuous" ? 0 : Math.max(t.gap_mm, 1.5);
  const stub = Math.min(6, H / 3);
  const pad = 3;
  const top = t.paper === "continuous" ? -2 : -(gap + stub);
  const bottom = t.paper === "continuous" ? H + 2 : H + gap + stub;
  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("viewBox", `${-pad} ${top} ${W + 2 * pad + 7} ${bottom - top}`);
  svg.setAttribute("preserveAspectRatio", "xMidYMid meet");
  el("rect", { x: -pad, y: top, width: W + 2 * pad, height: bottom - top, class: "liner" }, svg);
  const outline = (dy, cls) => {
    if (t.shape === "round") return el("circle", { cx: W / 2, cy: H / 2 + dy, r: W / 2, class: cls }, svg);
    const a = { x: 0, y: dy, width: W, height: H, class: cls };
    if (t.shape === "rounded") a.rx = t.corner_radius_mm;
    return el("rect", a, svg);
  };
  if (t.paper !== "continuous") {
    outline(-(H + gap), "stub");
    outline(H + gap, "stub");
  }
  if (t.paper === "black_mark") {
    el("rect", { x: -pad, y: H + gap / 2 - .7, width: 2, height: 1.4, class: "mark" }, svg);
    el("rect", { x: -pad, y: -gap / 2 - .7, width: 2, height: 1.4, class: "mark" }, svg);
  }
  if (t.shape === "cable_flag") {
    const g = cableGeom(t, o.tailFirst, o.tailSide);
    el("rect", { x: g.xA, y: g.yBody, width: t.face_w_mm, height: t.body_mm, class: "lab" }, svg);
    el("rect", { x: g.xB, y: g.yBody, width: t.face_w_mm, height: t.body_mm, class: "lab" }, svg);
    el("rect", { x: g.tailX, y: g.yTail, width: t.tail_w_mm, height: t.tail_mm, class: "tail" }, svg);
    if (o.image) el("image", { href: o.image, x: 0, y: 0, width: W, height: H, preserveAspectRatio: "none" }, svg);
    el("line", { x1: g.xFold, y1: g.yBody, x2: g.xFold, y2: g.yBody + t.body_mm, class: "fold" }, svg);
    const fs = Math.min(3, t.face_w_mm / 2);
    const tx = (x) => x + t.face_w_mm / 2;
    const lab = (txt, x, y) => { const e = el("text", { x: tx(x), y, "text-anchor": "middle", style: `font-size:${fs}px` }, svg); e.textContent = txt; };
    lab("A", g.xA, g.yBody - .6);
    lab("B", g.xB, g.yBody - .6);
    const tt = el("text", { x: g.tailX + t.tail_w_mm / 2, y: g.yTail + t.tail_mm / 2, "text-anchor": "middle", style: `font-size:${fs}px` }, svg);
    tt.textContent = "tail";
  } else {
    outline(0, "lab");
    if (o.image) {
      const bw = Math.min(48, W);
      el("image", { href: o.image, x: (W - bw) / 2, y: 0, width: bw, height: H, preserveAspectRatio: "none" }, svg);
    }
    if (t.shape === "continuous") {
      el("line", { x1: 0, y1: H, x2: W, y2: H, class: "fold" }, svg);
    }
  }
  // feed direction: the label leaves the printer upward
  const ax = W + pad + 3, ay = (top + bottom) / 2;
  el("path", { d: `M${ax} ${ay + 6} V${ay - 6} M${ax - 1.6} ${ay - 3.6} L${ax} ${ay - 6} L${ax + 1.6} ${ay - 3.6}`, class: "arrow" }, svg);
  const ft = el("text", { x: ax, y: ay + 10, "text-anchor": "middle", style: "font-size:2.6px" }, svg);
  ft.textContent = "feed";
  return svg;
}

const fmtMM = v => String(Math.round(v * 100) / 100);
function typeDims(t) {
  if (t.shape === "round") return `Ø${fmtMM(t.width_mm)} mm`;
  if (t.shape === "cable_flag") return `2 × ${fmtMM(t.face_w_mm)} × ${fmtMM(t.body_mm)} + ${fmtMM(t.tail_mm)} mm`;
  if (t.shape === "continuous") return `${fmtMM(t.width_mm)} mm × ${fmtMM(t.height_mm)} mm (continuous)`;
  return `${fmtMM(t.width_mm)} × ${fmtMM(t.height_mm)} mm`;
}
const currentType = () => typeList && typeList.types.find(t => t.id === typeList.current);

function updateLabelInfo() {
  if (!settings) return;
  const t = currentType();
  const name = t ? t.name : settings.label_type;
  const orient = settings.shape === "cable_flag" ? "sideways faces" : settings.orientation;
  const text = `${name} - ${t ? typeDims(t) : ""}, ${orient}`;
  $("#label-summary-single").textContent = text;
  $("#label-summary-settings").textContent = text;
  $("#label-desc").textContent = t ? t.description : "";
  const cable = settings.shape === "cable_flag";
  $$(".cable").forEach(e => e.classList.toggle("off", !cable));
  for (const k of ["label_w_mm", "label_h_mm"]) $("#s-" + k).disabled = cable;
}
async function refreshTypes() {
  typeList = await api().ListLabelTypes();
  updateLabelInfo();
}

// thumbnails: rendered by Go on demand (only for cards in view), cached by label type,
// orientation, cable layout and content
const thumbCache = new Map();
let thumbQueue = [], thumbBusy = false, thumbGen = 0;
function hashText(s) {
  let h = 5381;
  for (let i = 0; i < s.length; i++) h = ((h << 5) + h + s.charCodeAt(i)) | 0;
  return h;
}
function thumbKey(t) {
  const c = curTemplate + "\u0001" + JSON.stringify(collectFields()) + "\u0001" + (settings ? settings.caption_size : 0);
  return [t.id, typeList.orientation, t.width_mm, t.height_mm, t.corner_radius_mm, t.body_mm, t.face_w_mm, t.tail_mm,
    typeList.tail_first, typeList.tail_side, hashText(c)].join("|");
}
async function pumpThumbs() {
  if (thumbBusy) return;
  thumbBusy = true;
  while (thumbQueue.length) {
    const job = thumbQueue.shift();
    if (job.gen !== thumbGen) continue;
    if (!thumbCache.has(job.key)) {
      try {
        const url = await api().LabelTypeThumbnail(job.t.id, typeList.orientation, curTemplate, collectFields());
        thumbCache.set(job.key, { url });
      } catch (e) {
        thumbCache.set(job.key, { err: errText(e) });
      }
      if (thumbCache.size > 400) thumbCache.delete(thumbCache.keys().next().value);
    }
    if (job.gen === thumbGen) job.show(thumbCache.get(job.key));
    await new Promise(r => setTimeout(r)); // let the UI breathe between renders
  }
  thumbBusy = false;
}

function renderTypes() {
  if (!typeList) return;
  thumbGen++;
  thumbQueue = [];
  const gen = thumbGen;
  $$("#orient-seg button").forEach(b => b.classList.toggle("on", b.dataset.o === typeList.orientation));
  $("#tail-first").checked = !!typeList.tail_first;
  $$("input[name=tail-side]").forEach(r => r.checked = r.value === typeList.tail_side);
  const grid = $("#types-grid");
  grid.textContent = "";
  const observer = "IntersectionObserver" in window
    ? new IntersectionObserver(entries => entries.forEach(en => {
      if (en.isIntersecting) { observer.unobserve(en.target); en.target._load(); }
    }), { root: $("#types-scroll"), rootMargin: "200px" }) : null;
  for (const cat of typeList.categories) {
    const h = document.createElement("h3");
    h.textContent = cat;
    const cards = document.createElement("div");
    cards.className = "cards";
    grid.append(h, cards);
    for (const t of typeList.types.filter(x => x.category === cat)) {
      const card = document.createElement("button");
      card.type = "button";
      card.className = "card" + (t.id === typeList.current ? " cur" : "");
      card.title = t.description;
      const opts = { tailFirst: typeList.tail_first, tailSide: typeList.tail_side };
      const pic = document.createElement("div");
      pic.append(labelSVG(t, opts));
      pic.style.width = "100%";
      const nm = document.createElement("span"); nm.className = "nm"; nm.textContent = t.name;
      const dm = document.createElement("span"); dm.className = "dm"; dm.textContent = typeDims(t);
      const te = document.createElement("span"); te.className = "te";
      card.append(pic, nm, dm, te);
      card._load = () => {
        if (gen !== thumbGen) return;
        const key = thumbKey(t);
        const show = r => {
          te.textContent = r.err ? r.err.replace(/^QR content too long for this label size: /, "Does not fit: ").split(".")[0] + "." : "";
          pic.textContent = "";
          pic.append(labelSVG(t, { ...opts, image: r.url }));
        };
        thumbQueue.push({ gen, key, t, show });
        pumpThumbs();
      };
      card.onclick = () => pickType(t);
      cards.append(card);
      if (observer) observer.observe(card); else card._load();
    }
  }
}

async function pickType(t) {
  if (t.id === "custom") { showCustomForm(t); return; }
  try {
    settingsChanged(await api().SelectLabelType(t.id, typeList.orientation));
    await refreshTypes();
    closeTypes();
  } catch (e) {
    await alertBox(errText(e));
  }
}
function showCustomForm(t) {
  $("#c-shape").value = ["rect", "rounded", "round", "continuous"].includes(t.shape) ? t.shape : "rect";
  $("#c-width_mm").value = fmtMM(t.width_mm);
  $("#c-height_mm").value = fmtMM(t.height_mm);
  $("#c-gap_mm").value = fmtMM(t.gap_mm);
  $("#c-corner_radius_mm").value = fmtMM(t.corner_radius_mm || 0);
  $("#c-paper").value = t.paper;
  $("#custom-form").hidden = false;
  $("#c-width_mm").focus();
}
$("#c-apply").onclick = async () => {
  try {
    settingsChanged(await api().SaveCustomLabel({
      shape: $("#c-shape").value, width_mm: $("#c-width_mm").value, height_mm: $("#c-height_mm").value,
      gap_mm: $("#c-gap_mm").value, corner_radius_mm: $("#c-corner_radius_mm").value,
      paper: $("#c-paper").value, orientation: typeList.orientation,
    }));
    await refreshTypes();
    closeTypes();
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#c-shape").onchange = () => {
  const sh = $("#c-shape").value;
  if (sh === "continuous") $("#c-paper").value = "continuous";
  else if ($("#c-paper").value === "continuous") $("#c-paper").value = "gap";
};
$$("#orient-seg button").forEach(b => b.onclick = async () => {
  try {
    settingsChanged(await api().SetOrientation(b.dataset.o));
    await refreshTypes();
    renderTypes();
  } catch (e) {
    await alertBox(errText(e));
  }
});
async function cableLayoutChanged() {
  try {
    const side = ($("input[name=tail-side]:checked") || {}).value || "left";
    settingsChanged(await api().SetCableLayout($("#tail-first").checked, side));
    await refreshTypes();
    renderTypes();
  } catch (e) {
    await alertBox(errText(e));
  }
}
$("#tail-first").onchange = cableLayoutChanged;
$$("input[name=tail-side]").forEach(r => r.onchange = cableLayoutChanged);

async function openTypes() {
  try { await refreshTypes(); } catch (e) { await alertBox(errText(e)); return; }
  $("#custom-form").hidden = true;
  $("#types").hidden = false;
  renderTypes();
}
function closeTypes() {
  thumbGen++;
  $("#types").hidden = true;
}
$("#types-close").onclick = closeTypes;
$("#btn-types-single").onclick = openTypes;
$("#btn-types-settings").onclick = openTypes;
// re-draw the pictures when the content changes while the picker is open (it is modal, so
// this only matters for the next opening: the cache key includes the content)

// calibration label
$("#btn-cal").onclick = () => startPrint(async () => {
  settingsChanged(await api().SaveSettings(collectForm()));
  await api().PrintCalibration();
});
$("#btn-cal-prev").onclick = async () => {
  try {
    settingsChanged(await api().SaveSettings(collectForm()));
    const box = $("#prev-cal");
    box.hidden = false;
    showPreview(box, await api().PreviewCalibration());
  } catch (e) {
    await alertBox(errText(e));
  }
};

// ---- Bluetooth scanner -------------------------------------------------------
let scanRows = [], scanSel = -1, scanSeq = 0;

function selectScanRow(i) {
  scanSel = i;
  $$("#scan-table tbody tr").forEach(r => r.classList.toggle("sel", Number(r.dataset.i) === i));
}
function fillScan(rows) {
  scanRows = rows;
  const body = $("#scan-table tbody");
  body.textContent = "";
  rows.forEach((p, i) => {
    const tr = document.createElement("tr");
    tr.dataset.i = i;
    tr.classList.toggle("p1", p.looks_like_p1);
    for (const v of [p.name, p.mac, p.kind, p.com_port || "-", p.state]) {
      const td = document.createElement("td");
      td.textContent = v;
      tr.append(td);
    }
    tr.onclick = () => selectScanRow(i);
    tr.ondblclick = useScanned;
    body.append(tr);
  });
  if (rows.length) {
    selectScanRow(0);
    $("#scan-info").textContent = `${rows.length} device(s) found. Printer must be on and not connected to a phone.`;
  } else {
    selectScanRow(-1);
    $("#scan-info").textContent = "Nothing found. Turn the printer on, disconnect it from your phone, then Rescan.";
  }
}
async function scanNow() {
  const my = ++scanSeq;
  $("#scan-info").textContent = "Scanning Bluetooth devices (about 10 s)...";
  $("#scan-table tbody").textContent = "";
  scanRows = [];
  selectScanRow(-1);
  try {
    const rows = await api().Scan();
    if (my === scanSeq && !$("#scanner").hidden) fillScan(rows || []);
  } catch (e) {
    if (my === scanSeq) $("#scan-info").textContent = errText(e);
  }
}
function closeScanner() {
  scanSeq++; // ignore a scan still running
  $("#scanner").hidden = true;
}
async function useScanned() {
  const p = scanRows[scanSel];
  if (!p) return;
  try {
    settingsChanged(await api().SelectPrinter(collectForm(), p));
    setStatus(`Selected ${p.name} (${p.mac || p.com_port})`);
    closeScanner();
  } catch (e) {
    await alertBox(errText(e));
  }
}
$("#btn-scan").onclick = () => { $("#scanner").hidden = false; scanNow(); };
$("#scan-rescan").onclick = scanNow;
$("#scan-use").onclick = useScanned;
$("#scan-close").onclick = closeScanner;
$("#scan-pair").onclick = () => api().OpenBluetoothSettings().catch(e => alertBox(errText(e)));

// ---- startup -----------------------------------------------------------------
(async function init() {
  const st = await api().GetState();
  document.title = st.app_name;
  history = st.history || [];
  renderHistory();
  settings = st.settings;
  fillSettings(st.settings);
  try { await refreshTypes(); } catch (e) { setStatus(errText(e), true); }
  try { await refreshTemplates(); } catch (e) { setStatus(errText(e), true); }
  setBusy(st.printing);
  applyQueue(st.queue);
  setStatus("Ready");
  if (st.need_settings) selectTab("settings");
})();
