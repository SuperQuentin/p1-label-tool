"use strict";
// The print queue panel. All queue logic lives in Go (internal/queue); this file shows the
// snapshots it sends (event "queue:changed") and forwards the buttons.

let queueSeq = -1;
let queueSnap = null;

const STATUS_TEXT = { pending: "Waiting", printing: "Printing", done: "Done", failed: "Failed", canceled: "Canceled" };

function applyQueue(s) {
  if (!s || s.seq < queueSeq) return; // an older snapshot that arrived late
  queueSeq = s.seq;
  queueSnap = s;
  renderQueue(s);
}

function renderQueue(s) {
  const items = s.items || [];
  const badge = $("#queue-badge");
  badge.hidden = !s.pending;
  badge.textContent = s.pending;
  setBusy(!!s.printing);

  const paused = s.paused;
  $("#q-pause").hidden = paused;
  $("#q-resume").hidden = !paused;
  $("#q-clear").disabled = !items.some(i => ["done", "canceled"].includes(i.status) || (i.status === "failed" && !paused));
  $("#q-info").textContent = items.length
    ? `${s.pending} waiting of ${items.length} label(s)${paused ? " - paused" : ""}`
    : "The queue is empty. Everything you print is listed here.";
  const err = $("#q-error");
  err.hidden = !s.pause_reason;
  err.textContent = s.pause_reason ? `Paused: ${s.pause_reason}. Fix the problem, then press Resume: printing continues with the label that failed.` : "";

  // banner on every tab when the queue stopped by itself
  const bar = $("#qbar");
  bar.hidden = !s.pause_reason;
  $("#qbar-text").textContent = s.pause_reason ? `Printing paused: ${s.pause_reason}` : "";

  const body = $("#queue-table tbody");
  body.textContent = "";
  items.forEach((it, i) => {
    const tr = document.createElement("tr");
    tr.className = "q-" + it.status;
    const cells = [i + 1, STATUS_TEXT[it.status] || it.status, it.label, it.copies,
      it.total ? `${it.done}/${it.total}` : "", it.added];
    cells.forEach((v, k) => {
      const td = document.createElement("td");
      td.textContent = v;
      if (k === 2) td.title = it.error ? `${it.label}\n${it.error}` : it.label;
      tr.append(td);
    });
    if (it.error) tr.children[1].title = it.error;
    const act = document.createElement("td");
    if (["pending", "printing", "failed"].includes(it.status)) {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = "Cancel";
      b.onclick = () => queueCall(() => api().QueueCancel(it.id));
      act.append(b);
    }
    tr.append(act);
    body.append(tr);
  });

  const cur = items.find(i => i.status === "printing");
  if (cur) setStatus(`Printing: ${cur.label}${cur.total ? ` (${cur.done}/${cur.total})` : ""}`);
  else if (s.pause_reason) setStatus(`Paused: ${s.pause_reason}`, true);
  else if (queueSnap && s.pending === 0 && items.length && lastPending > 0) setStatus("Print queue finished");
  lastPending = s.pending;
}
let lastPending = 0;

async function queueCall(fn) {
  try { await fn(); } catch (e) { await alertBox(errText(e)); }
}

window.runtime.EventsOn("queue:changed", applyQueue);
$("#q-pause").onclick = () => queueCall(() => api().QueuePause());
$("#q-resume").onclick = () => queueCall(() => api().QueueResume());
$("#q-clear").onclick = () => queueCall(() => api().QueueClearDone());
$("#qbar-resume").onclick = () => queueCall(() => api().QueueResume());
$("#qbar-show").onclick = () => selectTab("queue");
