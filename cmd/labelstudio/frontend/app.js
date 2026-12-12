"use strict";
// UI glue only: every action calls a method of the Go App (window.go.main.App.*).
// Rendering, parsing, printing and settings rules all live in Go.

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const api = () => window.go.main.App;
const errText = e => String((e && e.message) || e);

const APP_NAME = "P1 Label Studio";
const DOTS_PER_MM = 8; // 203 dpi, for showing the preview at its real size
const SETTING_KEYS = ["mac", "channel", "com_port", "label_w_mm", "label_h_mm", "gap_mm",
  "paper", "density", "speed", "caption_size"];

let history = [];
let selected = new Set(); // selected history rows (indexes)
let anchor = -1;
let busy = false;
let zoom = Number(localStorage.getItem("zoom")) || 1;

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
    else if (!$("#scanner").hidden) closeScanner();
  }
});

// ---- tabs --------------------------------------------------------------------
function selectTab(name) {
  $$("#tabs button").forEach(b => b.classList.toggle("active", b.dataset.tab === name));
  $$(".tab").forEach(t => t.classList.toggle("active", t.id === "tab-" + name));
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
  img.style.width = (res.w / DOTS_PER_MM * zoom) + "mm";
  img.style.height = (res.h / DOTS_PER_MM * zoom) + "mm";
  const meta = document.createElement("div");
  meta.className = "meta";
  meta.append(`${res.w / DOTS_PER_MM} x ${res.h / DOTS_PER_MM} mm (${res.w} x ${res.h} dots) - `);
  const sel = document.createElement("select");
  for (const z of [1, 2, 3]) {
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
  box.append(img, meta);
}

let seq = { single: 0, batch: 0 };
async function updateSingle() {
  const my = ++seq.single;
  const res = await api().Preview($("#qr-text").value, $("#caption").value);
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
$("#qr-text").oninput = updateSingleSoon;
$("#caption").oninput = updateSingleSoon;
$("#batch-text").oninput = updateBatchSoon;

// ---- printing ----------------------------------------------------------------
function setBusy(b) {
  busy = b;
  $$(".needs-idle").forEach(el => el.disabled = b);
  updateHistoryButtons();
}

// call() starts a print in Go; progress and the result then arrive as events.
async function startPrint(call) {
  if (busy) return;
  const before = $("#status").textContent;
  setBusy(true);
  setStatus("Connecting...");
  try {
    await call();
  } catch (e) {
    setBusy(false);
    setStatus(before);
    await alertBox(errText(e));
  }
}

window.runtime.EventsOn("print:progress", ev => setStatus(`Printing ${ev.done}/${ev.total}...`));
window.runtime.EventsOn("print:done", ev => {
  // new entries are added at the top: keep the same rows selected
  selected = new Set([...selected].map(i => i + (ev.count || 0)));
  history = ev.history || [];
  renderHistory();
  setBusy(false);
  if (ev.ok) {
    setStatus(`Printed ${ev.count} label(s)`);
  } else {
    setStatus("Print failed", true);
    alertBox(ev.error);
  }
});

$("#btn-print").onclick = async () => {
  const qr = $("#qr-text").value.trim();
  if (!qr) { await alertBox("Enter the QR content first."); return; }
  const n = Math.max(1, parseInt($("#copies").value, 10) || 1);
  startPrint(() => api().Print([{ qr, caption: $("#caption").value.trim(), copies: n }]));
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
  $("#qr-text").value = e.qr;
  $("#caption").value = e.caption;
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
}
function collectForm() {
  const f = { connection: ($("input[name=connection]:checked") || {}).value || "bluetooth" };
  for (const k of SETTING_KEYS) f[k] = $("#s-" + k).value;
  return f;
}
function settingsChanged(s) {
  fillSettings(s);
  updateSingle();
  updateBatch();
}
$("#btn-save").onclick = async () => {
  try {
    settingsChanged(await api().SaveSettings(collectForm()));
    setStatus("Settings saved");
  } catch (e) {
    await alertBox(errText(e));
  }
};
$("#btn-test").onclick = () => startPrint(async () => {
  settingsChanged(await api().TestPrint(collectForm()));
});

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
    setStatus(`Selected ${p.name} (${p.mac})`);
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
  fillSettings(st.settings);
  setBusy(st.printing);
  setStatus("Ready");
  if (st.need_settings) selectTab("settings");
})();
