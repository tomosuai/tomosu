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
    // Route keys are short and stable; the charts show the plain names, in
    // this order, and leave out a route nothing took.
    var ROUTE_NAMES = {
      "rule-fix": "Rule fix",
      "model-fix": "Agent validated fix",
      "guidance": "Guidance only",
      "model-found": "Model found it",
      "runtime": "Runtime signal",
    };
    function named(obj, names) {
      var out = {};
      Object.keys(names).forEach(function (k) { if (obj && obj[k]) out[names[k]] = obj[k]; });
      return out;
    }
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
    draw("c-impact", function (b) {
      C.bars(b, d.impact, {
        empty: "Nothing measured yet. Impact compares a finding's paired runtime signal before and after the deploy that carried its fix, so it needs an accepted fix to reach production and that signal to keep firing (or stop). It stays empty until then — it is not a count of fixes.",
      });
    });
    draw("c-model", function (b) {
      C.line(b, d.days, d.model_requests || [], { empty: "Model assist has not run in this period." });
      note(b, "About " + Math.round((d.model_tokens_estimate || 0) / 1000) + "k tokens sent in this period" + (d.model_budget_per_run ? "; budget " + d.model_budget_per_run + " requests per run." : "."));
    });
    draw("c-route", function (b) {
      C.bars(b, named(d.by_route, ROUTE_NAMES), { empty: "No open findings." });
      note(b, "Case 1 is a rule with its own fix, case 2 a fix the model wrote where the rule had none, case 3 a pattern the model found where no rule matched.");
    });
    // The three cases of model assist, from what the runs actually did.
    draw("c-cases", function (b) {
      var a = d.agent_outcomes || {};
      var cases = {
        "Case 1 · checked, agreed": a.confirmed || 0,
        "Case 1 · checked, doubted": a.doubted || 0,
        "Case 2+3 · fix drafted": a.fixes_drafted || 0,
        "Case 2+3 · draft refused": a.drafts_failed || 0,
        "Case 3 · pattern found": a.new_patterns || 0,
        "Case 3 · kept in shadow": a.shadow || 0,
        "Case 3 · dropped, ungrounded": a.ungrounded || 0,
      };
      C.bars(b, cases, { empty: "Model assist has not run in this period." });
    });
    draw("c-agent", function (b) { C.bars(b, d.agent_outcomes, { empty: "Model assist has not run in this period." }); });
    draw("c-index", function (b) {
      C.line(b, d.days, d.index_pulls || [], { empty: "No code indexes loaded or pulled in this period." });
      if (d.last_index_pull) note(b, "Last change: " + new Date(d.last_index_pull).toLocaleString());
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

// Starting a branch scan returns at once and the scan carries on in the
// background, so the button only has to stop a second submit while the
// request is in flight.
(function () {
  if (location.pathname !== "/scan") return;
  document.addEventListener("submit", function (ev) {
    var f = ev.target;
    if (!f || !f.getAttribute || f.getAttribute("action") !== "/scan") return;
    Array.prototype.forEach.call(document.querySelectorAll('form[action="/scan"] button'), function (b) {
      b.disabled = true;
    });
  });
})();

// A scan runs on the engine, so it keeps going while you read something
// else. A slim bar across the top of every page says so, with what is being
// scanned and for how long, and takes itself away when the scan ends. It
// does not know how far along the scan is, so it does not pretend to: the
// bar moves to show work, the text carries the facts.
(function () {
  var seen = false;
  function render(list) {
    var bar = document.getElementById("scanbar");
    if (!list || !list.length) {
      if (bar) bar.remove();
      // A scan that was running and now is not has finished: show it.
      if (seen) { seen = false; location.reload(); }
      return;
    }
    seen = true;
    if (!bar) {
      bar = document.createElement("div");
      bar.id = "scanbar";
      bar.className = "scanbar";
      bar.innerHTML = '<div class="fill"></div><div class="what"></div>';
      document.body.insertBefore(bar, document.body.firstChild);
      document.documentElement.classList.add("has-scanbar");
    }
    var names = list.map(function (s) {
      var mins = Math.max(0, Math.round((Date.now() - new Date(s.at).getTime()) / 60000));
      return s.repo + " at " + s.branch + " · " + (mins < 1 ? "just started" : mins + " min") + (s.assist ? " · with the model" : "");
    });
    bar.querySelector(".what").innerHTML =
      "<strong>Scanning</strong> " + names.join(" · ") + ' — it runs on the engine, so you can keep working. <a href="/scan">Scan a branch</a>';
  }
  function poll() {
    fetch("/api/scans", { headers: { Accept: "application/json" } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (d) { if (d) render(d.running || []); })
      .catch(function () {});
  }
  function onReady(f) {
    if (document.readyState !== "loading") f();
    else document.addEventListener("DOMContentLoaded", f);
  }
  onReady(function () {
    poll();
    setInterval(poll, 5000);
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

// Scanning a branch happens inside the request: the engine downloads the
// code, indexes it, runs the checks and, when asked, the model. That takes
// seconds to minutes with no output, so show that it is working and stop a
// second submit from starting the whole thing again. The bar does not know
// how far along the scan is, so it does not pretend to: it paces through
// the stages on time, and the last one stays until the page navigates.
(function () {
  if (location.pathname !== "/scan") return;
  var stages = [
    [0, "Reading the branch from GitHub…"],
    [6000, "Indexing the code…"],
    [20000, "Running the checks…"],
    [40000, "Still working — a large repository takes a few minutes…"],
  ];
  document.addEventListener("submit", function (ev) {
    var f = ev.target;
    if (!f || !f.getAttribute || f.getAttribute("action") !== "/scan") return;
    var host = document.querySelector("main");
    if (!host || document.querySelector(".scanbar")) return;
    var assist = f.querySelector('input[name="assist"]:checked');
    var bar = document.createElement("div");
    bar.className = "scanbar";
    bar.innerHTML = '<div class="track"><div class="fill"></div></div><div class="what"></div>';
    var what = bar.querySelector(".what");
    f.parentNode.insertBefore(bar, f.nextSibling);
    stages.forEach(function (s) {
      setTimeout(function () {
        if (what.isConnected) what.textContent = s[1] + (assist ? " The model runs after the checks." : "");
      }, s[0]);
    });
    Array.prototype.forEach.call(document.querySelectorAll('form[action="/scan"] button'), function (b) {
      b.disabled = true;
    });
    bar.scrollIntoView({ block: "nearest" });
  });
})();
