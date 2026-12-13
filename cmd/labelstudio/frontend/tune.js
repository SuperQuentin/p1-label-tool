"use strict";
// The "Tuning" panel of pictures, shared by the Draw tab and the image elements of the
// template editor. The printer only prints dots, so a picture is tuned in the gray -> dots
// conversion: adjustments, a printer tone curve, the dithering method and a cleanup of the
// dots. The panel only edits a tune object (the ImageTune of Go: keys that are at their
// default are left out); what it prints like is computed by Go and shown by the caller.

const DITHER_OPTIONS = [
  ["bayer", "ordered 8x8 (bayer)"], ["bayer4", "ordered 4x4"], ["floyd", "Floyd-Steinberg"], ["atkinson", "Atkinson"],
  ["stucki", "Stucki"], ["jarvis", "Jarvis"], ["sierra", "Sierra"], ["sierra_lite", "Sierra lite"],
  ["halftone", "halftone (clustered dots)"], ["bluenoise", "blue noise"], ["threshold", "threshold"],
];
const DIFFUSION = ["floyd", "atkinson", "stucki", "jarvis", "sierra", "sierra_lite"];

// each preset: the method (and threshold level) and the tune
const TUNE_PRESETS = {
  Photo: { method: "atkinson", tune: { auto_levels: true, contrast: 15, sharpen: 1, serpentine: true, min_dot: "grow" } },
  Logo: { method: "threshold", level: 128, tune: { remove_background: true, background_level: 200 } },
  Drawing: { method: "bayer", tune: null },
  Soft: { method: "bluenoise", tune: { gamma: 1.2 } },
};

let toneCurves = []; // saved printer tone curves (from Go)
async function refreshToneCurves() {
  try { toneCurves = (await api().ListToneCurves()) || []; } catch (e) { toneCurves = []; }
  document.dispatchEvent(new CustomEvent("curveschanged"));
}

function tuneIsEmpty(t) { return !t || Object.keys(t).length === 0; }

// buildTunePanel makes the panel. opts:
//   get()                  the tune now (object or null/undefined)
//   set(tune|null, why)    a change (why: "edit" or "preset"; null = no tuning)
//   getMethod()            the dithering method and threshold level now: [method, level]
//   setMethod(method, level)  a preset chooses the method
// It returns { el, refresh } : refresh() rebuilds the panel (the method or the curves changed).
function buildTunePanel(opts) {
  const el = document.createElement("div");
  el.className = "tunepanel props";

  function build() {
    el.textContent = "";
    const tune = JSON.parse(JSON.stringify(opts.get() || {}));
    const [method] = opts.getMethod();

    const commit = (why = "edit") => {
      for (const k of Object.keys(tune)) if (tune[k] === undefined || tune[k] === null || tune[k] === false || tune[k] === "") delete tune[k];
      opts.set(tuneIsEmpty(tune) ? null : tune, why);
    };
    const row = (label, ...inputs) => {
      const l = document.createElement("label");
      l.className = "prop";
      const s = document.createElement("span");
      s.textContent = label;
      l.append(s, ...inputs);
      el.append(l);
      return l;
    };
    // a slider with its value shown; the default value leaves the key out
    const slider = (key, label, min, max, step, def, title) => {
      const r = document.createElement("input");
      r.type = "range"; r.min = min; r.max = max; r.step = step;
      r.value = tune[key] === undefined ? def : tune[key];
      const n = document.createElement("span");
      n.className = "sval";
      n.textContent = r.value;
      r.oninput = () => {
        n.textContent = r.value;
        const v = Number(r.value);
        if (v === def) delete tune[key]; else tune[key] = v;
        commit();
      };
      const box = document.createElement("span");
      box.className = "sliderbox";
      box.append(r, n);
      const l = row(label, box);
      if (title) l.title = title;
    };
    const check = (key, label, title) => {
      const c = document.createElement("input");
      c.type = "checkbox";
      c.checked = !!tune[key];
      c.onchange = () => { if (c.checked) tune[key] = true; else delete tune[key]; commit(); if (key === "remove_background") build(); };
      const l = document.createElement("label");
      l.className = "check prop1";
      l.append(c, " " + label);
      if (title) l.title = title;
      el.append(l);
    };
    const select = (label, options, value, onchange) => {
      const s = document.createElement("select");
      for (const [v, t] of options) s.append(new Option(t, v));
      s.value = value;
      s.onchange = () => onchange(s.value);
      row(label, s);
      return s;
    };
    const head = text => { const h = document.createElement("div"); h.className = "tunehead"; h.textContent = text; el.append(h); };

    // presets and reset
    const bar = document.createElement("div");
    bar.className = "buttons presets";
    for (const [name, p] of Object.entries(TUNE_PRESETS)) {
      const b = document.createElement("button");
      b.type = "button"; b.textContent = name;
      b.title = `Preset "${name}": ${p.method}${p.tune ? ", " + Object.keys(p.tune).join(", ") : ", no adjustments"}`;
      b.onclick = () => {
        opts.setMethod(p.method, p.level || 0);
        opts.set(p.tune ? JSON.parse(JSON.stringify(p.tune)) : null, "preset");
        build();
      };
      bar.append(b);
    }
    const reset = document.createElement("button");
    reset.type = "button"; reset.textContent = "Reset";
    reset.title = "Remove all the tuning (the dithering method stays)";
    reset.onclick = () => { opts.set(null, "preset"); build(); };
    bar.append(reset);
    el.append(bar);

    head("Adjustments");
    check("auto_levels", "auto levels", "Stretch the grays so the darkest and lightest 0.5% reach black and white");
    slider("brightness", "Brightness", -100, 100, 1, 0);
    slider("contrast", "Contrast", -100, 100, 1, 0);
    slider("gamma", "Gamma", 0.2, 5, 0.05, 1, "Above 1 lightens the midtones, below 1 darkens them");
    slider("sharpen", "Sharpen", 0, 3, 0.1, 0, "Unsharp mask, radius about 1 dot");
    check("invert", "invert (negative)");
    check("remove_background", "remove background", "Grays lighter than the level become white: for logos and scans");
    if (tune.remove_background) slider("background_level", "Background level", 0, 255, 1, 200, "Grays lighter than this become white");

    head("Printer tone curve");
    const names = toneCurves.map(c => [c.name, `${c.name}  (D${c.density} S${c.speed}, ${c.method})`]);
    if (tune.curve && !toneCurves.some(c => c.name === tune.curve)) names.push([tune.curve, `${tune.curve}  (missing!)`]);
    select("Curve", [["", "(none)"], ...names], tune.curve || "", v => { if (v) tune.curve = v; else delete tune.curve; commit(); });
    const hint = document.createElement("div");
    hint.className = "hint";
    hint.textContent = "Compensates how dark your printer prints grays. Make one in Settings > Printer tone curves.";
    el.append(hint);

    head("Dithering options");
    if (DIFFUSION.includes(method)) {
      const def = method !== "floyd"; // floyd scans one way by default, the others back and forth
      const c = document.createElement("input");
      c.type = "checkbox";
      c.checked = tune.serpentine === undefined ? def : tune.serpentine;
      c.onchange = () => { if (c.checked === def) delete tune.serpentine; else tune.serpentine = c.checked; commit(); };
      const l = document.createElement("label");
      l.className = "check prop1";
      l.append(c, " serpentine scan (back and forth)");
      el.append(l);
    }
    if (method === "halftone") {
      select("Cell size", [4, 5, 6, 7, 8, 9, 10, 11, 12].map(n => [String(n), `${n} dots`]), String(tune.cell_size || 8),
        v => { if (v === "8") delete tune.cell_size; else tune.cell_size = Number(v); commit(); });
      select("Screen angle", [["45", "45 degrees"], ["15", "15 degrees"], ["0", "0 degrees"]], String(tune.angle === undefined ? 45 : tune.angle),
        v => { if (v === "45") delete tune.angle; else tune.angle = Number(v); commit(); });
    }
    if (!DIFFUSION.includes(method) && method !== "halftone") {
      const h = document.createElement("div");
      h.className = "hint";
      h.textContent = "This method has no options.";
      el.append(h);
    }

    head("Thermal cleanup");
    select("Single dots", [["", "keep"], ["remove", "remove isolated dots"], ["grow", "grow isolated dots to 2x2"]], tune.min_dot || "",
      v => { if (v) tune.min_dot = v; else delete tune.min_dot; commit(); });
    slider("max_black", "Max black %", 0, 100, 1, 0, "If more than this share of any 8 x 8 mm window is black, thin it with a light pattern (protects the head and battery). 0 = off");
  }
  build();
  return { el, refresh: build };
}

// ---- before / after: a picture shown either as the gray original or as the dots -----------
// returns { el, show(before, after) }
function buildBeforeAfter() {
  const el = document.createElement("div");
  el.className = "beforeafter";
  const bar = document.createElement("div");
  bar.className = "buttons";
  const b1 = document.createElement("button"), b2 = document.createElement("button");
  b1.type = b2.type = "button";
  b1.textContent = "Before (gray)"; b2.textContent = "After (dots)";
  const img = document.createElement("img");
  img.alt = "";
  let mode = "after", urls = {};
  const paint = () => {
    b1.classList.toggle("on", mode === "before"); b2.classList.toggle("on", mode === "after");
    img.src = urls[mode] || "";
    img.hidden = !urls[mode];
  };
  b1.onclick = () => { mode = "before"; paint(); };
  b2.onclick = () => { mode = "after"; paint(); };
  bar.append(b1, b2);
  el.append(bar, img);
  paint();
  return { el, show: (before, after) => { urls = { before, after }; paint(); } };
}
