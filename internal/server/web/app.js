"use strict";
// Page to queue a label from a phone. Everything the server sends is put in the page with
// textContent, never as HTML.

const $ = id => document.getElementById(id);
const KEY = "p1token";
let token = localStorage.getItem(KEY) || "";
let templates = [];
let timer = null;

function say(text, isErr) {
  const m = $("msg");
  m.textContent = text || "";
  m.className = isErr ? "err" : "";
}

async function call(method, path, body) {
  const opt = { method, headers: { Authorization: "Bearer " + token } };
  if (body !== undefined) {
    opt.headers["Content-Type"] = "application/json";
    opt.body = JSON.stringify(body);
  }
  const r = await fetch(path, opt);
  if (r.status === 401) {
    logout();
    throw new Error("Jeton refusé.");
  }
  if (!r.ok) {
    let msg = "Erreur " + r.status;
    try { msg = (await r.json()).error || msg; } catch (e) { /* not JSON */ }
    throw new Error(msg);
  }
  return r;
}

function logout() {
  localStorage.removeItem(KEY);
  token = "";
  clearInterval(timer);
  $("app").hidden = true;
  $("logout").hidden = true;
  $("login").hidden = false;
}

async function start() {
  $("login").hidden = true;
  $("app").hidden = false;
  $("logout").hidden = false;
  try {
    const pr = await (await call("GET", "/printers")).json();
    const sel = $("printer");
    sel.replaceChildren(...pr.printers.map(p => new Option(p, p)));
    const last = localStorage.getItem("p1printer");
    if (last && pr.printers.includes(last)) sel.value = last;
    await loadTemplates();
    await refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 5000);
  } catch (e) {
    say(e.message, true);
  }
}

async function loadTemplates() {
  templates = (await (await call("GET", "/templates")).json()).templates;
  const sel = $("template");
  sel.replaceChildren(...templates.map(t => new Option(t.name, t.name)));
  const last = localStorage.getItem("p1template");
  if (last && templates.some(t => t.name === last)) sel.value = last;
  buildFields();
}

function buildFields() {
  const t = templates.find(x => x.name === $("template").value);
  const box = $("fields");
  box.replaceChildren();
  if (!t) return;
  for (const f of t.fields) {
    const lab = document.createElement("label");
    lab.append(f.label);
    const inp = document.createElement(f.multiline ? "textarea" : "input");
    inp.dataset.key = f.key;
    inp.autocomplete = "off";
    lab.append(inp);
    box.append(lab);
  }
  if (t.uses_counter) {
    const p = document.createElement("p");
    p.className = "hint";
    p.textContent = "Ce modèle numérote les étiquettes ({counter}).";
    box.append(p);
  }
}

function request() {
  const fields = {};
  for (const el of $("fields").querySelectorAll("[data-key]")) fields[el.dataset.key] = el.value;
  return {
    printer: $("printer").value,
    template: $("template").value,
    fields,
    copies: Math.max(1, Math.min(99, parseInt($("copies").value, 10) || 1)),
  };
}

async function preview() {
  say("");
  try {
    const r = await call("POST", "/preview", request());
    const url = URL.createObjectURL(await r.blob());
    const img = $("preview");
    if (img.src.startsWith("blob:")) URL.revokeObjectURL(img.src);
    img.src = url;
    $("preview-box").hidden = false;
  } catch (e) {
    $("preview-box").hidden = true;
    say(e.message, true);
  }
}

async function queue(ev) {
  ev.preventDefault();
  say("");
  try {
    const r = await (await call("POST", "/jobs", request())).json();
    say(r.ids.length === 1 ? "Étiquette en file." : r.ids.length + " étiquettes en file.");
    await refresh();
  } catch (e) {
    say(e.message, true);
  }
}

const STATUS = { pending: "en attente", sent: "envoyée", done: "imprimée", failed: "échec" };

async function refresh() {
  try {
    const jobs = (await (await call("GET", "/jobs?limit=30")).json()).jobs;
    const ul = $("jobs");
    ul.replaceChildren(...jobs.map(jobItem));
  } catch (e) {
    say(e.message, true);
  }
}

function jobItem(j) {
  const li = document.createElement("li");
  const top = document.createElement("div");
  top.className = "job-top";
  const left = document.createElement("span");
  left.textContent = "#" + j.id + " · " + j.printer;
  const st = document.createElement("span");
  st.className = "status " + j.status;
  st.textContent = STATUS[j.status] || j.status;
  top.append(left, st);
  const desc = document.createElement("div");
  desc.className = "job-desc";
  desc.textContent = j.description + (j.copies > 1 ? " ×" + j.copies : "");
  li.append(top, desc);
  if (j.error) {
    const e = document.createElement("div");
    e.className = "job-err";
    e.textContent = j.error + (j.printer_status.length ? " (" + j.printer_status.join(", ") + ")" : "");
    li.append(e);
  }
  const act = document.createElement("div");
  act.className = "job-actions";
  if (j.status === "done" || j.status === "failed") act.append(button("Réimprimer", () => action("POST", "/jobs/" + j.id + "/requeue")));
  if (j.status === "pending") act.append(button("Annuler", () => action("DELETE", "/jobs/" + j.id)));
  if (act.children.length) li.append(act);
  return li;
}

function button(text, fn) {
  const b = document.createElement("button");
  b.type = "button";
  b.textContent = text;
  b.onclick = fn;
  return b;
}

async function action(method, path) {
  say("");
  try {
    await call(method, path);
    await refresh();
  } catch (e) {
    say(e.message, true);
  }
}

$("login-form").onsubmit = ev => {
  ev.preventDefault();
  token = $("token").value.trim();
  $("token").value = "";
  if (!token) return;
  localStorage.setItem(KEY, token);
  start();
};
$("logout").onclick = logout;
$("template").onchange = () => { localStorage.setItem("p1template", $("template").value); buildFields(); };
$("printer").onchange = () => localStorage.setItem("p1printer", $("printer").value);
$("btn-preview").onclick = preview;
$("job-form").onsubmit = queue;
$("btn-refresh").onclick = refresh;

if (token) start(); else logout();
