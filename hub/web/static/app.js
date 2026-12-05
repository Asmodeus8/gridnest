const $ = (s, r = document) => r.querySelector(s);
const el = (tag, attrs = {}, html = "") => {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, v);
  if (html) n.innerHTML = html;
  return n;
};
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const SVGNS = "http://www.w3.org/2000/svg";

const icons = {
  grid: '<svg viewBox="0 0 24 24"><path d="M8 3 6 21M16 3l2 18M5 8h14M4.5 13h15M8 3h8M9 21l3-8 3 8"/></svg>',
  inverter: '<svg viewBox="0 0 24 24"><rect x="3" y="7" width="16" height="11" rx="2"/><path d="M19 11h2v3h-2M9 10l-2 3h4l-2 3"/></svg>',
  generator: '<svg viewBox="0 0 24 24"><rect x="3" y="8" width="18" height="11" rx="2"/><path d="M7 8V5h10v3M8 13h3M15 11v4M13 13h4"/></svg>',
  unknown: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/><path d="M12 16h.01M10 10a2 2 0 1 1 3 1.7c-.6.4-1 .8-1 1.3"/></svg>',
  shed: '<svg viewBox="0 0 24 24"><path d="M12 3v9M6.3 7.3a8 8 0 1 0 11.4 0"/></svg>',
  restore: '<svg viewBox="0 0 24 24"><path d="M20 6 9 17l-5-5"/></svg>',
  schedule: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/><path d="M12 8v4l3 2"/></svg>',
  override: '<svg viewBox="0 0 24 24"><path d="M4 12h10M10 6l6 6-6 6M20 5v14"/></svg>',
  node: '<svg viewBox="0 0 24 24"><rect x="6" y="6" width="12" height="12" rx="2"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/></svg>',
  trip: '<svg viewBox="0 0 24 24"><path d="M12 4 2.5 20h19z M12 10v4M12 17h.01"/></svg>',
  ota: '<svg viewBox="0 0 24 24"><path d="M12 15V3M7 8l5-5 5 5M5 21h14"/></svg>',
};
const sourceLabel = { grid: "On grid", inverter: "On inverter", generator: "On generator", unknown: "Waiting for supply" };
const sourceShort = { grid: "Grid", inverter: "Inverter", generator: "Generator" };

let state = null;
let tz = "Africa/Lagos";
let history = { bucket: 300, points: [] };
let segments = [];
let energy = { rows: [] };
let events = [];
let rangeHours = 24;
let loadFilter = "all";
let colorOf = new Map();
let openLoad = null;
let focusLoad = null;

const fmtTime = (t, opts = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) =>
  new Intl.DateTimeFormat("en-GB", { timeZone: tz, ...opts }).format(new Date(t * 1000));
const fmtDay = (t) => new Intl.DateTimeFormat("en-GB", { timeZone: tz, weekday: "short", day: "numeric" }).format(new Date(t * 1000));
const fmtW = (w) => (w >= 1000 ? `${(w / 1000).toFixed(2)} kW` : `${Math.round(w)} W`);
const fmtDur = (s) => {
  s = Math.max(0, Math.round(s));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60);
  return h ? `${h}h ${String(m).padStart(2, "0")}m` : `${m}m`;
};
const money = (v) => {
  const cur = state?.site?.currency || "NGN";
  try {
    return new Intl.NumberFormat("en-NG", { style: "currency", currency: cur, maximumFractionDigits: 0 }).format(v);
  } catch {
    return `${cur} ${Math.round(v).toLocaleString()}`;
  }
};
const now = () => Date.now() / 1000;

async function getJSON(url, opts) {
  const r = await fetch(url, opts);
  if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
  return r.json();
}

function assignColors() {
  if (!state || colorOf.size) return;
  const ranked = [...state.loads].sort((a, b) => b.ratedW - a.ratedW || a.id.localeCompare(b.id));
  ranked.forEach((l, i) => colorOf.set(l.id, i < 7 ? `var(--series-${i + 1})` : "var(--series-other)"));
}

function reasonText(l) {
  if (!l.online) return "Node offline";
  if (l.trip) return "Tripped on overcurrent";
  if (l.override) {
    const left = l.override.until - now();
    return `Forced ${l.override.on ? "on" : "off"} · ${fmtDur(left)} left`;
  }
  const src = sourceShort[state.site.source]?.toLowerCase() || "supply";
  switch (l.reason) {
    case "overload": return `Shed · over ${src} capacity`;
    case "battery": return `Shed · battery ${Math.round(state.site.soc ?? 0)}%`;
    case "source": return `Held off on ${src}`;
    case "schedule": {
      const w = activeWindow(l);
      return w ? `Scheduled until ${w.off}` : "On schedule";
    }
    case "off-window": {
      const n = nextWindow(l);
      return n ? `Next run ${n}` : "Off schedule";
    }
    default: return l.relay ? "Running" : "Switching";
  }
}

function localMinutes() {
  const parts = new Intl.DateTimeFormat("en-GB", { timeZone: tz, hour: "2-digit", minute: "2-digit", hourCycle: "h23", weekday: "short" }).formatToParts(new Date());
  const get = (t) => parts.find((p) => p.type === t)?.value;
  return { min: +get("hour") * 60 + +get("minute"), day: get("weekday").toLowerCase().slice(0, 3) };
}
const toMin = (s) => +s.slice(0, 2) * 60 + +s.slice(3);
function activeWindow(l) {
  const { min } = localMinutes();
  return l.schedule.find((w) => {
    const a = toMin(w.on), b = toMin(w.off);
    return a <= b ? min >= a && min < b : min >= a || min < b;
  });
}
function nextWindow(l) {
  const { min } = localMinutes();
  const starts = l.schedule.map((w) => toMin(w.on)).sort((a, b) => a - b);
  if (!starts.length) return null;
  const next = starts.find((s) => s > min) ?? starts[0];
  return `${String(Math.floor(next / 60)).padStart(2, "0")}:${String(next % 60).padStart(2, "0")}`;
}

function renderSite() {
  const s = state.site;
  $("#site-name").textContent = s.name;
  const panel = $("#source-panel");
  panel.className = `panel source on-${s.source}`;
  $("#source-icon").innerHTML = icons[s.source] || icons.unknown;
  $("#source-name").textContent = sourceLabel[s.source] || sourceLabel.unknown;
  $("#source-since").textContent = s.since ? `since ${fmtTime(s.since)} · ${fmtDur(now() - s.since)}` : " ";

  const bat = $("#battery");
  const fill = $("#soc-fill");
  const pol = state.policy || { comfort: 35, heavy: 60 };
  $("#mark-comfort").style.left = `${pol.comfort}%`;
  $("#mark-heavy").style.left = `${pol.heavy}%`;
  $("#mark-comfort-l").style.left = `${pol.comfort}%`;
  $("#mark-heavy-l").style.left = `${pol.heavy}%`;
  $("#mark-comfort-l").textContent = `${pol.comfort}% comfort`;
  $("#mark-heavy-l").textContent = `${pol.heavy}% heavy`;
  if (s.soc == null) {
    bat.classList.add("none");
    $("#soc-text").textContent = "no reading";
    fill.style.width = "0";
  } else {
    bat.classList.remove("none");
    $("#soc-text").textContent = `${s.soc.toFixed(0)}%`;
    fill.style.width = `${s.soc}%`;
    fill.className = `battery-fill${s.soc < pol.comfort ? " crit" : s.soc < pol.heavy ? " low" : ""}`;
  }

  const kw = s.totalW / 1000;
  $("#power-kw").textContent = kw.toFixed(2);
  const cap = s.capacity || 0;
  const pct = cap ? Math.min(100, (s.totalW / cap) * 100) : 0;
  const cf = $("#cap-fill");
  cf.style.width = `${pct}%`;
  cf.className = `cap-fill${pct >= s.shedAt * 100 ? " over" : pct >= s.shedAt * 80 ? " high" : ""}`;
  $("#cap-shed").style.left = `${s.shedAt * 100}%`;
  $("#cap-shed").style.display = cap ? "" : "none";
  $("#cap-text").textContent = cap ? `${Math.round(pct)}% of ${(cap / 1000).toFixed(1)} kW ${sourceShort[s.source]?.toLowerCase() || ""} limit` : "No capacity set";
  $("#cap-shed-text").textContent = cap ? `sheds at ${Math.round(s.shedAt * 100)}%` : "";
  $("#shed-count").textContent = state.loads.filter((l) => l.shed).length;
}

function renderLoads() {
  const wrap = $("#loads");
  const seen = new Set();
  for (const l of state.loads) {
    if (loadFilter !== "all" && l.priority !== loadFilter) continue;
    seen.add(l.id);
    let card = wrap.querySelector(`[data-id="${CSS.escape(l.id)}"]`);
    if (!card) {
      card = el("button", { class: "load", "data-id": l.id, type: "button" });
      card.innerHTML = `
        <div class="load-top"><span class="load-name"></span><span class="tag"></span></div>
        <div class="load-w"><strong></strong><small></small></div>
        <svg class="spark" viewBox="0 0 100 30" preserveAspectRatio="none"><path class="area"/><path class="line"/></svg>
        <div class="load-why"><i class="dot"></i><span></span></div>`;
      card.addEventListener("click", () => openDrawer(l.id));
      wrap.append(card);
    }
    card.querySelector(".load-name").textContent = l.name;
    const tag = card.querySelector(".tag");
    tag.textContent = l.priority;
    tag.className = `tag ${l.priority}`;
    const w = l.relay ? l.w : 0;
    card.querySelector(".load-w strong").textContent = w >= 1000 ? (w / 1000).toFixed(2) : Math.round(w);
    card.querySelector(".load-w small").textContent = w >= 1000 ? "kW" : "W";
    card.querySelector(".load-why span").textContent = reasonText(l);
    card.className = "load" +
      (l.relay ? " is-on" : " is-off") +
      (l.shed ? " is-shed" : "") +
      (l.override ? " is-override" : "") +
      (!l.online ? " is-offline" : "");
    card.setAttribute("aria-label", `${l.name}, ${l.relay ? "on" : "off"}, ${reasonText(l)}`);
  }
  for (const c of [...wrap.children]) if (!seen.has(c.dataset.id)) c.remove();
  const order = state.loads.map((l) => l.id);
  [...wrap.children].sort((a, b) => order.indexOf(a.dataset.id) - order.indexOf(b.dataset.id)).forEach((c) => wrap.append(c));
  renderSparks();
}

function renderSparks() {
  if (!history.points.length) return;
  const cutoff = now() - 3 * 3600;
  const by = new Map();
  for (const p of history.points) {
    if (p.t < cutoff) continue;
    if (!by.has(p.load)) by.set(p.load, []);
    by.get(p.load).push(p);
  }
  for (const card of $("#loads").children) {
    const pts = by.get(card.dataset.id) || [];
    const l = state.loads.find((x) => x.id === card.dataset.id);
    const maxW = Math.max(l?.ratedW || 1, ...pts.map((p) => p.w));
    const x = (t) => ((t - cutoff) / (3 * 3600)) * 100;
    const y = (w) => 28 - (w / maxW) * 26;
    let d = "";
    pts.forEach((p, i) => (d += `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.w).toFixed(1)}`));
    card.querySelector(".spark .line").setAttribute("d", d);
    card.querySelector(".spark .area").setAttribute("d", pts.length ? `${d}L${x(pts.at(-1).t).toFixed(1)},30L${x(pts[0].t).toFixed(1)},30Z` : "");
  }
}

function renderStrip(target, from, to) {
  const box = $(target);
  box.innerHTML = "";
  const span = to - from;
  for (const s of segments) {
    const a = Math.max(from, s.from), b = Math.min(to, s.to);
    if (b <= a) continue;
    const seg = el("span", { class: `s-${s.source}` });
    seg.style.flex = `${(b - a) / span} 0 0`;
    seg.dataset.tip = `${sourceShort[s.source] || s.source} · ${fmtTime(a)}–${fmtTime(b)} · ${fmtDur(b - a)}`;
    box.append(seg);
  }
}

function renderSupplyDay() {
  const to = now(), from = to - 24 * 3600;
  renderStrip("#day-strip", from, to);
  const tot = { grid: 0, inverter: 0, generator: 0 };
  for (const s of segments) {
    const a = Math.max(from, s.from), b = Math.min(to, s.to);
    if (b > a && s.source in tot) tot[s.source] += b - a;
  }
  $("#hours").innerHTML = ["grid", "inverter", "generator"].map((k) => {
    const h = Math.floor(tot[k] / 3600), m = Math.round((tot[k] % 3600) / 60);
    return `<div><span><i class="k-${k}"></i>${sourceShort[k]}</span><strong>${h}<small>h</small> ${String(m).padStart(2, "0")}<small>m</small></strong></div>`;
  }).join("");
  const ax = [];
  for (let i = 0; i <= 4; i++) ax.push(`<span>${fmtTime(from + (i * 24 * 3600) / 4)}</span>`);
  $("#day-axis").innerHTML = ax.join("");
}

function seriesKey(id) {
  const c = colorOf.get(id);
  return c === "var(--series-other)" ? "__other" : id;
}

function renderChart() {
  const box = $("#chart");
  const W = box.clientWidth, H = box.clientHeight;
  if (!W || !state) return;
  const pad = { l: 44, r: 8, t: 8, b: 24 };
  const iw = W - pad.l - pad.r, ih = H - pad.t - pad.b;
  const to = now(), from = to - rangeHours * 3600;
  const bucket = history.bucket;

  const keys = [];
  const names = new Map();
  const ranked = [...state.loads].sort((a, b) => b.ratedW - a.ratedW || a.id.localeCompare(b.id));
  for (const l of ranked) {
    const k = seriesKey(l.id);
    if (!keys.includes(k)) keys.push(k);
    names.set(k, k === "__other" ? "Other" : l.name);
  }
  const color = (k) => (k === "__other" ? "var(--series-other)" : colorOf.get(k));

  const times = [];
  for (let t = Math.ceil(from / bucket) * bucket; t <= to; t += bucket) times.push(t);
  const idx = new Map(times.map((t, i) => [t, i]));
  const vals = new Map(keys.map((k) => [k, new Float64Array(times.length)]));
  const has = new Uint8Array(times.length);
  for (const p of history.points) {
    const i = idx.get(p.t);
    if (i === undefined) continue;
    vals.get(seriesKey(p.load))[i] += p.w;
    has[i] = 1;
  }
  const totals = times.map((_, i) => keys.reduce((s, k) => s + vals.get(k)[i], 0));
  const maxV = Math.max(1000, ...totals);
  const step = maxV > 6000 ? 2000 : maxV > 3000 ? 1000 : 500;
  const top = Math.ceil(maxV / step) * step;
  const x = (t) => pad.l + ((t - from) / (to - from)) * iw;
  const y = (v) => pad.t + ih - (v / top) * ih;

  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("viewBox", `0 0 ${W} ${H}`);
  let grid = '<g class="grid">', axis = '<g class="axis">';
  for (let v = 0; v <= top; v += step) {
    grid += `<line x1="${pad.l}" x2="${W - pad.r}" y1="${y(v)}" y2="${y(v)}"/>`;
    axis += `<text x="${pad.l - 8}" y="${y(v) + 4}" text-anchor="end">${v ? (v / 1000).toFixed(v % 1000 ? 1 : 0) + "k" : "0"}</text>`;
  }
  const ticks = rangeHours <= 24 ? 6 : rangeHours <= 72 ? 6 : 7;
  for (let i = 0; i <= ticks; i++) {
    const t = from + (i * (to - from)) / ticks;
    const label = rangeHours <= 24 ? fmtTime(t) : rangeHours <= 72 ? `${fmtDay(t)} ${fmtTime(t)}` : fmtDay(t);
    axis += `<text x="${x(t)}" y="${H - 4}" text-anchor="${i === 0 ? "start" : i === ticks ? "end" : "middle"}">${label}</text>`;
  }
  grid += "</g>";
  axis += "</g>";

  const base = new Float64Array(times.length);
  let layers = "";
  for (const k of keys) {
    const v = vals.get(k);
    let upper = "", lower = "";
    let run = [];
    const flush = () => {
      if (run.length < 1) return;
      const up = run.map((i) => `${x(times[i]).toFixed(1)},${y(base[i] + v[i]).toFixed(1)}`);
      const lo = run.slice().reverse().map((i) => `${x(times[i]).toFixed(1)},${y(base[i]).toFixed(1)}`);
      upper += `M${up.join("L")}L${lo.join("L")}Z`;
      run = [];
    };
    for (let i = 0; i < times.length; i++) {
      if (has[i]) run.push(i);
      else flush();
    }
    flush();
    layers += `<path class="layer" data-k="${esc(k)}" d="${upper}" fill="${color(k)}"/>`;
    for (let i = 0; i < times.length; i++) base[i] += v[i];
    void lower;
  }
  svg.innerHTML = grid + layers + axis + `<line class="cross" y1="${pad.t}" y2="${pad.t + ih}" x1="0" x2="0" visibility="hidden"/>`;
  box.replaceChildren(svg);
  renderStrip("#chart-strip", from, to);
  const strip = $("#chart-strip");
  strip.style.marginLeft = `${pad.l}px`;
  strip.style.marginRight = `${pad.r}px`;

  $("#legend").innerHTML = keys.map((k) => `<span data-k="${esc(k)}"><i style="background:${color(k)}"></i>${esc(names.get(k))}</span>`).join("");
  for (const s of $("#legend").children) {
    s.addEventListener("mouseenter", () => highlight(s.dataset.k));
    s.addEventListener("mouseleave", () => highlight(null));
  }

  const cross = svg.querySelector(".cross");
  svg.addEventListener("mousemove", (e) => {
    const r = svg.getBoundingClientRect();
    const px = ((e.clientX - r.left) / r.width) * W;
    if (px < pad.l || px > W - pad.r) return hideTip();
    const t = from + ((px - pad.l) / iw) * (to - from);
    let i = Math.round((t - times[0]) / bucket);
    i = Math.max(0, Math.min(times.length - 1, i));
    if (!has[i]) return hideTip();
    cross.setAttribute("visibility", "visible");
    cross.setAttribute("x1", x(times[i]));
    cross.setAttribute("x2", x(times[i]));
    const rows = keys.map((k) => [k, vals.get(k)[i]]).filter(([, w]) => w >= 1).sort((a, b) => b[1] - a[1]);
    const label = rangeHours <= 24 ? fmtTime(times[i]) : `${fmtDay(times[i])} ${fmtTime(times[i])}`;
    showTip(e, `<div class="tip-title">${label}</div>` +
      rows.map(([k, w]) => `<div class="tip-row"><i style="background:${color(k)}"></i><span>${esc(names.get(k))}</span><b>${fmtW(w)}</b></div>`).join("") +
      `<div class="tip-total"><span>Total</span><b>${fmtW(totals[i])}</b></div>`);
  });
  svg.addEventListener("mouseleave", () => {
    cross.setAttribute("visibility", "hidden");
    hideTip();
  });
}

function highlight(k) {
  focusLoad = k;
  for (const p of $("#chart").querySelectorAll(".layer")) p.classList.toggle("dim", !!k && p.dataset.k !== k);
  for (const s of $("#legend").children) s.classList.toggle("dim", !!k && s.dataset.k !== k);
}

function renderEnergy() {
  const by = new Map();
  for (const r of energy.rows) by.set(r.load, (by.get(r.load) || 0) + r.kwh);
  const rows = state.loads.map((l) => ({ l, kwh: by.get(l.id) || 0 })).sort((a, b) => b.kwh - a.kwh);
  const max = Math.max(0.001, ...rows.map((r) => r.kwh));
  const total = rows.reduce((s, r) => s + r.kwh, 0);
  const tariff = state.site.tariff || 0;
  $("#energy-total").textContent = `${total.toFixed(1)} kWh${tariff ? ` · ${money(total * tariff)}` : ""}`;
  $("#energy").innerHTML = rows.map(({ l, kwh }) => `
    <div class="erow" data-tip="${esc(l.name)} · ${kwh.toFixed(2)} kWh · ${total ? ((kwh / total) * 100).toFixed(0) : 0}% of total">
      <span>${esc(l.name)}</span>
      <div class="ebar"><span style="width:${(kwh / max) * 100}%;background:${colorOf.get(l.id)}"></span></div>
      <span class="num">${kwh.toFixed(1)} kWh${tariff ? `<small>${money(kwh * tariff)}</small>` : ""}</span>
    </div>`).join("");

  const today = new Intl.DateTimeFormat("en-CA", { timeZone: tz }).format(new Date());
  const todayKWh = energy.rows.filter((r) => r.day === today).reduce((s, r) => s + r.kwh, 0);
  $("#today-kwh").textContent = `${todayKWh.toFixed(1)} kWh`;
  $("#today-cost").textContent = tariff ? money(todayKWh * tariff) : "—";
}

function eventRow(e) {
  return `<div class="ev ${esc(e.kind)}"><time>${fmtTime(e.t)}</time>${icons[e.kind] || icons.node}<div>${esc(e.detail)}<small>${fmtDay(e.t)}</small></div></div>`;
}
function renderEvents() {
  $("#events").innerHTML = events.length ? events.slice(0, 80).map(eventRow).join("") : '<div class="ev"><span></span><span></span><span class="muted">Nothing yet</span></div>';
}

function rssiBars(r) {
  const n = !r ? 0 : r > -55 ? 4 : r > -65 ? 3 : r > -75 ? 2 : 1;
  return `<span class="bars">${[5, 8, 11, 13].map((h, i) => `<b class="${i < n ? "on" : ""}" style="height:${h}px"></b>`).join("")}</span>`;
}
function renderNodes() {
  $("#nodes").innerHTML = `<table><thead><tr><th>Node</th><th>Status</th><th>Loads</th><th>Firmware</th><th>Address</th><th>Signal</th><th>Uptime</th></tr></thead><tbody>` +
    state.nodes.map((n) => {
      const loads = state.loads.filter((l) => l.node === n.id).map((l) => l.name).join(", ") || "Supply sensing";
      return `<tr><td>${esc(n.id)}</td><td><span class="pill ${n.online ? "ok" : ""}"><i></i>${n.online ? "Online" : n.lastSeen ? `Offline · ${fmtDur(now() - n.lastSeen)}` : "Never seen"}</span></td>
        <td>${esc(loads)}</td><td class="mono">${esc(n.fw || "—")}</td><td class="mono">${esc(n.ip || "—")}</td>
        <td>${n.rssi ? rssiBars(n.rssi) + `<span class="mono">${n.rssi} dBm</span>` : "—"}</td><td class="mono">${n.uptime ? fmtDur(n.uptime) : "—"}</td></tr>`;
    }).join("") + "</tbody></table>";
}

function openDrawer(id) {
  openLoad = id;
  renderDrawer();
  const d = $("#drawer");
  d.classList.add("open");
  d.setAttribute("aria-hidden", "false");
}
function closeDrawer() {
  openLoad = null;
  const d = $("#drawer");
  d.classList.remove("open");
  d.setAttribute("aria-hidden", "true");
}
function renderDrawer() {
  if (!openLoad || !state) return;
  const l = state.loads.find((x) => x.id === openLoad);
  if (!l) return closeDrawer();
  const kwh = energy.rows.filter((r) => r.load === l.id).reduce((s, r) => s + r.kwh, 0);
  const sched = l.schedule.length
    ? `<div class="d-sched">${l.schedule.map((w) => `<div><span>${w.days?.length ? w.days.map((d) => d[0].toUpperCase() + d.slice(1)).join(", ") : "Every day"}</span><span class="mono">${w.on} – ${w.off}</span></div>`).join("")}</div>`
    : '<div class="d-note">None</div>';
  $("#drawer-body").innerHTML = `
    <h3 class="d-title">${esc(l.name)}</h3>
    <div class="d-sub"><span class="tag ${l.priority}">${l.priority}</span><span>${esc(l.node)} · channel ${l.channel}</span></div>
    <div class="d-stats">
      <div><span>Power</span><strong>${fmtW(l.relay ? l.w : 0)}</strong></div>
      <div><span>Rated</span><strong>${fmtW(l.ratedW)}</strong></div>
      <div><span>Voltage</span><strong>${l.v ? l.v.toFixed(0) + " V" : "—"}</strong></div>
      <div><span>Current</span><strong>${l.relay && l.a ? l.a.toFixed(2) + " A" : "—"}</strong></div>
      <div><span>Power factor</span><strong>${l.relay && l.pf ? l.pf.toFixed(2) : "—"}</strong></div>
      <div><span>7 days</span><strong>${kwh.toFixed(1)} kWh</strong></div>
    </div>
    <div class="d-now">${esc(reasonText(l))}</div>
    <div class="d-section">Manual control</div>
    <div class="d-grid">
      <span class="lbl">Force on</span>
      <button data-on="1" data-m="30">30 min</button><button data-on="1" data-m="60">1 h</button><button data-on="1" data-m="120">2 h</button><button data-on="1" data-m="480">8 h</button>
      <span class="lbl">Force off</span>
      <button data-on="0" data-m="30">30 min</button><button data-on="0" data-m="60">1 h</button><button data-on="0" data-m="120">2 h</button><button data-on="0" data-m="480">8 h</button>
    </div>
    <button class="d-auto" ${l.override ? "" : "disabled"}>Return to automatic</button>
    <div class="d-section">Schedule</div>
    ${sched}`;
  for (const b of $("#drawer-body").querySelectorAll(".d-grid button")) {
    b.addEventListener("click", () => override(l.id, b.dataset.on === "1", +b.dataset.m));
  }
  $("#drawer-body .d-auto").addEventListener("click", () => clearOverride(l.id));
}

async function override(id, on, minutes) {
  try {
    applyState(await getJSON(`/api/loads/${encodeURIComponent(id)}/override`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ on, minutes }),
    }));
  } catch (e) {
    alert(e.message);
  }
}
async function clearOverride(id) {
  try {
    applyState(await getJSON(`/api/loads/${encodeURIComponent(id)}/override`, { method: "DELETE" }));
  } catch (e) {
    alert(e.message);
  }
}

const tip = $("#tip");
function showTip(e, html) {
  tip.innerHTML = html;
  tip.classList.add("show");
  const r = tip.getBoundingClientRect();
  let x = e.clientX + 16, y = e.clientY + 16;
  if (x + r.width > innerWidth - 8) x = e.clientX - r.width - 16;
  if (y + r.height > innerHeight - 8) y = e.clientY - r.height - 16;
  tip.style.left = `${x}px`;
  tip.style.top = `${y}px`;
}
function hideTip() {
  tip.classList.remove("show");
}
document.addEventListener("mousemove", (e) => {
  const t = e.target.closest?.("[data-tip]");
  if (t) showTip(e, esc(t.dataset.tip));
  else if (!e.target.closest?.("#chart svg")) hideTip();
});

function applyState(s) {
  state = s;
  tz = s.site.tz || tz;
  assignColors();
  renderSite();
  renderLoads();
  renderNodes();
  renderDrawer();
}

async function refreshSlow() {
  try {
    const [h, src, en, ev] = await Promise.all([
      getJSON(`/api/history?hours=${rangeHours}`),
      getJSON(`/api/sources?hours=${Math.max(24, rangeHours)}`),
      getJSON("/api/energy?days=7"),
      getJSON("/api/events?limit=80"),
    ]);
    history = h;
    segments = src.segments;
    energy = en;
    events = ev.events;
    if (!state) return;
    renderSupplyDay();
    renderChart();
    renderEnergy();
    renderEvents();
    renderSparks();
    renderDrawer();
  } catch (e) {
    console.error(e);
  }
}

function connect() {
  const link = $("#link");
  const es = new EventSource("/api/stream");
  es.onopen = () => {
    link.className = "link-state live";
    link.lastChild.textContent = "Live";
  };
  es.onmessage = (m) => {
    const msg = JSON.parse(m.data);
    if (msg.type === "event") {
      events.unshift(msg.event);
      renderEvents();
      return;
    }
    const first = !state;
    applyState(msg);
    if (first) refreshSlow();
  };
  es.onerror = () => {
    link.className = "link-state down";
    link.lastChild.textContent = "Reconnecting";
  };
}

for (const b of $("#range").children) {
  b.addEventListener("click", () => {
    for (const x of $("#range").children) x.classList.toggle("on", x === b);
    rangeHours = +b.dataset.h;
    refreshSlow();
  });
}
for (const b of $("#load-filter").children) {
  b.addEventListener("click", () => {
    for (const x of $("#load-filter").children) x.classList.toggle("on", x === b);
    loadFilter = b.dataset.f;
    renderLoads();
  });
}
$("#drawer-close").addEventListener("click", closeDrawer);
$("#drawer").addEventListener("click", (e) => {
  if (e.target === $("#drawer")) closeDrawer();
});
document.addEventListener("keydown", (e) => e.key === "Escape" && closeDrawer());
addEventListener("resize", () => state && renderChart());
setInterval(() => {
  $("#clock").textContent = new Intl.DateTimeFormat("en-GB", { timeZone: tz, weekday: "short", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" }).format(new Date());
  if (state) {
    renderSite();
    if (openLoad) {
      const now = $("#drawer-body .d-now");
      const l = state.loads.find((x) => x.id === openLoad);
      if (now && l) now.textContent = reasonText(l);
    }
  }
}, 1000);
setInterval(refreshSlow, 60000);
connect();
