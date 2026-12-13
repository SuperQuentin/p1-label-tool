"use strict";
// Printer tone curves: print a ramp of 16 gray patches, say which ideal gray each printed
// patch looks like, and Go turns the answers into a correction table (a monotonic curve).

const CV_PATCHES = 16;
const cvGray = i => 255 - 17 * i; // gray of patch i: 0 white .. 15 black
const cv = { ratings: Array.from({ length: CV_PATCHES }, (_, i) => i), seq: 0, built: false };

function cvTune() { return { method: $("#cv-method").value }; }

// the plot of a table (256 entries): an SVG polyline over a frame, with the identity dashed
function curvePlot(lut, size = 200) {
  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("viewBox", `0 0 ${size} ${size}`);
  svg.setAttribute("width", size); svg.setAttribute("height", size);
  svg.classList.add("curveplot");
  const mk = (tag, attrs) => {
    const e = document.createElementNS(SVGNS, tag);
    for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v);
    svg.append(e);
    return e;
  };
  mk("rect", { x: 0.5, y: 0.5, width: size - 1, height: size - 1, fill: "#fff", stroke: "#999" });
  for (const q of [0.25, 0.5, 0.75]) {
    mk("line", { x1: q * size, y1: 0, x2: q * size, y2: size, stroke: "#e4e4e4" });
    mk("line", { x1: 0, y1: q * size, x2: size, y2: q * size, stroke: "#e4e4e4" });
  }
  mk("line", { x1: 0, y1: size, x2: size, y2: 0, stroke: "#999", "stroke-dasharray": "4 3" });
  if (lut && lut.length === 256) {
    const pts = lut.map((v, x) => `${(x / 255 * size).toFixed(1)},${((255 - v) / 255 * size).toFixed(1)}`).join(" ");
    mk("polyline", { points: pts, fill: "none", stroke: "#0067c0", "stroke-width": 2 });
  }
  return svg;
}

function buildRatingRows() {
  const box = $("#cv-rows");
  box.textContent = "";
  const head = document.createElement("div");
  head.className = "cvhead";
  head.innerHTML = "<span>Patch</span><span>Ideal</span><span>It looks like (0-15)</span><span></span>";
  box.append(head);
  for (let i = 0; i < CV_PATCHES; i++) {
    const r = document.createElement("div");
    r.className = "cvrowp";
    const num = document.createElement("span");
    num.className = "cvnum";
    num.textContent = i;
    const ideal = document.createElement("span");
    ideal.className = "cvsw";
    ideal.style.background = `rgb(${cvGray(i)},${cvGray(i)},${cvGray(i)})`;
    ideal.title = `Patch ${i} as it should look (gray ${cvGray(i)})`;
    const sel = document.createElement("select");
    for (let j = 0; j < CV_PATCHES; j++) sel.append(new Option(String(j), String(j)));
    sel.value = String(cv.ratings[i]);
    const seen = document.createElement("span");
    seen.className = "cvsw";
    const paint = () => { const g = cvGray(cv.ratings[i]); seen.style.background = `rgb(${g},${g},${g})`; seen.title = `Looks like the ideal patch ${cv.ratings[i]}`; };
    paint();
    sel.onchange = () => { cv.ratings[i] = Number(sel.value); paint(); updatePlot(); };
    r.append(num, ideal, sel, seen);
    box.append(r);
  }
}

async function updatePlot() {
  const my = ++cv.seq;
  const plot = $("#cv-plot");
  try {
    const lut = await api().ToneCurveFromRatings(cv.ratings);
    if (my !== cv.seq) return;
    plot.textContent = "";
    plot.append(curvePlot(lut));
    plot.dataset.error = "";
  } catch (e) {
    if (my !== cv.seq) return;
    plot.textContent = errText(e);
    plot.dataset.error = "1";
  }
}

function renderCurveList() {
  const box = $("#cv-list");
  box.textContent = "";
  if (!toneCurves.length) { box.textContent = "No curve yet."; return; }
  for (const c of toneCurves) {
    const r = document.createElement("div");
    r.className = "cvitem";
    const info = document.createElement("div");
    const n = document.createElement("strong");
    n.textContent = c.name;
    const m = document.createElement("div");
    m.className = "hint";
    m.textContent = `density ${c.density}, speed ${c.speed}, ${c.method}, ${c.paper || "?"} paper, ${c.created}`;
    info.append(n, m);
    const del = document.createElement("button");
    del.type = "button"; del.textContent = "Delete";
    del.onclick = async () => {
      if (!(await confirmBox(`Delete the tone curve "${c.name}"? Pictures that use it will not print until you choose another.`))) return;
      try { await api().DeleteToneCurve(c.name); await refreshToneCurves(); } catch (e) { await alertBox(errText(e)); }
    };
    r.append(curvePlot(c.lut, 64), info, del);
    box.append(r);
  }
}
document.addEventListener("curveschanged", () => { if (!$("#curves").hidden) renderCurveList(); });

async function openCurves() {
  if (!cv.built) {
    for (const [v, t] of DITHER_OPTIONS) $("#cv-method").append(new Option(t, v));
    $("#cv-method").value = localStorage.getItem("cvMethod") || "bayer";
    cv.built = true;
  }
  const s = settings || {};
  $("#cv-heat").textContent = `Printed with density ${s.density}, speed ${s.speed} (Settings tab); the curve is tagged with them.`;
  buildRatingRows();
  renderCurveList();
  updatePlot();
  $("#curves").hidden = false;
  await refreshToneCurves();
}
function closeCurves() { $("#curves").hidden = true; }
$("#btn-curves").onclick = openCurves;
$("#cv-close").onclick = closeCurves;
$("#cv-method").onchange = () => localStorage.setItem("cvMethod", $("#cv-method").value);
$("#cv-reset").onclick = () => { cv.ratings = Array.from({ length: CV_PATCHES }, (_, i) => i); buildRatingRows(); updatePlot(); };

$("#cv-preview").onclick = async () => {
  try {
    const box = $("#cv-ramp");
    box.hidden = false;
    showPreview(box, await api().PreviewToneRamp(cvTune()));
  } catch (e) { await alertBox(errText(e)); }
};
$("#cv-print").onclick = () => startPrint(() => api().PrintToneRamp(cvTune()));

$("#cv-save").onclick = async () => {
  const name = $("#cv-name").value.trim();
  try {
    let r = await api().SaveToneCurve(name, cv.ratings, cvTune(), false);
    if (r.exists) {
      if (!(await confirmBox(`A curve named "${name}" already exists. Replace it?`))) return;
      r = await api().SaveToneCurve(name, cv.ratings, cvTune(), true);
    }
    if (!r.ok) { await alertBox(r.error); return; }
    setStatus(`Tone curve "${name}" saved`);
    await refreshToneCurves();
  } catch (e) { await alertBox(errText(e)); }
};
refreshToneCurves();
