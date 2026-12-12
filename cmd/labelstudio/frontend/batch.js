"use strict";
// Batch with a template: a CSV file with a header row, each placeholder of the template
// mapped to a column, one label per row. Parsing, mapping and rendering are done in Go;
// the classic template keeps the old text box (content ; caption ; copies).

const bt = { loaded: false, plan: null, mapping: {}, copies: "", row: 0, rows: 0 };
let btSeq = 0;

function batchTemplateName() { return $("#batch-tpl").value || "classic"; }

function fillBatchTemplates() {
  const sel = $("#batch-tpl");
  const cur = sel.value || localStorage.getItem("batchTemplate") || "classic";
  sel.textContent = "";
  for (const t of tplList.templates) {
    const name = t.name === "classic" ? "classic (list: content ; caption ; copies)" : t.name + (t.builtin ? "" : " (mine)");
    sel.append(new Option(name, t.name, false, t.name === cur));
  }
  if (!sel.value) sel.value = "classic";
  applyBatchMode();
}
document.addEventListener("templateschanged", fillBatchTemplates);
$("#batch-tpl").onchange = () => {
  localStorage.setItem("batchTemplate", batchTemplateName());
  applyBatchMode();
};

function applyBatchMode() {
  const classic = batchTemplateName() === "classic";
  $("#batch-classic").hidden = !classic;
  $("#batch-mapped").hidden = classic;
  $("#batch-tpl-hint").textContent = classic ? "" : "Placeholders such as {csv:Name} are filled from CSV columns.";
  if (classic) { updateBatch(); return; }
  loadPlan();
}

async function loadPlan() {
  const my = ++btSeq;
  const body = $("#map-table tbody");
  body.textContent = "";
  bt.plan = null;
  try {
    const plan = await api().BatchPlanFor(batchTemplateName());
    if (my !== btSeq) return;
    bt.plan = plan;
  } catch (e) {
    $("#map-error").textContent = errText(e);
    return;
  }
  // columns found by name; what the user chose before stays when it still exists
  const mapping = { ...bt.plan.auto };
  for (const f of bt.plan.fields) if (bt.mapping[f.key] && bt.plan.header.includes(bt.mapping[f.key])) mapping[f.key] = bt.mapping[f.key];
  bt.mapping = mapping;
  buildMapping();
  refreshRow();
}

function columnSelect(value, none) {
  const sel = document.createElement("select");
  sel.append(new Option(none, ""));
  for (const h of bt.plan.header) sel.append(new Option(h, h, false, h === value));
  sel.value = value || "";
  return sel;
}

function buildMapping() {
  const body = $("#map-table tbody");
  body.textContent = "";
  $("#btn-print-rows").disabled = !bt.loaded;
  for (const f of bt.plan.fields) {
    const tr = document.createElement("tr");
    const th = document.createElement("td");
    th.textContent = f.kind === "csv" ? `{csv:${f.name}}` : `{${f.name}}`;
    th.title = f.label;
    const td = document.createElement("td");
    const sel = columnSelect(bt.mapping[f.key], f.kind === "csv" ? "(choose a column)" : "(leave empty)");
    sel.onchange = () => { bt.mapping[f.key] = sel.value; refreshRow(); };
    td.append(sel);
    tr.append(th, td);
    body.append(tr);
  }
  if (!bt.plan.fields.length) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 2;
    td.textContent = "This template has no placeholders to fill.";
    tr.append(td);
    body.append(tr);
  }
  const copies = columnSelect(bt.copies && bt.plan.header.includes(bt.copies) ? bt.copies
    : (bt.plan.header.find(h => /^(copies|qty|quantity)$/i.test(h.trim())) || ""), "(1 copy each)");
  const old = $("#map-copies");
  copies.id = "map-copies";
  copies.onchange = () => { bt.copies = copies.value; refreshRow(); };
  bt.copies = copies.value;
  old.replaceWith(copies);
}

async function refreshRow() {
  const box = $("#prev-row");
  $("#map-error").textContent = "";
  if (!bt.loaded || !bt.plan) { box.textContent = box.dataset.empty; return; }
  const my = ++btSeq;
  const res = await api().PreviewBatchRow(batchTemplateName(), bt.mapping, bt.copies, bt.row);
  if (my !== btSeq) return;
  bt.rows = res.rows;
  $("#row-of").textContent = `of ${res.rows}` + (res.copies > 1 ? ` - ${res.copies} copies` : "");
  $("#row-n").value = bt.row + 1;
  if (res.error) {
    $("#map-error").textContent = res.error;
    box.textContent = box.dataset.empty;
    return;
  }
  showPreview(box, res);
}

function gotoRow(n) {
  if (!bt.rows) return;
  bt.row = Math.max(0, Math.min(bt.rows - 1, n));
  refreshRow();
}
$("#row-prev").onclick = () => gotoRow(bt.row - 1);
$("#row-next").onclick = () => gotoRow(bt.row + 1);
$("#row-n").onchange = () => gotoRow((parseInt($("#row-n").value, 10) || 1) - 1);

$("#btn-load-table").onclick = async () => {
  try {
    const info = await api().LoadBatchTable();
    if (!info.loaded) return; // cancelled
    bt.loaded = true;
    bt.row = 0;
    bt.rows = info.rows;
    $("#table-info").textContent = `${info.rows} row(s); columns: ${info.header.join(", ")}`;
    await loadPlan();
  } catch (e) {
    await alertBox(errText(e));
  }
};

$("#btn-print-rows").onclick = async () => {
  if (!bt.loaded || !bt.rows) { await alertBox("Load a CSV file first."); return; }
  if (!(await confirmBox(`Add ${bt.rows} row(s) to the print queue?`))) return;
  startPrint(async () => {
    const n = await api().PrintBatchTable(batchTemplateName(), bt.mapping, bt.copies);
    setStatus(`${n} label(s) added to the print queue`);
  });
};
