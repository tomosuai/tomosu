// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Small, dependency-free charts for the local console. Every chart has a
// legend when it has two or more series, a hover tooltip and a table view.
// Colors come from CSS variables (--series-1..3), one per entity in a fixed
// order, so a filter never repaints the survivors.
(function () {
  "use strict";
  const NS = "http://www.w3.org/2000/svg";
  const el = (tag, attrs, parent) => {
    const n = document.createElementNS(NS, tag);
    for (const k in attrs || {}) n.setAttribute(k, attrs[k]);
    if (parent) parent.appendChild(n);
    return n;
  };
  const fmt = (v) => (v === null || v === undefined ? "–" : Math.abs(v) >= 1000 ? (v / 1000).toFixed(1) + "k" : Number.isInteger(v) ? String(v) : v.toFixed(1));
  const color = (i) => "var(--series-" + ((i % 3) + 1) + ")";

  function tooltip(host) {
    let t = host.querySelector(".tip");
    if (!t) {
      t = document.createElement("div");
      t.className = "tip";
      t.hidden = true;
      host.appendChild(t);
    }
    return {
      show(x, y, html) {
        t.innerHTML = html;
        t.hidden = false;
        const w = host.clientWidth;
        t.style.left = Math.min(Math.max(x + 12, 0), w - t.offsetWidth - 4) + "px";
        t.style.top = Math.max(y - t.offsetHeight - 8, 0) + "px";
      },
      hide() { t.hidden = true; },
    };
  }

  function esc(s) {
    return String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
  }

  function legend(host, names) {
    if (names.length < 2) return;
    const l = document.createElement("div");
    l.className = "legend";
    names.forEach((n, i) => {
      const s = document.createElement("span");
      s.innerHTML = '<i style="background:' + color(i) + '"></i>' + esc(n);
      l.appendChild(s);
    });
    host.appendChild(l);
  }

  function table(host, head, rows) {
    const d = document.createElement("details");
    d.className = "tableview";
    d.innerHTML = "<summary>Table</summary>";
    const t = document.createElement("table");
    t.innerHTML = "<tr>" + head.map((h, i) => "<th" + (i ? ' class="num"' : "") + ">" + esc(h) + "</th>").join("") + "</tr>" +
      rows.map((r) => "<tr>" + r.map((c, i) => "<td" + (i ? ' class="num"' : "") + ">" + esc(c) + "</td>").join("") + "</tr>").join("");
    d.appendChild(t);
    host.appendChild(d);
  }

  function empty(host, msg) {
    const p = document.createElement("p");
    p.className = "muted empty";
    p.textContent = msg || "No data for this period yet.";
    host.appendChild(p);
  }

  // line: days on x, one or more series, crosshair tooltip.
  function line(host, days, series, opts) {
    opts = opts || {};
    host.innerHTML = "";
    // A value may be null (no data that day): the line starts where data does.
    const has = (v) => v !== null && v !== undefined;
    const total = series.reduce((a, s) => a + s.values.reduce((x, y) => x + (has(y) ? Math.abs(y) + 1 : 0), 0), 0);
    if (!series.length || total === 0) return empty(host, opts.empty);
    const direct = series.length > 1 && series.length <= 4;
    const W = host.clientWidth || 520, H = 184, L = 36, T = 10, B = 26;
    const R = direct ? Math.min(110, 12 + 6.5 * Math.max(...series.map((s) => s.name.length))) : 16;
    const max = opts.max || Math.max(1, ...series.flatMap((s) => s.values.filter(has)));
    const x = (i) => L + (days.length < 2 ? 0 : (i * (W - L - R)) / (days.length - 1));
    const y = (v) => T + (H - T - B) * (1 - v / max);
    const svg = el("svg", { viewBox: "0 0 " + W + " " + H, width: "100%", height: H, role: "img", "aria-label": opts.title || "line chart" }, host);
    [0, 0.5, 1].forEach((f) => {
      const v = max * f;
      el("line", { x1: L, x2: W - R, y1: y(v), y2: y(v), class: "grid" }, svg);
      el("text", { x: L - 6, y: y(v) + 4, "text-anchor": "end", class: "axis" }, svg).textContent = fmt(Math.round(v * 10) / 10);
    });
    const step = Math.max(1, Math.ceil(days.length / Math.max(2, Math.floor((W - L - R) / 64))));
    days.forEach((d, i) => {
      if (i % step === 0 && (days.length - 1 - i >= step / 2 || i === days.length - 1) || i === days.length - 1) el("text", { x: x(i), y: H - 4, "text-anchor": "middle", class: "axis" }, svg).textContent = d.slice(5);
    });
    const labels = [];
    series.forEach((s, si) => {
      const pts = s.values.map((v, i) => (has(v) ? x(i) + "," + y(v) : null)).filter((p) => p !== null);
      if (pts.length === 1) {
        const i = s.values.findIndex(has);
        el("circle", { cx: x(i), cy: y(s.values[i]), r: 3, fill: color(si) }, svg);
      }
      el("polyline", { points: pts.join(" "), fill: "none", stroke: color(si), "stroke-width": 2, "stroke-linejoin": "round" }, svg);
      let last = s.values.length - 1;
      while (last > 0 && !has(s.values[last])) last--;
      if (direct && has(s.values[last])) labels.push({ x: x(last) + 6, y: y(s.values[last]) + 4, name: s.name, color: color(si) });
    });
    // Direct labels never overlap: when lines end too close together to
    // label apart, the legend below names them instead.
    labels.sort((a, b) => a.y - b.y);
    const gap = 14;
    const crowded = labels.some((l, i) => i > 0 && l.y - labels[i - 1].y < gap);
    if (crowded) labels.length = 0;
    labels.forEach((l) => {
      const t = el("text", { x: l.x, y: l.y, class: "dlabel", fill: l.color }, svg);
      t.textContent = l.name;
      // Shorten a label that would run past the chart's edge.
      const room = W - l.x - 2;
      let n = l.name.length;
      while (n > 3 && t.getComputedTextLength && t.getComputedTextLength() > room) {
        n--;
        t.textContent = l.name.slice(0, n) + "…";
      }
      el("title", {}, t).textContent = l.name;
    });
    const cross = el("line", { y1: T, y2: H - B, class: "cross", visibility: "hidden" }, svg);
    const tip = tooltip(host);
    const hit = el("rect", { x: L, y: 0, width: W - L - R, height: H, fill: "transparent" }, svg);
    hit.addEventListener("mousemove", (ev) => {
      const r = svg.getBoundingClientRect();
      const px = ((ev.clientX - r.left) * W) / r.width;
      const i = Math.max(0, Math.min(days.length - 1, Math.round(((px - L) * (days.length - 1)) / (W - L - R))));
      cross.setAttribute("x1", x(i));
      cross.setAttribute("x2", x(i));
      cross.setAttribute("visibility", "visible");
      tip.show((x(i) * r.width) / W, (y(Math.max(0, ...series.map((s) => s.values[i]).filter(has))) * r.height) / H,
        "<b>" + days[i] + "</b>" + series.map((s, si) => '<div><i style="background:' + color(si) + '"></i>' + esc(s.name) + " <b>" + fmt(s.values[i]) + "</b></div>").join(""));
    });
    hit.addEventListener("mouseleave", () => { cross.setAttribute("visibility", "hidden"); tip.hide(); });
    legend(host, series.map((s) => s.name));
    table(host, ["Day"].concat(series.map((s) => s.name)), days.map((d, i) => [d].concat(series.map((s) => fmt(s.values[i])))));
  }

  // stacked: horizontal bars with segments in a fixed order (e.g. open, fixed).
  function stacked(host, rows, keys, opts) {
    opts = opts || {};
    host.innerHTML = "";
    if (!rows.length) return empty(host, opts.empty);
    // Long lists show their largest rows first, with a link to the rest.
    const all = rows, limit = opts.limit === undefined ? 8 : opts.limit;
    if (rows.length > limit) rows = rows.slice(0, limit);
    const W = host.clientWidth || 520, rowH = 22, gap = 8, R = 40;
    const names = rows.map((r) => String(opts.label ? opts.label(r.name) : r.name));
    const longest = Math.max(...names.map((n) => n.length));
    const L = Math.max(90, Math.min(Math.round(W * 0.48), 16 + longest * 6.4));
    const fit = Math.max(8, Math.floor((L - 14) / 6.4));
    const H = rows.length * (rowH + gap) + 4;
    const max = Math.max(1, ...rows.map((r) => keys.reduce((a, k) => a + (r[k] || 0), 0)));
    const svg = el("svg", { viewBox: "0 0 " + W + " " + H, width: "100%", height: H, role: "img", "aria-label": opts.title || "bar chart" }, host);
    const tip = tooltip(host);
    rows.forEach((r, ri) => {
      const top = ri * (rowH + gap);
      const name = names[ri], lab = el("text", { x: L - 8, y: top + rowH / 2 + 4, "text-anchor": "end", class: "axis" }, svg);
      lab.textContent = name.length > fit ? name.slice(0, fit - 1) + "…" : name;
      el("title", {}, lab).textContent = name;
      let x0 = L;
      let total = 0;
      keys.forEach((k, ki) => {
        const v = r[k] || 0;
        total += v;
        if (!v) return;
        const w = ((W - L - R) * v) / max;
        el("rect", { x: x0, y: top, width: Math.max(w - 2, 1), height: rowH, rx: 4, fill: color(ki) }, svg);
        x0 += w;
      });
      el("text", { x: x0 + 6, y: top + rowH / 2 + 4, class: "dlabel" }, svg).textContent = fmt(total);
      const hit = el("rect", { x: 0, y: top - gap / 2, width: W, height: rowH + gap, fill: "transparent" }, svg);
      hit.addEventListener("mousemove", (ev) => {
        const b = svg.getBoundingClientRect();
        tip.show(ev.clientX - b.left, ev.clientY - b.top, "<b>" + esc(opts.label ? opts.label(r.name) : r.name) + "</b>" +
          keys.map((k, ki) => '<div><i style="background:' + color(ki) + '"></i>' + esc(k) + " <b>" + fmt(r[k] || 0) + "</b></div>").join(""));
      });
      hit.addEventListener("mouseleave", () => tip.hide());
    });
    if (!opts.noLegend) legend(host, keys);
    if (all.length > rows.length || opts.expanded) {
      const more = document.createElement("button");
      more.type = "button";
      more.className = "seemore";
      more.textContent = opts.expanded ? "Show fewer" : "See all " + all.length;
      more.addEventListener("click", () => {
        const o = Object.assign({}, opts, opts.expanded ? { limit: undefined, expanded: false } : { limit: Infinity, expanded: true });
        stacked(host, all, keys, o);
      });
      host.appendChild(more);
    }
    table(host, ["Name"].concat(keys), all.map((r) => [opts.label ? opts.label(r.name) : r.name].concat(keys.map((k) => fmt(r[k] || 0)))));
  }

  // bars: one series of named values, largest first.
  function bars(host, obj, opts) {
    const human = (k) => k.replace(/_/g, " ").replace(/-/g, " ");
    const rows = Object.keys(obj || {}).map((k) => ({ name: human(k), value: obj[k] })).sort((a, b) => b.value - a.value || a.name.localeCompare(b.name));
    stacked(host, rows, ["value"], Object.assign({ noLegend: true }, opts));
  }

  window.Charts = { line, stacked, bars };
})();
