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
      if (!me.github_connected) return; // the start-up key is used, as before
      var who = document.querySelector(".side .who");
      if (who) {
        who.hidden = false;
        if (me.signed_in) {
          who.innerHTML = '<span class="dot"></span><span class="label">' + '<span class="u"></span> · <form method="post" action="/auth/logout" style="display:inline"><button type="submit">Sign out</button></form></span>';
          who.querySelector(".dot").textContent = (me.user || "?").slice(0, 1).toUpperCase();
          who.querySelector(".u").textContent = me.user;
        } else {
          who.innerHTML = '<span class="dot">G</span><span class="label"><a href="/auth/github/login?next=' + encodeURIComponent(location.pathname + location.search) + '">Sign in with GitHub</a></span>';
        }
      }
      // With GitHub connected, people sign in instead of typing the key.
      document.querySelectorAll('input[name="token"]').forEach(function (inp) {
        if (inp.closest('form[action^="/connect/github"]')) return;
        var label = inp.closest("label") || inp;
        inp.required = false;
        if (me.signed_in || inp.closest("form.inline")) { label.hidden = true; return; }
        var note = document.createElement("div");
        note.className = "signin-note";
        note.innerHTML = '<a href="/auth/github/login?next=' + encodeURIComponent(location.pathname + location.search) + '">Sign in with GitHub</a> to make changes.';
        label.replaceWith(note);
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
