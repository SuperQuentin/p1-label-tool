"use strict";
// Template editor. The label is rendered by Go (EditorPreview); this file only draws boxes
// over the picture, moves them, and edits the properties of the elements. What is valid is
// decided by Go too: its messages are shown next to the element they belong to.

const ed = {
  doc: null, builtin: false, isUser: false, origName: "", sel: -1,
  undo: [], redo: [], saved: "", lastKey: "", lastAt: 0,
  values: {}, fields: [], frame: null, boxes: [], problems: [], seq: 0, scale: 1.5, snap: true,
  drag: null, hasImage: false,
};

const ELEMENT_DEFAULTS = {
  text: { type: "text", x: 0, y: 0, w: "100%", h: "25%", text: "{text}", size: 40, shrink: true },
  qr: { type: "qr", x: 0, y: 0, w: "50%", h: "50%", data: "{data}" },
  barcode: { type: "barcode", x: 0, y: 0, w: "100%", h: "30%", data: "{code}", kind: "code128" },
  image: { type: "image", x: 0, y: 0, w: "50%", h: "30%", dither: "bayer" },
  line: { type: "line", x: 0, y: 0, w: "100%", h: 0, stroke: 2 },
  rect: { type: "rect", x: 0, y: 0, w: "50%", h: "30%", stroke: 2 },
};
const TYPE_NAMES = { text: "Text", qr: "QR code", barcode: "Barcode", image: "Image", line: "Line", rect: "Rectangle", classic: "Classic QR + caption" };

// ---- geometry: logical content area <-> physical bitmap (the numbers come from Go) -------
function physRect(fr, b) {
  const lx = fr.margin + b.x, ly = fr.margin + b.y;
  if (!fr.rot) return { x: fr.ox + lx + fr.shift, y: fr.oy + ly, w: b.w, h: b.h };
  return { x: fr.ox + fr.lh - (ly + b.h) + fr.shift, y: fr.oy + lx, w: b.h, h: b.w };
}
function contentToPhys(fr, cx, cy) {
  const lx = fr.margin + cx, ly = fr.margin + cy;
  return fr.rot ? [fr.ox + fr.lh - ly + fr.shift, fr.oy + lx] : [fr.ox + lx + fr.shift, fr.oy + ly];
}
function physToContent(fr, px, py) {
  const [lx, ly] = fr.rot ? [py - fr.oy, fr.lh - (px - fr.ox - fr.shift)] : [px - fr.ox - fr.shift, py - fr.oy];
  return [lx - fr.margin, ly - fr.margin];
}
function physDeltaToContent(fr, dx, dy) { return fr.rot ? [dy, -dx] : [dx, dy]; }

// ---- lengths: a number is mm, "50%" is a share of the content area --------------------
const dimUnit = v => (typeof v === "string" && v.trim().endsWith("%") ? "%" : "mm");
function dimNum(v) {
  if (v === undefined || v === null || v === "") return null;
  const n = parseFloat(String(v).replace("%", "").replace("mm", ""));
  return Number.isFinite(n) ? n : null;
}
function dimFromDots(cur, dots, total) {
  if (dimUnit(cur) === "%") return (Math.round(dots / total * 1000) / 10) + "%";
  return Math.round(dots / DOTS_PER_MM * 100) / 100;
}
function setBoxDots(el, b) {
  const fr = ed.frame;
  el.x = dimFromDots(el.x, b.x, fr.cw);
  el.y = dimFromDots(el.y, b.y, fr.ch);
  el.w = dimFromDots(el.w, b.w, fr.cw);
  el.h = dimFromDots(el.h, b.h, fr.ch);
}

// ---- state, undo ---------------------------------------------------------------------
const edSnap = () => JSON.stringify({ doc: ed.doc, sel: ed.sel });
const edDirty = () => !!ed.doc && JSON.stringify(ed.doc) !== ed.saved;
const curEl = () => (ed.doc && ed.sel >= 0 ? ed.doc.elements[ed.sel] : null);

// mutate() records an undo step (typing in one field, or one drag, is a single step)
function mutate(key, fn, rebuildProps = true) {
  const now = Date.now();
  const same = key && key === ed.lastKey && (key.startsWith("drag") || now - ed.lastAt < 700);
  if (!same) {
    ed.undo.push(edSnap());
    if (ed.undo.length > 50) ed.undo.shift();
  }
  ed.lastKey = key;
  ed.lastAt = now;
  ed.redo = [];
  fn();
  afterChange(rebuildProps);
}
function afterChange(rebuildProps = true) {
  buildList();
  if (rebuildProps) buildProps();
  syncMeta();
  updateEdButtons();
  previewSoon();
}
function restore(json) {
  const s = JSON.parse(json);
  ed.doc = s.doc;
  ed.sel = Math.min(s.sel, ed.doc.elements.length - 1);
  ed.lastKey = "";
  afterChange();
}
function edUndo() {
  if (!ed.undo.length) return;
  ed.redo.push(edSnap());
  restore(ed.undo.pop());
}
function edRedo() {
  if (!ed.redo.length) return;
  ed.undo.push(edSnap());
  restore(ed.redo.pop());
}
function updateEdButtons() {
  $("#ed-undo").disabled = !ed.undo.length;
  $("#ed-redo").disabled = !ed.redo.length;
  $("#ed-delete").disabled = !ed.isUser;
  const has = ed.sel >= 0;
  for (const id of ["ed-dup", "ed-up", "ed-down", "ed-del"]) $("#" + id).disabled = !has;
}
function syncMeta() {
  if (!ed.doc) return;
  if (document.activeElement !== $("#ed-name")) $("#ed-name").value = ed.doc.name;
  if (document.activeElement !== $("#ed-desc")) $("#ed-desc").value = ed.doc.description || "";
  for (const k of ["density", "speed"]) {
    const i = $("#ed-" + k);
    if (document.activeElement !== i) i.value = ed.doc[k] === undefined ? "" : ed.doc[k];
  }
}

// ---- opening, saving -----------------------------------------------------------------
async function discardOk() {
  return !edDirty() || (await confirmBox("The template has unsaved changes. Discard them?"));
}
function fillOpenList() {
  const sel = $("#ed-open");
  sel.textContent = "";
  sel.append(new Option(ed.doc && !ed.isUser ? (ed.builtin ? "(copy of a built-in)" : "(new template)") : "(choose a template...)", ""));
  for (const t of tplList.templates) {
    sel.append(new Option(t.builtin ? `${t.name} (built-in: opens a copy)` : t.name, t.name, false, ed.isUser && t.name === ed.origName));
  }
}
document.addEventListener("templateschanged", fillOpenList);
document.addEventListener("curveschanged", () => { if (ed.tunePanel && curEl() && curEl().type === "image") ed.tunePanel.refresh(); });

function loadDoc(d, isNew) {
  ed.doc = d.template;
  ed.doc.elements = ed.doc.elements || [];
  ed.builtin = !!d.builtin;
  ed.isUser = !isNew && !d.builtin;
  ed.origName = ed.isUser ? d.template.name : "";
  ed.sel = ed.doc.elements.length ? 0 : -1;
  ed.undo = [];
  ed.redo = [];
  ed.lastKey = "";
  ed.saved = isNew || d.builtin ? "" : JSON.stringify(ed.doc); // a new copy counts as unsaved
  fillOpenList();
  afterChange();
}
async function openTemplate(name) {
  if (!(await discardOk())) { fillOpenList(); return; }
  try {
    loadDoc(await api().OpenTemplateForEdit(name), name === "");
  } catch (e) {
    await alertBox(errText(e));
    fillOpenList();
  }
}
$("#ed-open").onchange = () => { const v = $("#ed-open").value; if (v) openTemplate(v); };
$("#ed-new").onclick = () => openTemplate("");

$("#ed-name").oninput = () => mutate("meta:name", () => { ed.doc.name = $("#ed-name").value; }, false);
$("#ed-desc").oninput = () => mutate("meta:desc", () => { ed.doc.description = $("#ed-desc").value; }, false);
// the heat of this label: empty = the density and speed of the printer settings
for (const k of ["density", "speed"]) {
  $("#ed-" + k).oninput = () => mutate("meta:" + k, () => {
    const v = $("#ed-" + k).value.trim();
    if (v === "" || !Number.isFinite(Number(v))) delete ed.doc[k]; else ed.doc[k] = Number(v);
  }, false);
}

async function saveTemplate() {
  if (!ed.doc) return;
  try {
    let r = await api().SaveTemplate(ed.doc, false);
    if (r.exists) {
      if (!(await confirmBox(`A template named "${ed.doc.name}" already exists. Replace it?`))) return;
      r = await api().SaveTemplate(ed.doc, true);
    }
    if (!r.ok) {
      ed.problems = r.problems || ed.problems;
      showProblems();
      await alertBox(r.error);
      return;
    }
    ed.saved = JSON.stringify(ed.doc);
    ed.isUser = true;
    ed.builtin = false;
    ed.origName = ed.doc.name;
    setStatus(`Template "${ed.doc.name}" saved (${r.file})`);
    await refreshTemplates();
    fillOpenList();
    updateEdButtons();
  } catch (e) {
    await alertBox(errText(e));
  }
}
$("#ed-save").onclick = saveTemplate;
$("#ed-delete").onclick = async () => {
  if (!ed.isUser) return;
  if (!(await confirmBox(`Delete the template "${ed.origName}"? This cannot be undone.`))) return;
  try {
    await api().DeleteTemplate(ed.origName);
    setStatus(`Template "${ed.origName}" deleted`);
    await refreshTemplates();
    loadDoc(await api().OpenTemplateForEdit(""), true);
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#ed-undo").onclick = edUndo;
$("#ed-redo").onclick = edRedo;

// ---- element list --------------------------------------------------------------------
function elementSummary(e) {
  const t = e.text || e.data || e.path || "";
  const s = String(t).replace(/\s+/g, " ");
  return `${TYPE_NAMES[e.type] || e.type}${s && e.type !== "image" ? ": " + (s.length > 24 ? s.slice(0, 24) + "..." : s) : ""}`;
}
function selectElement(i) {
  ed.sel = i;
  buildList();
  buildProps();
  layoutBoxes();
  updateEdButtons();
}
function buildList() {
  const list = $("#ed-list");
  list.textContent = "";
  if (!ed.doc) return;
  const bad = new Set(ed.problems.filter(p => p.element >= 0).map(p => p.element));
  ed.doc.elements.forEach((e, i) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "elitem" + (i === ed.sel ? " sel" : "") + (bad.has(i) ? " bad" : "");
    b.textContent = `${i + 1}. ${elementSummary(e)}${bad.has(i) ? "  (!)" : ""}`;
    b.onclick = () => selectElement(i);
    list.append(b);
  });
  if (!ed.doc.elements.length) list.textContent = "No elements yet. Add one above.";
}

$("#ed-add").onclick = () => {
  if (!ed.doc) return;
  const el = JSON.parse(JSON.stringify(ELEMENT_DEFAULTS[$("#ed-add-type").value]));
  mutate("", () => { ed.doc.elements.push(el); ed.sel = ed.doc.elements.length - 1; });
};
$("#ed-dup").onclick = duplicateElement;
function duplicateElement() {
  const e = curEl();
  if (!e) return;
  mutate("", () => {
    const c = JSON.parse(JSON.stringify(e));
    for (const k of ["x", "y"]) {
      const n = dimNum(c[k]) || 0;
      c[k] = dimUnit(c[k]) === "%" ? (n + 3) + "%" : n + 2;
    }
    ed.doc.elements.splice(ed.sel + 1, 0, c);
    ed.sel++;
  });
}
function deleteElement() {
  if (!curEl()) return;
  mutate("", () => {
    ed.doc.elements.splice(ed.sel, 1);
    ed.sel = Math.min(ed.sel, ed.doc.elements.length - 1);
  });
}
$("#ed-del").onclick = deleteElement;
function moveElement(d) {
  const i = ed.sel, j = i + d;
  if (i < 0 || j < 0 || j >= ed.doc.elements.length) return;
  mutate("", () => {
    const els = ed.doc.elements;
    [els[i], els[j]] = [els[j], els[i]];
    ed.sel = j;
  });
}
$("#ed-up").onclick = () => moveElement(-1);
$("#ed-down").onclick = () => moveElement(1);

// ---- properties panel ----------------------------------------------------------------
function propRow(label, ...inputs) {
  const l = document.createElement("label");
  l.className = "prop";
  const s = document.createElement("span");
  s.textContent = label;
  l.append(s, ...inputs);
  return l;
}
function setProp(e, key, value) {
  if (value === "" || value === null || value === undefined || value === false) delete e[key];
  else e[key] = value;
}
function pText(e, key, label, { multi = false, hint = "" } = {}) {
  const i = document.createElement(multi ? "textarea" : "input");
  if (multi) i.rows = 3; else i.type = "text";
  i.spellcheck = false;
  i.value = e[key] || "";
  if (hint) i.placeholder = hint;
  const idx = ed.sel;
  i.oninput = () => mutate(`p:${idx}:${key}`, () => setProp(e, key, i.value), false);
  return propRow(label, i);
}
function pNum(e, key, label, { min = 0, max = 100000, step = 1, hint = "" } = {}) {
  const i = document.createElement("input");
  i.type = "number"; i.min = min; i.max = max; i.step = step;
  i.value = e[key] === undefined ? "" : e[key];
  if (hint) i.placeholder = hint;
  const idx = ed.sel;
  i.oninput = () => mutate(`p:${idx}:${key}`, () => {
    const v = i.value.trim();
    if (v === "") delete e[key];
    else if (Number.isFinite(Number(v))) e[key] = Number(v);
  }, false);
  return propRow(label, i);
}
function pSel(e, key, label, options) {
  const s = document.createElement("select");
  for (const [v, t] of options) s.append(new Option(t, v));
  s.value = e[key] || "";
  const idx = ed.sel;
  s.onchange = () => mutate(`p:${idx}:${key}`, () => setProp(e, key, s.value), key === "payload");
  return propRow(label, s);
}
function pCheck(e, key, label) {
  const c = document.createElement("input");
  c.type = "checkbox";
  c.checked = !!e[key];
  const idx = ed.sel;
  c.onchange = () => mutate(`p:${idx}:${key}`, () => setProp(e, key, c.checked), false);
  const l = document.createElement("label");
  l.className = "check prop1";
  l.append(c, " " + label);
  return l;
}
function pDim(e, key, label, hint) {
  const n = document.createElement("input");
  n.type = "number"; n.step = "0.5"; n.min = 0;
  n.value = dimNum(e[key]) === null ? "" : dimNum(e[key]);
  n.placeholder = hint || "";
  const u = document.createElement("select");
  u.append(new Option("mm", "mm"), new Option("%", "%"));
  u.value = dimUnit(e[key]);
  const idx = ed.sel;
  const apply = () => mutate(`p:${idx}:${key}`, () => {
    const v = n.value.trim();
    if (v === "") { delete e[key]; return; }
    const x = Number(v);
    if (Number.isFinite(x)) e[key] = u.value === "%" ? x + "%" : x;
  }, false);
  n.oninput = apply;
  u.onchange = apply;
  const box = document.createElement("span");
  box.className = "dim";
  box.append(n, u);
  return propRow(label, box);
}

function pImage(e) {
  const frag = document.createDocumentFragment();
  const info = document.createElement("div");
  info.className = "hint";
  info.textContent = e.data ? `Embedded image (${Math.round(e.data.length * 3 / 4 / 1024)} KB)` : "No image yet: choose a file, draw one, or give a path.";
  const bar = document.createElement("div");
  bar.className = "buttons";
  const file = document.createElement("input");
  file.type = "file"; file.accept = "image/*"; file.hidden = true;
  file.onchange = () => {
    const f = file.files[0];
    if (!f) return;
    if (f.size > 4 << 20) { alertBox("The image is bigger than 4 MB. Use a smaller one."); return; }
    const r = new FileReader();
    r.onload = () => mutate("", () => { e.data = String(r.result); delete e.path; });
    r.readAsDataURL(f);
  };
  const choose = document.createElement("button");
  choose.type = "button"; choose.textContent = "Choose file...";
  choose.onclick = () => file.click();
  const draw = document.createElement("button");
  draw.type = "button"; draw.textContent = "Draw...";
  draw.onclick = () => drawForElement(ed.sel);
  const clear = document.createElement("button");
  clear.type = "button"; clear.textContent = "Clear";
  clear.onclick = () => mutate("", () => { delete e.data; });
  bar.append(choose, draw, clear, file);
  const idx = ed.sel;
  const method = (e.tune && e.tune.method) || e.dither || "bayer";
  const sel = document.createElement("select");
  for (const [v, t] of DITHER_OPTIONS) sel.append(new Option(t, v));
  sel.value = method;
  sel.onchange = () => mutate(`p:${idx}:dither`, () => {
    setProp(e, "dither", sel.value === "bayer" ? "" : sel.value);
    if (sel.value !== "threshold") delete e.level;
    if (e.tune) { delete e.tune.method; delete e.tune.level; if (!Object.keys(e.tune).length) delete e.tune; }
  }, true);
  frag.append(info, bar, pText(e, "path", "Path (instead)", { hint: "C:\\pictures\\logo.png" }),
    pSel(e, "fit", "Fit", [["", "contain"], ["cover", "cover"]]),
    propRow("Dithering", sel));
  if (method === "threshold") frag.append(pNum(e, "level", "Threshold level", { min: 1, max: 255 }));

  const ba = buildBeforeAfter();
  const det = document.createElement("details");
  det.open = true;
  const sum = document.createElement("summary");
  sum.textContent = "Tuning";
  const panel = buildTunePanel({
    get: () => e.tune,
    set: (t, why) => mutate(`tune:${idx}`, () => { if (t) e.tune = t; else delete e.tune; }, why === "preset"),
    getMethod: () => [(e.tune && e.tune.method) || e.dither || "bayer", e.level || 128],
    setMethod: (m, level) => {
      setProp(e, "dither", m === "bayer" ? "" : m);
      setProp(e, "level", m === "threshold" ? level : "");
      if (e.tune) delete e.tune.method;
    },
  });
  ed.tunePanel = panel;
  det.append(sum, panel.el, ba.el);
  frag.append(det);
  ed.beforeAfter = ba;
  imagePreviewSoon(idx);
  return frag;
}

// the picture of the selected image element alone, as gray and as dots (rendered by Go)
let edImgTimer = 0, edImgSeq = 0;
function imagePreviewSoon(idx) {
  clearTimeout(edImgTimer);
  edImgTimer = setTimeout(async () => {
    const e = ed.doc && ed.doc.elements[idx], b = ed.boxes[idx], ba = ed.beforeAfter;
    if (!e || e.type !== "image" || idx !== ed.sel || !ba || !(e.data || e.path) || !b || !b.w || !b.h) return;
    const my = ++edImgSeq;
    try {
      const r = await api().PreviewImageElement({ element: e, w: b.w, h: b.h });
      if (my !== edImgSeq) return;
      if (r.error) ba.show("", ""); else ba.show(r.before, r.after);
    } catch (err) { /* the main preview shows the problem */ }
  }, 250);
}

function pQR(e) {
  const frag = document.createDocumentFragment();
  const kinds = [["", "none: use the content below"], ...tplList.payloads.map(k => [k, k])];
  const sel = document.createElement("select");
  for (const [v, t] of kinds) sel.append(new Option(t, v));
  sel.value = e.payload ? e.payload.kind : "";
  sel.onchange = () => mutate("", () => {
    if (!sel.value) { delete e.payload; return; }
    e.payload = { kind: sel.value, params: {} };
    delete e.data;
  });
  if (!e.payload) frag.append(pText(e, "data", "Content", { multi: true, hint: "text, URL or {placeholder}" }));
  frag.append(propRow("Payload", sel));
  if (e.payload) {
    for (const [k, label] of (HELPERS[e.payload.kind] || []).map(h => [h[0], h[1]])) {
      const i = document.createElement("input");
      i.type = "text";
      i.value = e.payload.params[k] || "";
      i.oninput = () => mutate(`p:${ed.sel}:pl:${k}`, () => {
        if (i.value) e.payload.params[k] = i.value; else delete e.payload.params[k];
      }, false);
      frag.append(propRow(label, i));
    }
  }
  frag.append(pSel(e, "ecc", "Error correction", [["", "M (default)"], ["L", "L"], ["M", "M"], ["Q", "Q"], ["H", "H"]]));
  return frag;
}

function buildProps() {
  const box = $("#ed-props");
  box.textContent = "";
  const e = curEl();
  if (!e) {
    box.textContent = "Select an element to edit it.";
    return;
  }
  const head = document.createElement("strong");
  head.textContent = `${ed.sel + 1}. ${TYPE_NAMES[e.type] || e.type}`;
  box.append(head);
  if (e.type !== "classic") {
    box.append(pDim(e, "x", "X"), pDim(e, "y", "Y"));
    box.append(pDim(e, "w", e.type === "line" ? "Run (w)" : "Width", e.type === "line" ? "" : "to the edge"),
      pDim(e, "h", e.type === "line" ? "Rise (h)" : "Height", e.type === "line" ? "" : "to the edge"));
  }
  switch (e.type) {
    case "classic":
      box.append(pText(e, "data", "QR content", { multi: true }), pText(e, "text", "Caption"));
      break;
    case "qr":
      box.append(pQR(e));
      break;
    case "barcode":
      box.append(pText(e, "data", "Content", { hint: "text or {placeholder}" }),
        pSel(e, "kind", "Type", [["", "code128 (default)"], ["code128", "code128"], ["ean13", "ean13"]]),
        pNum(e, "size", "Text size", { min: 0, max: 600 }), pCheck(e, "hide_text", "hide the text under the bars"));
      break;
    case "text":
      box.append(pText(e, "text", "Text", { multi: true, hint: "text or {placeholder}" }),
        pNum(e, "size", "Size (dots)", { min: 0, max: 600, hint: "caption size" }),
        pSel(e, "align", "Align", [["", "left"], ["center", "center"], ["right", "right"]]),
        pSel(e, "valign", "Vertical", [["", "top"], ["middle", "middle"], ["bottom", "bottom"]]),
        pCheck(e, "bold", "bold"), pCheck(e, "wrap", "wrap at the box width"), pCheck(e, "shrink", "shrink to fit the box"),
        pNum(e, "max_lines", "Max lines", { min: 0, max: 100 }));
      break;
    case "image":
      box.append(pImage(e));
      break;
    case "line":
      box.append(pNum(e, "stroke", "Thickness (dots)", { min: 0, max: 200 }));
      break;
    case "rect":
      box.append(pNum(e, "stroke", "Border (dots)", { min: 0, max: 200 }), pCheck(e, "filled", "solid black"),
        pNum(e, "gray", "Gray fill (0 black - 255 white)", { min: 0, max: 255 }));
      break;
  }
  const probs = ed.problems.filter(p => p.element === ed.sel);
  const pe = document.createElement("div");
  pe.id = "ed-elproblems";
  pe.className = "hint err";
  pe.textContent = probs.map(p => p.message).join("\n");
  box.append(pe);
  const h = document.createElement("p");
  h.className = "hint";
  h.textContent = "Placeholders: {name} typed field, {csv:Column}, {date}, {time}, {counter:0001}. {{ and }} are literal braces.";
  box.append(h);
}

function showProblems() {
  const general = ed.problems.filter(p => p.element < 0).map(p => p.message);
  const g = $("#ed-general");
  g.hidden = !general.length;
  g.textContent = general.join("\n");
  const pe = $("#ed-elproblems");
  if (pe) pe.textContent = ed.problems.filter(p => p.element === ed.sel).map(p => p.message).join("\n");
  buildList();
}

function buildValues() {
  const box = $("#ed-values");
  box.textContent = "";
  if (!ed.fields.length) { box.textContent = "This template has no fields to fill."; return; }
  for (const f of ed.fields) {
    const i = document.createElement("input");
    i.type = "text";
    i.value = ed.values[f.key] || "";
    i.placeholder = f.sample;
    i.oninput = () => { ed.values[f.key] = i.value; previewSoon(); };
    box.append(propRow(f.label, i));
  }
}

// ---- the picture and the boxes over it -------------------------------------------------
let edPreviewTimer = 0;
function previewSoon() {
  clearTimeout(edPreviewTimer);
  edPreviewTimer = setTimeout(renderPreview, 150);
}
async function renderPreview() {
  if (!ed.doc) return;
  const my = ++ed.seq;
  let res;
  try {
    res = await api().EditorPreview(ed.doc, ed.values);
  } catch (e) {
    $("#ed-render-error").textContent = errText(e);
    return;
  }
  if (my !== ed.seq || ed.drag) return; // a newer request, or the user is dragging
  ed.frame = res.frame;
  ed.boxes = res.boxes || [];
  ed.problems = res.problems || [];
  const fieldsChanged = JSON.stringify(res.fields.map(f => f.key)) !== JSON.stringify(ed.fields.map(f => f.key));
  ed.fields = res.fields || [];
  if (fieldsChanged) buildValues();
  $("#ed-render-error").textContent = res.error || "";
  showProblems();
  buildStage(res);
  if (curEl() && curEl().type === "image") imagePreviewSoon(ed.sel);
}

function buildStage(res) {
  const stage = $("#ed-stage");
  const fr = ed.frame;
  if (!fr || !fr.pw) { stage.textContent = ""; return; }
  const sc = ed.scale;
  let wrap = stage.querySelector(".edwrap");
  if (!wrap) {
    wrap = document.createElement("div");
    wrap.className = "edwrap";
    stage.append(wrap);
  }
  let img = wrap.querySelector("img");
  if (!img) {
    img = document.createElement("img");
    img.alt = "";
    img.draggable = false;
    wrap.prepend(img);
  }
  if (res.image) { img.src = res.image; img.style.visibility = "visible"; }
  else if (!res.keep) img.style.visibility = "hidden";
  wrap.style.width = fr.pw * sc + "px";
  wrap.style.height = fr.ph * sc + "px";
  wrap.classList.toggle("snap", ed.snap);
  wrap.style.setProperty("--grid", DOTS_PER_MM * sc + "px");
  img.style.width = fr.pw * sc + "px";
  img.style.height = fr.ph * sc + "px";
  wrap.dataset.shape = res.shape || "";
  buildBoxes(wrap);
}

function buildBoxes(wrap) {
  wrap.querySelectorAll(".edbox").forEach(b => b.remove());
  if (!ed.doc) return;
  ed.doc.elements.forEach((e, i) => {
    if (e.type === "classic") return;
    const b = document.createElement("div");
    b.className = "edbox";
    b.dataset.i = i;
    b.title = elementSummary(e);
    wrap.append(b);
  });
  layoutBoxes();
}

const HANDLES = [[-1, -1], [0, -1], [1, -1], [-1, 0], [1, 0], [-1, 1], [0, 1], [1, 1]];
function layoutBoxes() {
  const wrap = $("#ed-stage .edwrap");
  if (!wrap || !ed.frame) return;
  const sc = ed.scale;
  wrap.querySelectorAll(".edbox").forEach(div => {
    const i = Number(div.dataset.i);
    const b = ed.boxes[i];
    if (!b) { div.hidden = true; return; }
    div.hidden = false;
    const r = physRect(ed.frame, b);
    div.style.left = r.x * sc + "px";
    div.style.top = r.y * sc + "px";
    div.style.width = Math.max(r.w * sc, 1) + "px";
    div.style.height = Math.max(r.h * sc, 1) + "px";
    div.classList.toggle("sel", i === ed.sel);
    div.querySelectorAll(".edhandle").forEach(h => h.remove());
    if (i === ed.sel) {
      for (const [fx, fy] of HANDLES) {
        const h = document.createElement("div");
        h.className = "edhandle";
        h.dataset.fx = fx; h.dataset.fy = fy;
        const [px, py] = contentToPhys(ed.frame, b.x + (fx + 1) / 2 * b.w, b.y + (fy + 1) / 2 * b.h);
        h.style.left = (px - r.x) * sc - 4 + "px";
        h.style.top = (py - r.y) * sc - 4 + "px";
        div.append(h);
      }
    }
  });
}

$("#ed-snap").onchange = () => {
  ed.snap = $("#ed-snap").checked;
  const wrap = $("#ed-stage .edwrap");
  if (wrap) wrap.classList.toggle("snap", ed.snap);
};
$("#ed-zoom").onchange = () => {
  ed.scale = Number($("#ed-zoom").value);
  const wrap = $("#ed-stage .edwrap");
  if (wrap && ed.frame) buildStage({ keep: true, shape: wrap.dataset.shape });
  renderPreview();
};

// ---- mouse: select, move, resize -------------------------------------------------------
function stagePoint(ev) {
  const wrap = $("#ed-stage .edwrap");
  const r = wrap.getBoundingClientRect();
  return [(ev.clientX - r.left) / ed.scale, (ev.clientY - r.top) / ed.scale];
}
const snapDots = v => (ed.snap ? Math.round(v / DOTS_PER_MM) * DOTS_PER_MM : Math.round(v));

$("#ed-stage").addEventListener("pointerdown", ev => {
  const box = ev.target.closest(".edbox");
  $("#ed-stage").focus();
  if (!box || ev.button !== 0) return;
  const i = Number(box.dataset.i);
  if (i !== ed.sel) selectElement(i);
  const h = ev.target.closest(".edhandle");
  const [px, py] = stagePoint(ev);
  ed.drag = {
    i, mode: h ? "resize" : "move", fx: h ? Number(h.dataset.fx) : 0, fy: h ? Number(h.dataset.fy) : 0,
    start: physToContent(ed.frame, px, py), box0: { ...ed.boxes[i] }, key: "drag" + Date.now(), moved: false,
  };
  $("#ed-stage").setPointerCapture(ev.pointerId);
  ev.preventDefault();
});
$("#ed-stage").addEventListener("pointermove", ev => {
  const d = ed.drag;
  if (!d) return;
  const [px, py] = stagePoint(ev);
  const [cx, cy] = physToContent(ed.frame, px, py);
  const dx = cx - d.start[0], dy = cy - d.start[1];
  const b0 = d.box0, fr = ed.frame;
  const min = doc_isLine(d.i) ? 0 : (ed.snap ? DOTS_PER_MM : 2);
  let nb = { ...b0 };
  if (d.mode === "move") {
    nb.x = Math.max(0, Math.min(fr.cw - b0.w, snapDots(b0.x + dx)));
    nb.y = Math.max(0, Math.min(fr.ch - b0.h, snapDots(b0.y + dy)));
  } else {
    if (d.fx === -1) { const x = Math.max(0, Math.min(b0.x + b0.w - min, snapDots(b0.x + dx))); nb.x = x; nb.w = b0.x + b0.w - x; }
    if (d.fx === 1) { nb.w = Math.max(min, Math.min(fr.cw - b0.x, snapDots(b0.x + b0.w + dx) - b0.x)); }
    if (d.fy === -1) { const y = Math.max(0, Math.min(b0.y + b0.h - min, snapDots(b0.y + dy))); nb.y = y; nb.h = b0.y + b0.h - y; }
    if (d.fy === 1) { nb.h = Math.max(min, Math.min(fr.ch - b0.y, snapDots(b0.y + b0.h + dy) - b0.y)); }
  }
  if (nb.x === ed.boxes[d.i].x && nb.y === ed.boxes[d.i].y && nb.w === ed.boxes[d.i].w && nb.h === ed.boxes[d.i].h) return;
  d.moved = true;
  ed.boxes[d.i] = nb;
  const e = ed.doc.elements[d.i];
  mutate(d.key, () => setBoxDots(e, nb), true);
  layoutBoxes();
});
const doc_isLine = i => ed.doc.elements[i] && ed.doc.elements[i].type === "line";
function endDrag() {
  if (!ed.drag) return;
  ed.drag = null;
  previewSoon();
}
$("#ed-stage").addEventListener("pointerup", endDrag);
$("#ed-stage").addEventListener("pointercancel", endDrag);

// ---- keyboard --------------------------------------------------------------------------
function inField(t) { return t && /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName); }
document.addEventListener("keydown", ev => {
  if (!$("#tab-editor").classList.contains("active") || modalDone || inField(ev.target) || !ed.doc) return;
  const k = ev.key;
  if ((ev.ctrlKey || ev.metaKey) && k.toLowerCase() === "z") { ev.preventDefault(); ev.shiftKey ? edRedo() : edUndo(); return; }
  if ((ev.ctrlKey || ev.metaKey) && k.toLowerCase() === "y") { ev.preventDefault(); edRedo(); return; }
  if ((ev.ctrlKey || ev.metaKey) && k.toLowerCase() === "d") { ev.preventDefault(); duplicateElement(); return; }
  if ((ev.ctrlKey || ev.metaKey) && k.toLowerCase() === "s") { ev.preventDefault(); saveTemplate(); return; }
  if (k === "Delete") { ev.preventDefault(); deleteElement(); return; }
  const arrow = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[k];
  if (!arrow || ed.sel < 0 || !ed.boxes[ed.sel] || !ed.frame) return;
  ev.preventDefault();
  const step = ev.shiftKey ? DOTS_PER_MM : DOTS_PER_MM / 2; // 0.5 mm, or 1 mm with Shift
  const [dx, dy] = physDeltaToContent(ed.frame, arrow[0] * step, arrow[1] * step);
  const b = { ...ed.boxes[ed.sel] };
  b.x = Math.max(0, Math.min(ed.frame.cw - b.w, b.x + dx));
  b.y = Math.max(0, Math.min(ed.frame.ch - b.h, b.y + dy));
  ed.boxes[ed.sel] = b;
  mutate(`drag:nudge${ed.sel}`, () => setBoxDots(curEl(), b));
  layoutBoxes();
});

// ---- called by the other tabs ------------------------------------------------------------
document.addEventListener("tabshown", async ev => {
  if (ev.detail !== "editor") return;
  if (!ed.doc) {
    try { loadDoc(await api().OpenTemplateForEdit(""), true); } catch (e) { await alertBox(errText(e)); }
  } else {
    renderPreview();
  }
});
document.addEventListener("settingschanged", () => { if (ed.doc) renderPreview(); });

// the Draw tab hands an image back
function editorBoxDots(i) { return ed.boxes[i]; }
function editorElement(i) { return ed.doc && ed.doc.elements[i]; }
function applyMethod(e, dither, level, tune) {
  setProp(e, "dither", dither === "bayer" ? "" : dither);
  setProp(e, "level", dither === "threshold" ? level : "");
  if (tune && Object.keys(tune).length) { e.tune = JSON.parse(JSON.stringify(tune)); delete e.tune.method; delete e.tune.level; } else delete e.tune;
  if (e.tune && !Object.keys(e.tune).length) delete e.tune;
}
function editorSetImage(i, data, dither, level, tune) {
  mutate("", () => {
    const e = ed.doc.elements[i];
    e.data = data;
    delete e.path;
    applyMethod(e, dither, level, tune);
    ed.sel = i;
  });
}
async function editorInsertImage(data, dither, level, tune) {
  if (!ed.doc) loadDoc(await api().OpenTemplateForEdit(""), true);
  mutate("", () => {
    const e = { type: "image", x: 0, y: 0, w: "100%", h: "100%", data };
    applyMethod(e, dither, level, tune);
    ed.doc.elements.push(e);
    ed.sel = ed.doc.elements.length - 1;
  });
}
