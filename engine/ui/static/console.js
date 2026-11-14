// Console behaviour: the menu pin (kept per browser), and drawing the
// dashboard's charts from the JSON the page carries. Loaded as a file so the
// page's Content-Security-Policy can forbid inline scripts.
(function () {
  "use strict";
  var h = document.documentElement;
  try { if (localStorage.getItem("nav-pinned") === "1") h.classList.add("pinned"); } catch (e) {}
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  ready(function () {
    var pin = document.querySelector(".side .pin");
    if (pin) pin.addEventListener("click", function () {
      h.classList.toggle("pinned");
      try { localStorage.setItem("nav-pinned", h.classList.contains("pinned") ? "1" : "0"); } catch (e) {}
    });
    // Signed-in browsers carry an anti-forgery value with every change.
    var csrf = (document.cookie.match(/(?:^|; )eng_csrf=([^;]+)/) || [])[1];
    document.querySelectorAll('form[method="post"]').forEach(function (f) {
      if (!csrf || f.action.indexOf(location.origin) !== 0) return;
      var i = document.createElement("input");
      i.type = "hidden"; i.name = "csrf"; i.value = decodeURIComponent(csrf);
      f.appendChild(i);
    });
    fetch("/api/auth/me", { credentials: "same-origin" }).then(function (r) { return r.json(); }).then(function (me) {
      var next = encodeURIComponent(location.pathname + location.search);
      var who = document.querySelector(".side .who");
      if (who) {
        who.hidden = false;
        if (me.can_change) {
          who.innerHTML = '<span class="dot"></span><span class="label"><span class="u"></span> · <form method="post" action="/auth/logout" style="display:inline"><button type="submit">' + (me.signed_in ? "Sign out" : "Lock") + '</button></form></span>';
          who.querySelector(".dot").textContent = me.signed_in ? (me.user || "?").slice(0, 1).toUpperCase() : "🔓";
          who.querySelector(".u").textContent = me.signed_in ? me.user : "Unlocked";
        } else {
          who.innerHTML = '<span class="dot">🔒</span><span class="label"><a href="/unlock?next=' + next + '">Unlock</a>' + (me.github_connected ? ' · <a href="/auth/github/login?next=' + next + '">Sign in</a>' : "") + '</span>';
        }
      }
      if (me.can_change || /^\/unlock/.test(location.pathname)) return;
      // View only: say so once at the top, and send any change to the unlock page.
      var bar = document.createElement("div");
      bar.className = "lockbar";
      if (me.setup_open) {
        bar.innerHTML = '<span>View only.</span><a href="/unlock?next=' + next + '">Set up ' + document.title.split(" · ").pop() + '</a><span class="muted">(no key needed on this computer) or</span><a href="/unlock?next=' + next + '">Unlock to make changes</a>';
      } else bar.innerHTML = '<span>View only.</span>' + (me.github_connected ? '<a href="/auth/github/login?next=' + next + '">Sign in with GitHub</a><span class="muted">or</span>' : "") + '<a href="/unlock?next=' + next + '">Unlock to make changes</a>';
      document.body.insertBefore(bar, document.body.firstChild);
      document.querySelectorAll('form[method="post"]').forEach(function (f) {
        var a = f.getAttribute("action") || "";
        if (/^\/(unlock|auth\/)/.test(a) || f.action.indexOf(location.origin) !== 0) return;
        f.addEventListener("submit", function (ev) { ev.preventDefault(); location.href = "/unlock?next=" + next; });
      });
    }).catch(function () {});
    // List actions come back to the same list (tab and filters kept).
    document.querySelectorAll('input[name="back"]').forEach(function (b) {
      if (b.value === location.pathname) b.value = location.pathname + location.search.replace(/[?&](done|id|pr|prnote|problem)=[^&]*/g, "").replace(/^&/, "?");
    });
    // Pages that refresh themselves do so only while nobody is typing.
    var every = parseInt(document.body.getAttribute("data-autorefresh") || "0", 10);
    if (every > 0) {
      var touched = false;
      document.addEventListener("input", function () { touched = true; });
      setInterval(function () {
        var a = document.activeElement;
        if (touched || (a && /^(INPUT|SELECT|TEXTAREA)$/.test(a.tagName))) return;
        location.reload();
      }, every * 1000);
    }
    // Show only the fields that go with the chosen option.
    document.querySelectorAll("select[data-toggle]").forEach(function (sel) {
      function apply() { document.querySelectorAll("[data-show]").forEach(function (el) { el.hidden = el.getAttribute("data-show") !== sel.value; }); }
      sel.addEventListener("change", apply); apply();
    });
    document.querySelectorAll("select[data-autosubmit]").forEach(function (s) {
      s.addEventListener("change", function () { s.form.submit(); });
    });
    var data = document.getElementById("dash-data");
    if (!data || !window.Charts) return;
    var d = JSON.parse(data.textContent), C = window.Charts;
    function draw(id, f) { var e = document.getElementById(id); if (!e) return; var box = document.createElement("div"); e.appendChild(box); f(box); }
    function note(box, text) { var p = document.createElement("p"); p.className = "muted"; p.textContent = text; box.appendChild(p); }
    var bar = function (x) { return { name: x.name, open: x.open, fixed: x.fixed }; };
    draw("c-findings", function (b) { C.line(b, d.days, d.findings_by_label || [], { title: "findings by label", empty: "No scans or findings in this period." }); });
    draw("c-prs", function (b) { C.line(b, d.days, d.pull_requests || [], { title: "fix pull requests", empty: "No fix pull requests in this period." }); });
    draw("c-reactions", function (b) { C.line(b, d.days, d.reactions || [], { title: "accepted and rejected", empty: "No accepts or rejects in this period." }); });
    draw("c-category", function (b) { C.stacked(b, (d.by_category || []).map(bar), ["open", "fixed"], { title: "by category" }); });
    draw("c-rule", function (b) { C.stacked(b, (d.by_rule || []).map(bar), ["open", "fixed"], { title: "by rule" }); });
    draw("c-service", function (b) { C.stacked(b, (d.by_service || []).map(bar), ["open", "fixed"], { title: "by service", empty: "No service linked to findings yet (needs live telemetry)." }); });
    draw("c-reasons", function (b) { C.bars(b, d.reject_reasons, { empty: "No rejections in this period." }); });
    draw("c-kept", function (b) { C.bars(b, d.kept_reverted, { empty: "Kept and reverted are measured once applied fixes are tracked." }); });
    draw("c-ttf", function (b) { C.bars(b, d.time_to_fix, { empty: "No accepted fixes in this period." }); });
    draw("c-sources", function (b) { C.bars(b, d.fix_sources, { empty: "No accepted fixes in this period." }); });
    draw("c-signals", function (b) { C.line(b, d.days, d.signals || [], { empty: "No runtime signals recorded (needs live telemetry)." }); });
    draw("c-impact", function (b) { C.bars(b, d.impact, { empty: "Impact is measured around the deploy that contains a fix." }); });
    draw("c-model", function (b) {
      C.line(b, d.days, d.model_requests || [], { empty: "Model assist has not run in this period." });
      note(b, "About " + Math.round((d.model_tokens_estimate || 0) / 1000) + "k tokens sent in this period" + (d.model_budget_per_run ? "; budget " + d.model_budget_per_run + " requests per run." : "."));
    });
    draw("c-agent", function (b) { C.bars(b, d.agent_outcomes, { empty: "Model assist has not run in this period." }); });
    draw("c-index", function (b) {
      C.line(b, d.days, d.index_pulls || [], { empty: "No code index pulls in this period." });
      if (d.last_index_pull) note(b, "Last pull: " + new Date(d.last_index_pull).toLocaleString());
    });
  });
})();

// GitHub's install page opens in a new tab. When the person comes back to
// this tab after choosing repositories there, show the new state at once.
(function () {
  var key = "gh-install-opened";
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[data-github-install]");
    if (a) { try { sessionStorage.setItem(key, String(Date.now())); } catch (_) {} }
  });
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState !== "visible") return;
    var at = 0;
    try { at = +sessionStorage.getItem(key) || 0; } catch (_) {}
    if (at && Date.now() - at > 1500) {
      try { sessionStorage.removeItem(key); } catch (_) {}
      location.reload();
    }
  });
})();

// Scans run in the background; a small window at the bottom right shows
// each one's progress, and the list of scanned branches updates when one
// finishes.
(function () {
  "use strict";
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  ready(function () {
    var box = document.getElementById("scanjobs");
    if (!box) return;
    var jobs = {}, timer = null, hiddenKey = "scan-jobs-hidden";
    function hidden() { try { return JSON.parse(sessionStorage.getItem(hiddenKey) || "[]"); } catch (e) { return []; } }
    function hide(ids) { try { sessionStorage.setItem(hiddenKey, JSON.stringify(hidden().concat(ids))); } catch (e) {} }
    function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
    function render() {
      var ids = Object.keys(jobs).filter(function (id) { return hidden().indexOf(id) < 0; });
      box.hidden = ids.length === 0;
      box.textContent = "";
      if (!ids.length) return;
      var head = el("div", "sj-head");
      var running = ids.filter(function (id) { return !jobs[id].done; }).length;
      head.appendChild(el("strong", "", running ? "Scanning " + running + (running === 1 ? " branch" : " branches") : "Scans finished"));
      var close = el("button", "sj-close", "×");
      close.type = "button"; close.title = "Hide finished scans"; close.setAttribute("aria-label", "Hide finished scans");
      close.addEventListener("click", function () { hide(ids.filter(function (id) { return jobs[id].done; })); render(); });
      head.appendChild(close);
      box.appendChild(head);
      ids.sort(function (a, b) { return jobs[b].started < jobs[a].started ? -1 : 1; }).forEach(function (id) {
        var j = jobs[id], row = el("div", "sj-row" + (j.error ? " bad" : j.done ? " ok" : ""));
        var top = el("div", "sj-top");
        top.appendChild(el("span", "sj-name", j.repo + " @ " + j.branch));
        top.appendChild(el("span", "sj-pct", j.error ? "failed" : j.pct + "%"));
        row.appendChild(top);
        var bar = el("div", "sj-bar"), fill = el("div", "sj-fill");
        fill.style.width = (j.error ? 100 : j.pct) + "%";
        bar.setAttribute("role", "progressbar"); bar.setAttribute("aria-valuenow", String(j.pct)); bar.setAttribute("aria-valuemin", "0"); bar.setAttribute("aria-valuemax", "100");
        bar.appendChild(fill); row.appendChild(bar);
        var note = el("div", "sj-note");
        if (j.error) note.textContent = j.error;
        else if (j.done) {
          note.textContent = j.findings + (j.findings === 1 ? " finding · " : " findings · ");
          var a = el("a", "", "View"); a.href = j.next; note.appendChild(a);
        } else note.textContent = j.stage + "…";
        row.appendChild(note);
        box.appendChild(row);
      });
    }
    function refreshList() {
      fetch(location.href, { credentials: "same-origin" }).then(function (r) { return r.text(); }).then(function (html) {
        var doc = new DOMParser().parseFromString(html, "text/html");
        ["scanned-list", "scanned-pager"].forEach(function (id) {
          var now = document.getElementById(id), fresh = doc.getElementById(id);
          if (now && fresh) now.replaceWith(fresh);
        });
      }).catch(function () {});
    }
    function poll() {
      var open = Object.keys(jobs).filter(function (id) { return !jobs[id].done; });
      if (!open.length) { timer = null; return; }
      Promise.all(open.map(function (id) {
        return fetch("/api/scan-jobs/" + id, { credentials: "same-origin" }).then(function (r) { return r.json(); }).then(function (j) {
          if (j && j.id) { var was = jobs[id].done; jobs[id] = j; if (j.done && !was && !j.error) refreshList(); }
        }).catch(function () {});
      })).then(function () { render(); timer = setTimeout(poll, 700); });
    }
    function watch() { render(); if (!timer) timer = setTimeout(poll, 300); }
    fetch("/api/scan-jobs", { credentials: "same-origin" }).then(function (r) { return r.json(); }).then(function (d) {
      (d.jobs || []).forEach(function (j) { jobs[j.id] = j; });
      watch();
    }).catch(function () {});
    document.querySelectorAll("form[data-scan-form]").forEach(function (f) {
      f.addEventListener("submit", function (ev) {
        if (ev.defaultPrevented) return;
        ev.preventDefault();
        var fd = new FormData(f);
        fd.set("format", "json"); fd.set("async", "1");
        var btn = f.querySelector("button[type=submit]");
        if (btn) btn.disabled = true;
        fetch(f.action, { method: "POST", body: new URLSearchParams(fd), credentials: "same-origin", headers: { Accept: "application/json" } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
          .then(function (res) {
            if (btn) btn.disabled = false;
            var j = res.j || {};
            if (!res.ok || !j.id) {
              var id = "e" + Date.now();
              jobs[id] = { id: id, repo: fd.get("repo") || "", branch: fd.get("branch") || "", pct: 0, done: true, error: j.error || j.message || "The scan could not start.", started: new Date().toISOString() };
            } else jobs[j.id] = j;
            watch();
          })
          .catch(function () { if (btn) btn.disabled = false; f.submit(); });
      });
    });
  });
})();

// Settings → Appearance: System default, Light or Dark, kept per browser.
(function () {
  "use strict";
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  ready(function () {
    var btns = document.querySelectorAll("[data-theme-choice]");
    if (!btns.length) return;
    function current() { try { return localStorage.getItem("theme") || "system"; } catch (e) { return "system"; } }
    function mark() {
      var t = current();
      btns.forEach(function (b) { b.setAttribute("aria-checked", String(b.getAttribute("data-theme-choice") === t)); });
    }
    btns.forEach(function (b) {
      b.addEventListener("click", function () {
        var t = b.getAttribute("data-theme-choice");
        try { if (t === "system") localStorage.removeItem("theme"); else localStorage.setItem("theme", t); } catch (e) {}
        if (t === "system") document.documentElement.removeAttribute("data-theme");
        else document.documentElement.setAttribute("data-theme", t);
        mark();
      });
    });
    mark();
  });
})();
