// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Console behaviour: the menu pin (kept per browser), and drawing the
// dashboard's charts from the JSON the page carries. Loaded as a file so the
// page's Content-Security-Policy can forbid inline scripts.
(function () {
  "use strict";
  var h = document.documentElement;
  // The menu stays open on wide screens unless someone closed it.
  try {
    var pinned = localStorage.getItem("nav-pinned");
    if (pinned === "1" || (pinned === null && window.innerWidth >= 1280)) h.classList.add("pinned");
  } catch (e) { if (window.innerWidth >= 1280) h.classList.add("pinned"); }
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
    // Proposing a contribution on GitHub: record it here, open GitHub's
    // prefilled page in a new tab, and come back to Contributions, with no
    // blank page in between. Without script the form still works, in this tab.
    document.querySelectorAll("button[data-propose]").forEach(function (btn) {
      btn.addEventListener("click", function (ev) {
        var f = btn.form;
        if (!f || !f.reportValidity()) return;
        ev.preventDefault();
        var tab = window.open("", "_blank");
        var fd = new FormData(f);
        fd.set("how", "github"); fd.set("format", "json");
        fetch(f.action, { method: "POST", body: new URLSearchParams(fd), credentials: "same-origin",
          headers: { "Accept": "application/json", "X-CSRF-Token": decodeURIComponent(csrf || "") } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j || {} }; }); })
          .then(function (res) {
            if (!res.ok || !res.j.url) throw new Error(res.j.error || res.j.message || "GitHub could not be opened");
            if (!tab) { location.href = res.j.url; return; }
            tab.opener = null; tab.location = res.j.url;
            location.href = "/contributions?done=" + encodeURIComponent("Opened on GitHub in a new tab: press Propose new file, then Create pull request. It is listed below under Sent and saved.");
          })
          .catch(function (e) {
            if (tab) tab.close();
            var q = location.search.replace(/([?&])(problem|done)=[^&]*/g, "$1").replace(/[?&]+$/, "");
            location.href = location.pathname + q + (q ? "&" : "?") + "problem=" + encodeURIComponent(e.message);
          });
      });
    });
    // Buttons that leave for GitHub (or wait on it) say so at once, with a
    // spinner, instead of looking idle until the next page loads.
    function busy(el) {
      if (!el || el.classList.contains("busy")) return;
      el.classList.add("busy");
      el.setAttribute("aria-busy", "true");
      el.dataset.idle = el.textContent;
      el.textContent = el.getAttribute("data-busy");
    }
    document.addEventListener("click", function (ev) {
      var a = ev.target.closest && ev.target.closest("a[data-busy], .lockbar a[href^='/auth/github/login'], .side .who a[href^='/auth/github/login']");
      if (!a || ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
      if (!a.hasAttribute("data-busy")) a.setAttribute("data-busy", "Signing in…");
      busy(a);
    });
    document.addEventListener("submit", function (ev) {
      if (ev.defaultPrevented) return;
      var b = ev.submitter && ev.submitter.hasAttribute("data-busy") ? ev.submitter : ev.target.querySelector("button[data-busy]");
      if (b) setTimeout(function () { busy(b); b.disabled = true; }, 0);
    });
    // Coming back with the Back button shows the buttons as they were.
    window.addEventListener("pageshow", function (ev) {
      if (!ev.persisted) return;
      document.querySelectorAll(".busy").forEach(function (el) {
        el.classList.remove("busy"); el.removeAttribute("aria-busy"); el.textContent = el.dataset.idle || el.textContent; el.disabled = false;
      });
    });
    // Copy buttons (inline handlers are blocked by the page's security
    // policy): the clipboard API where the browser allows it, otherwise the
    // older copy command on the selected text.
    // A box showing a secret once: copying (or Done) folds it to a short
    // note and takes the secret off the page.
    function settle(box) {
      var say = box.getAttribute("data-after-copy");
      if (say) { box.textContent = say; box.classList.add("settled"); } else box.remove();
    }
    document.querySelectorAll("button[data-dismiss]").forEach(function (b) {
      b.addEventListener("click", function () { var box = document.getElementById(b.getAttribute("data-dismiss")); if (box) settle(box); });
    });
    // A page drawn by a form post that created something: reloading must
    // not post again (and create a second one), so the address becomes the
    // plain page.
    document.querySelectorAll("[data-once]").forEach(function (el) {
      try { history.replaceState(null, "", el.getAttribute("data-once")); } catch (e) {}
    });
    document.querySelectorAll("button[data-copy]").forEach(function (b) {
      b.addEventListener("click", function () {
        var el = document.getElementById(b.getAttribute("data-copy"));
        if (!el) return;
        var text = el.value !== undefined ? el.value : el.textContent;
        var done = function () {
          b.textContent = "Copied ✓";
          var box = b.getAttribute("data-then") && document.getElementById(b.getAttribute("data-then"));
          if (box) setTimeout(function () { settle(box); }, 900);
          else setTimeout(function () { b.textContent = "Copy"; }, 2000);
        };
        var fallback = function () {
          try { el.focus(); el.select && el.select(); if (document.execCommand("copy")) return done(); } catch (e) {}
          b.textContent = "Press ⌘C / Ctrl+C";
        };
        if (navigator.clipboard && window.isSecureContext) navigator.clipboard.writeText(text).then(done, fallback);
        else fallback();
      });
    });
    // Settings: the model follows the provider. Choosing a provider lists
    // its suggested models (the field also takes any name), fills in the
    // recommended one unless the current one is among them, shows the
    // provider's note and endpoint, and shows only its key and endpoint
    // fields. An endpoint belongs to its provider, so it is cleared.
    var prov = document.getElementById("llm-provider"), model = document.getElementById("llm-model");
    if (prov && model) {
      var sugg = {}, info = {};
      try { sugg = JSON.parse(prov.getAttribute("data-models") || "{}"); } catch (e) {}
      try { info = JSON.parse(prov.getAttribute("data-info") || "{}"); } catch (e) {}
      var fixedSel = document.getElementById("llm-model-fixed"), freeBox = document.getElementById("llm-model-free"), fixed = {};
      try { fixed = JSON.parse((fixedSel && fixedSel.getAttribute("data-fixed")) || "{}"); } catch (e) {}
      // A provider with a fixed list (the Tomosu free account) shows only
      // its choices; every other provider shows the free model field.
      var showFixed = function () {
        var fs = fixed[prov.value];
        if (!fixedSel) return !!fs;
        fixedSel.hidden = fixedSel.disabled = !fs;
        if (freeBox) freeBox.hidden = !!fs;
        model.disabled = !!fs;
        if (fs) {
          var cur = fixedSel.value;
          fixedSel.innerHTML = "";
          fs.forEach(function (c) { var o = document.createElement("option"); o.value = c.value; o.textContent = c.label; fixedSel.appendChild(o); });
          fixedSel.value = fs.some(function (c) { return c.value === cur; }) ? cur : fs[0].value;
        }
        return !!fs;
      };
      var list = document.getElementById("llm-model-list"), note = document.getElementById("llm-provider-note"),
        base = document.getElementById("llm-base"), msg = document.getElementById("llm-models-msg");
      var fill = function (ms) {
        if (!list) return;
        list.innerHTML = "";
        ms.forEach(function (m) { var o = document.createElement("option"); o.value = m; list.appendChild(o); });
      };
      prov.addEventListener("change", function () {
        var ms = sugg[prov.value] || [], it = info[prov.value] || {};
        fill(ms);
        if (!showFixed() && ms.indexOf(model.value) < 0) model.value = ms.length ? ms[0] : "";
        if (note) note.textContent = it.note || "";
        if (base) { base.value = ""; base.placeholder = it.base || ""; }
        document.querySelectorAll("tr[data-providers]").forEach(function (tr) {
          tr.hidden = (" " + tr.getAttribute("data-providers") + " ").indexOf(" " + prov.value + " ") < 0;
        });
      });
      var load = document.getElementById("llm-load-models");
      if (load) load.addEventListener("click", function () {
        var f = load.form, was = load.textContent;
        load.disabled = true; load.textContent = load.getAttribute("data-busy") || "Loading…";
        var fd = new URLSearchParams();
        ["llm.provider", "llm.base_url", "llm.api_key", "llm.anthropic_api_key", "llm.openai_api_key"].forEach(function (k) {
          var el = f.elements["set." + k];
          if (el) { fd.set("set." + k, el.value); if (el.type === "password") fd.set("secret." + k, "1"); }
        });
        fetch("/api/settings/models", { method: "POST", body: fd, credentials: "same-origin", headers: { "Accept": "application/json", "X-CSRF-Token": decodeURIComponent(csrf || "") } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
          .then(function (res) {
            if (!res.ok) { if (msg) msg.textContent = res.j.error || "Could not load the models."; return; }
            var ms = res.j.models || [];
            sugg[prov.value] = ms.length ? ms : sugg[prov.value];
            fill(sugg[prov.value] || []);
            if (msg) msg.textContent = ms.length ? ms.length + " model" + (ms.length === 1 ? "" : "s") + " from the provider: click the model field to choose, or type to filter." : "The provider listed no models; type the name.";
          })
          .catch(function () { if (msg) msg.textContent = "Could not reach the engine."; })
          .then(function () { load.disabled = false; load.textContent = was; });
      });
      // What was chosen stays chosen. The provider and model are part of one form that saves with
      // "Validate and save"; leaving the page (another tab of the console) used to drop a choice that
      // was not saved yet. Remember it in this browser and put it back when Settings opens again, until
      // it is saved (the page then shows the same values) or changed.
      var DRAFT = "tomosu.llmDraft";
      var curModel = function () { return (fixedSel && !fixedSel.disabled && !fixedSel.hidden) ? fixedSel.value : model.value; };
      var saved = { provider: prov.value, model: curModel() };
      var draft = null;
      try { draft = JSON.parse(localStorage.getItem(DRAFT) || "null"); } catch (e) {}
      if (draft && draft.provider === saved.provider && draft.model === saved.model) {
        try { localStorage.removeItem(DRAFT); } catch (e) {}
        draft = null;
      }
      if (draft && draft.provider) {
        var has = Array.prototype.some.call(prov.options, function (o) { return o.value === draft.provider; });
        if (has) {
          if (prov.value !== draft.provider) { prov.value = draft.provider; prov.dispatchEvent(new Event("change")); }
          if (draft.model) {
            if (fixedSel && !fixedSel.hidden) {
              if (Array.prototype.some.call(fixedSel.options, function (o) { return o.value === draft.model; })) fixedSel.value = draft.model;
            } else model.value = draft.model;
          }
        }
      }
      // Say plainly when the provider or model on screen is not the saved one, so a remembered
      // choice is never mistaken for the setting the engine uses.
      var hint = document.createElement("div");
      hint.className = "muted";
      hint.id = "llm-unsaved";
      hint.setAttribute("role", "status");
      hint.textContent = "Not saved yet: press Validate and save to use this provider and model.";
      (prov.closest("td") || prov.parentNode).appendChild(hint);
      var showHint = function () { hint.hidden = prov.value === saved.provider && curModel() === saved.model; };
      showHint();
      var remember = function () {
        try { localStorage.setItem(DRAFT, JSON.stringify({ provider: prov.value, model: curModel() })); } catch (e) {}
        showHint();
      };
      prov.addEventListener("change", remember);
      model.addEventListener("input", remember);
      if (fixedSel) fixedSel.addEventListener("change", remember);
    }
    // Code indexes: show only the fields of the storage chosen (Local
    // folder, S3, Google Cloud Storage, Azure Blob).
    var store = document.getElementById("index-store");
    if (store) {
      var syncStore = function () {
        document.querySelectorAll("tr[data-store]").forEach(function (tr) {
          tr.hidden = (" " + tr.getAttribute("data-store") + " ").indexOf(" " + store.value + " ") < 0;
        });
      };
      store.addEventListener("change", syncStore);
      syncStore();
    }
    // CI/CD check: the mode is asked for once the check is on, and the
    // person's own prompt once they chose to write one.
    var gateOn = document.getElementById("cigate-on"), gateMode = document.getElementById("cigate-mode");
    if (gateOn && gateMode) {
      var syncGate = function () {
        var on = gateOn.value === "true";
        document.querySelectorAll("tr[data-gate]").forEach(function (tr) {
          var kind = tr.getAttribute("data-gate");
          tr.hidden = !on || (kind === "prompt" && gateMode.value !== "custom");
        });
      };
      gateOn.addEventListener("change", syncGate);
      gateMode.addEventListener("change", syncGate);
      syncGate();
    }
    // The restarting page waits for the engine to answer again (a new
    // process, so nothing is pending any more), then goes back.
    var wait = document.querySelector("[data-restart-wait]");
    if (wait) {
      var back = wait.getAttribute("data-restart-wait") || "/settings", tries = 0, down = false;
      var poll = function () {
        tries++;
        fetch("/api/auth/me", { credentials: "same-origin", cache: "no-store" }).then(function (r) { return r.json(); }).then(function (me) {
          if (down || !me.restart_needed) {
            location.href = back + (back.indexOf("?") >= 0 ? "&" : "?") + "done=" + encodeURIComponent("The engine restarted with the saved settings.");
          } else if (tries < 90) setTimeout(poll, 1000);
        }).catch(function () {
          down = true;
          if (tries < 90) setTimeout(poll, 1000);
          else wait.textContent = "The engine has not come back after 90 seconds. Check where it runs (for example its container logs).";
        });
      };
      setTimeout(poll, 1200);
    }
    // Pop-ups: a short message that goes away by itself.
    function toast(msg, link, bad) {
      var box = document.querySelector(".toasts");
      if (!box) { box = document.createElement("div"); box.className = "toasts"; box.setAttribute("role", "status"); document.body.appendChild(box); }
      var t = document.createElement("div");
      t.className = "toast" + (bad ? " bad" : "");
      var span = document.createElement("span"); span.textContent = msg; t.appendChild(span);
      if (link) { var a = document.createElement("a"); a.href = link.url; a.target = "_blank"; a.rel = "noopener"; a.textContent = " " + link.text; span.appendChild(a); }
      var x = document.createElement("button"); x.type = "button"; x.setAttribute("aria-label", "Close"); x.textContent = "×";
      x.addEventListener("click", function () { t.remove(); }); t.appendChild(x);
      box.appendChild(t);
      setTimeout(function () { t.remove(); }, bad ? 12000 : 8000);
    }
    // Accept and Reject on the Code page: done in place, with a pop-up,
    // instead of reloading the page.
    document.addEventListener("submit", function (ev) {
      var f = ev.target;
      if (ev.defaultPrevented || !f.hasAttribute || !f.hasAttribute("data-ajax") || !window.fetch) return;
      ev.preventDefault();
      var fd = new FormData(f, ev.submitter || undefined);
      fd.set("format", "json");
      var row = f.closest(".loc"), icons = f.closest(".icons");
      if (icons) icons.style.opacity = ".5";
      fetch(f.action, { method: "POST", body: fd, credentials: "same-origin", headers: { "Accept": "application/json", "X-CSRF-Token": decodeURIComponent(csrf || "") } })
        .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
        .then(function (res) {
          if (icons) icons.style.opacity = "";
          if (!res.ok) { toast(res.j.error || "That did not work.", null, true); return; }
          var pr = res.j.pull_request;
          toast(res.j.message || "Done.", pr && pr.url ? { url: pr.url, text: "Open #" + pr.number + " ↗" } : null);
          if (row) {
            row.classList.add("done");
            var st = row.querySelector(".lstate");
            if (st) {
              st.innerHTML = "";
              var el;
              if (pr && pr.url) { el = document.createElement("a"); el.className = "prlink open"; el.href = pr.url; el.target = "_blank"; el.rel = "noopener"; el.textContent = "#" + pr.number; }
              else { el = document.createElement("span"); el.className = "pill" + (/accept/.test(f.action) ? " ok" : ""); el.textContent = /accept/.test(f.action) ? "accepted" : "rejected"; }
              st.appendChild(el);
            }
            row.querySelectorAll("form[data-ajax], details.pop").forEach(function (n) { n.remove(); });
          }
        })
        .catch(function () { if (icons) icons.style.opacity = ""; toast("Could not reach the engine. Try again.", null, true); });
    });
    // Long rule descriptions: two lines, with Show more.
    document.querySelectorAll("[data-clamp]").forEach(function (d) {
      if (d.scrollHeight <= d.clientHeight + 2) return;
      var b = document.createElement("button"); b.type = "button"; b.className = "rmoretext"; b.textContent = "Show more";
      b.addEventListener("click", function () { var o = d.classList.toggle("open"); b.textContent = o ? "Hide" : "Show more"; });
      d.insertAdjacentElement("afterend", b);
    });
    // A page that only hands over to GitHub goes there by itself.
    document.querySelectorAll("form[data-submit-now]").forEach(function (f) { busy(f.querySelector("button[data-busy]")); f.submit(); });
    fetch("/api/auth/me", { credentials: "same-origin" }).then(function (r) { return r.json(); }).then(function (me) {
      var next = encodeURIComponent(location.pathname + location.search);
      var who = document.querySelector(".side .who");
      if (who) {
        who.hidden = false;
        if (me.can_change) {
          who.innerHTML = '<span class="dot"></span><span class="label"><a class="u" href="/profile" title="Your profile and plan"></a> · <form method="post" action="/auth/logout" style="display:inline"><button type="submit">' + (me.signed_in ? "Sign out" : "Lock") + '</button></form></span>';
          who.querySelector(".dot").textContent = me.signed_in ? (me.user || "?").slice(0, 1).toUpperCase() : "🔓";
          who.querySelector(".u").textContent = me.signed_in ? me.user : "Unlocked";
        } else {
          who.innerHTML = '<span class="dot">🔒</span><span class="label"><a href="/unlock?next=' + next + '">Unlock</a>' + ' · <a href="' + (me.github_connected ? '/auth/github/login?next=' + next : '/connect/github') + '">Sign in</a>' + '</span>';
        }
      }
      // A saved change waits for a restart: say so on every page, with the
      // button for those who may restart.
      if (me.restart_needed && !document.querySelector("[data-restart-wait]")) {
        var rb = document.createElement("div");
        rb.className = "restartbar";
        rb.innerHTML = '<span><strong>Settings changed.</strong> Restart the engine to apply them.</span>';
        if (me.can_restart) {
          var f = document.createElement("form");
          f.method = "post"; f.action = "/api/engine/restart"; f.className = "inline";
          f.innerHTML = '<input type="hidden" name="format" value="html"><input type="hidden" name="back"><button type="submit" class="compact" data-busy="Restarting…">Restart now</button>';
          f.querySelector('[name="back"]').value = location.pathname + location.search.replace(/[?&](done|problem)=[^&]*/g, "").replace(/^&/, "?");
          if (csrf) { var ci = document.createElement("input"); ci.type = "hidden"; ci.name = "csrf"; ci.value = decodeURIComponent(csrf); f.appendChild(ci); }
          rb.appendChild(f);
        } else {
          rb.insertAdjacentHTML("beforeend", '<span class="muted">An admin can restart it from this bar.</span>');
        }
        document.body.insertBefore(rb, document.body.firstChild);
      }
      if (me.can_change || /^\/unlock/.test(location.pathname)) return;
      // View only: say so once at the top, and send any change to the unlock page.
      var bar = document.createElement("div");
      bar.className = "lockbar";
      if (me.setup_open) {
        bar.innerHTML = '<span>View only.</span><a href="/unlock?next=' + next + '">Set up ' + ((document.querySelector(".side .brand .label") || {}).textContent || "the console") + '</a><span class="muted">(no key needed on this computer) or</span><a href="/unlock?next=' + next + '">Unlock to make changes</a>';
      } else bar.innerHTML = '<span>View only.</span><a href="' + (me.github_connected ? '/auth/github/login?next=' + next : '/connect/github') + '">Sign in with GitHub</a><span class="muted">or</span><a href="/unlock?next=' + next + '">Unlock to make changes</a>';
      // With GitHub connected, a change made while signed out signs in
      // first and comes back to this page: GitHub does not ask again
      // someone who signed in before.
      var signIn = me.github_connected ? "/auth/github/login?next=" + next : "/unlock?next=" + next;
      document.body.insertBefore(bar, document.body.firstChild);
      document.querySelectorAll('form[method="post"]').forEach(function (f) {
        var a = f.getAttribute("action") || "";
        if (/^\/(unlock|auth\/|connect\/github\/start)/.test(a) || f.action.indexOf(location.origin) !== 0) return;
        f.addEventListener("submit", function (ev) { ev.preventDefault(); location.href = signIn; });
      });
    }).catch(function () {});
    // List actions come back to the same list (tab and filters kept).
    document.querySelectorAll('input[name="back"]').forEach(function (b) {
      if (b.value === location.pathname) b.value = location.pathname + location.search.replace(/[?&](done|id|pr|prnote|problem)=[^&]*/g, "").replace(/^&/, "?");
    });
    // Runtime reports: marked New when what to fix on the service changed
    // since this browser last opened or downloaded its report.
    document.querySelectorAll("[data-report-version]").forEach(function (el) {
      var v = el.getAttribute("data-report-version"), key = "report-seen." + el.getAttribute("data-report"), seen = null;
      if (!v) return;
      try { seen = localStorage.getItem(key); } catch (e) {}
      if (seen !== v) el.classList.add("is-new");
      el.querySelectorAll("a").forEach(function (a) {
        a.addEventListener("click", function () {
          try { localStorage.setItem(key, v); } catch (e) {}
          el.classList.remove("is-new");
        });
      });
    });
    // Pages that refresh themselves do so only while nobody is typing.
    var every = parseInt(document.body.getAttribute("data-autorefresh") || "0", 10);
    if (every > 0) {
      var touched = false;
      document.addEventListener("input", function () { touched = true; });
      // A submitted form is waiting on the engine (Auto Fix can take a
      // couple of minutes); reloading would cancel it and reset the button.
      document.addEventListener("submit", function (ev) { if (!ev.defaultPrevented) touched = true; });
      setInterval(function () {
        var a = document.activeElement;
        if (touched || window.__holdRefresh || (a && /^(INPUT|SELECT|TEXTAREA)$/.test(a.tagName))) return;
        location.reload();
      }, every * 1000);
    }
    // Show only the fields that go with the chosen option.
    document.querySelectorAll("select[data-toggle]").forEach(function (sel) {
      function apply() { document.querySelectorAll("[data-show]").forEach(function (el) { el.hidden = el.getAttribute("data-show") !== sel.value; }); }
      sel.addEventListener("change", apply); apply();
    });
    // Choosing a repository loads its branches (Scan works before that too:
    // it takes the default branch).
    document.querySelectorAll("select[data-reload-repo]").forEach(function (s) {
      s.addEventListener("change", function () { if (s.value) location.href = "/scan?repo=" + encodeURIComponent(s.value) + "#mine"; });
    });
    // Context graph: a fixed-size window over the drawing, with zoom, drag
    // to move, and full screen. While full screen the page does not reload;
    // zoom and position are kept across the page's own refresh.
    document.querySelectorAll("[data-graph]").forEach(function (box) {
      var sc = box.querySelector(".gscroll"), svg = sc && sc.querySelector("svg");
      if (!svg) return;
      var w = parseFloat(svg.getAttribute("data-w")), h = parseFloat(svg.getAttribute("data-h"));
      var key = "graph:" + location.pathname + location.search, z = 1;
      function apply() { svg.setAttribute("width", Math.round(w * z)); svg.setAttribute("height", Math.round(h * z)); }
      function save() { try { sessionStorage.setItem(key, JSON.stringify({ z: z, x: sc.scrollLeft, y: sc.scrollTop })); } catch (e) {} }
      function fit() { z = Math.max(0.2, Math.min(1.5, (sc.clientWidth - 8) / w)); apply(); }
      try { var st = JSON.parse(sessionStorage.getItem(key) || "null"); if (st) { z = st.z || 1; apply(); sc.scrollLeft = st.x || 0; sc.scrollTop = st.y || 0; } } catch (e) {}
      box.querySelectorAll("[data-graph-zoom]").forEach(function (b) {
        b.addEventListener("click", function () {
          var k = b.getAttribute("data-graph-zoom");
          if (k === "fit") fit(); else { z = Math.max(0.2, Math.min(3, z * (k === "in" ? 1.25 : 0.8))); apply(); }
          save();
        });
      });
      var full = box.querySelector("[data-graph-full]");
      function setFull(on) {
        box.classList.toggle("gfullscreen", on); document.body.classList.toggle("gfs-on", on);
        window.__holdRefresh = on;
      }
      if (full) full.addEventListener("click", function () { setFull(!box.classList.contains("gfullscreen")); });
      document.addEventListener("keydown", function (e) { if (e.key === "Escape" && box.classList.contains("gfullscreen")) setFull(false); });
      var down = null, moved = false;
      sc.addEventListener("mousedown", function (e) { if (e.button !== 0) return; down = { x: e.clientX, y: e.clientY, l: sc.scrollLeft, t: sc.scrollTop }; moved = false; });
      window.addEventListener("mousemove", function (e) {
        if (!down) return;
        var dx = e.clientX - down.x, dy = e.clientY - down.y;
        if (!moved && Math.abs(dx) + Math.abs(dy) < 4) return;
        moved = true; sc.classList.add("dragging");
        sc.scrollLeft = down.l - dx; sc.scrollTop = down.t - dy;
      });
      window.addEventListener("mouseup", function () { if (down) { down = null; sc.classList.remove("dragging"); save(); } });
      // A drag must not follow the link under the pointer.
      sc.addEventListener("click", function (e) { if (moved) { e.preventDefault(); e.stopPropagation(); moved = false; } }, true);
      sc.addEventListener("scroll", function () { clearTimeout(sc._t); sc._t = setTimeout(save, 150); });
    });
    document.querySelectorAll("select[data-autosubmit], input[type=checkbox][data-autosubmit]").forEach(function (s) {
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
      "rule-fix": "Rule Passed with Code Fix",
      "model-fix": "Rule updated by Tomosu Agent",
      "guidance": "Rule Passed with Guidance",
      "model-found": "New rule discovered by Tomosu Agent",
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

// Scans run on the engine, so they keep going while you read something
// else. A small window at the bottom right shows each one: what it is
// doing and how far it has got, then how many findings it found. Scan
// buttons start a scan without leaving the page. Other slow actions (Auto
// Fix, Apply plan: forms marked data-task-form) run the same way as
// background tasks, listed in the same window with a link to their result;
// a person still on the page that started one is taken to the result.
(function () {
  "use strict";
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  ready(function () {
    var box = document.createElement("div");
    box.className = "scanjobs"; box.hidden = true;
    box.setAttribute("aria-live", "polite");
    document.body.appendChild(box);
    var jobs = {}, tasks = {}, buttons = {}, timer = null, hiddenKey = "scan-jobs-hidden", originKey = "task-origins";
    function origins() { try { return JSON.parse(sessionStorage.getItem(originKey) || "{}"); } catch (e) { return {}; } }
    function setOrigin(id, path) { try { var o = origins(); o[id] = path; sessionStorage.setItem(originKey, JSON.stringify(o)); } catch (e) {} }
    // here is this page without the one-off result notes, to tell whether
    // the person is still where they started a task.
    function here() {
      var q = new URLSearchParams(location.search);
      ["problem", "done", "na", "nr", "skipped", "pr", "prnote"].forEach(function (k) { q.delete(k); });
      var qs = q.toString();
      return location.pathname + (qs ? "?" + qs : "");
    }
    function unhide(id) { try { sessionStorage.setItem(hiddenKey, JSON.stringify(hidden().filter(function (x) { return x !== id; }))); } catch (e) {} }
    function setBusy(b, on) {
      if (!b) return;
      if (on) {
        if (b.classList.contains("busy")) return;
        b.dataset.idle = b.textContent; b.classList.add("busy"); b.setAttribute("aria-busy", "true"); b.disabled = true;
        if (b.getAttribute("data-busy")) b.textContent = b.getAttribute("data-busy");
      } else {
        b.classList.remove("busy"); b.removeAttribute("aria-busy"); b.disabled = false;
        if (b.dataset.idle) b.textContent = b.dataset.idle;
      }
    }
    function key(repo, branch) { return repo + "@" + branch; }
    function hidden() { try { return JSON.parse(sessionStorage.getItem(hiddenKey) || "[]"); } catch (e) { return []; } }
    function hide(ids) { try { sessionStorage.setItem(hiddenKey, JSON.stringify(hidden().concat(ids))); } catch (e) {} }
    function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
    function bar(row, pct) {
      var b = el("div", "sj-bar"), fill = el("div", "sj-fill");
      fill.style.width = pct + "%";
      b.setAttribute("role", "progressbar"); b.setAttribute("aria-valuemin", "0"); b.setAttribute("aria-valuemax", "100"); b.setAttribute("aria-valuenow", String(pct));
      b.appendChild(fill); row.appendChild(b);
    }
    function link(parent, href, text) { var a = el("a", "", text); a.href = href; parent.appendChild(a); }
    function render() {
      var ids = Object.keys(jobs).filter(function (id) { return hidden().indexOf(id) < 0; });
      var tids = Object.keys(tasks).filter(function (id) { return hidden().indexOf("t:" + id) < 0; });
      box.hidden = ids.length === 0 && tids.length === 0;
      box.textContent = "";
      if (!ids.length && !tids.length) return;
      var running = ids.filter(function (id) { return !jobs[id].done; }).length;
      var runningTasks = tids.filter(function (id) { return !tasks[id].done; }).length;
      var head = el("div", "sj-head");
      var title;
      if (!tids.length) title = running ? "Scanning " + running + (running === 1 ? " branch" : " branches") : "Scans finished";
      else if (running + runningTasks) title = (running + runningTasks) + " running";
      else title = "Finished";
      head.appendChild(el("strong", "", title));
      var close = el("button", "sj-close", "×");
      close.type = "button"; close.title = "Hide finished items"; close.setAttribute("aria-label", "Hide finished items");
      close.addEventListener("click", function () {
        hide(ids.filter(function (id) { return jobs[id].done; }).concat(tids.filter(function (id) { return tasks[id].done; }).map(function (id) { return "t:" + id; })));
        render();
      });
      head.appendChild(close);
      box.appendChild(head);
      tids.sort(function (a, b) { return tasks[a].at < tasks[b].at ? 1 : -1; }).forEach(function (id) {
        var t = tasks[id], row = el("div", "sj-row" + (t.error ? " bad" : t.done ? " ok" : ""));
        row.setAttribute("data-task", id);
        var top = el("div", "sj-top");
        top.appendChild(el("span", "sj-name", t.label));
        top.appendChild(el("span", "sj-pct", t.error ? "failed" : (t.done ? 100 : t.pct || 0) + "%"));
        row.appendChild(top);
        bar(row, t.error || t.done ? 100 : (t.pct || 0));
        var note = el("div", "sj-note");
        if (t.error) note.textContent = t.error;
        else if (t.done) {
          note.textContent = (t.note || "Finished") + " · ";
          if (t.link) link(note, t.link, t.link_text || "View");
          if (t.pr) { note.appendChild(document.createTextNode(" · ")); link(note, t.pr, "Pull request"); }
        } else note.textContent = (t.step || "Starting") + "…";
        row.appendChild(note);
        box.appendChild(row);
      });
      ids.sort(function (a, b) { return jobs[a].at < jobs[b].at ? 1 : -1; }).forEach(function (id) {
        var j = jobs[id], row = el("div", "sj-row" + (j.error ? " bad" : j.done ? " ok" : ""));
        var top = el("div", "sj-top");
        top.appendChild(el("span", "sj-name", j.repo + " @ " + j.branch));
        top.appendChild(el("span", "sj-pct", j.error ? "failed" : (j.done ? 100 : j.pct || 0) + "%"));
        row.appendChild(top);
        var bar = el("div", "sj-bar"), fill = el("div", "sj-fill"), pct = j.error || j.done ? 100 : (j.pct || 0);
        fill.style.width = pct + "%";
        bar.setAttribute("role", "progressbar"); bar.setAttribute("aria-valuemin", "0"); bar.setAttribute("aria-valuemax", "100"); bar.setAttribute("aria-valuenow", String(pct));
        bar.appendChild(fill); row.appendChild(bar);
        var note = el("div", "sj-note");
        if (j.error) note.textContent = j.error;
        else if (j.done) {
          note.textContent = j.findings == null ? "Finished · " : j.findings + (j.findings === 1 ? " finding · " : " findings · ");
          var a = el("a", "", "View"); a.href = "/findings?repo=" + encodeURIComponent(j.repo) + "&branch=" + encodeURIComponent(j.branch); note.appendChild(a);
        } else note.textContent = (j.stage || "Starting") + (j.assist ? " · with the model" : "") + "…";
        row.appendChild(note);
        box.appendChild(row);
      });
    }
    function refreshList() {
      if (location.pathname !== "/scan") return;
      fetch(location.href, { credentials: "same-origin" }).then(function (r) { return r.text(); }).then(function (html) {
        var doc = new DOMParser().parseFromString(html, "text/html");
        ["scanned-list", "scanned-pager"].forEach(function (id) {
          var now = document.getElementById(id), fresh = doc.getElementById(id);
          if (now && fresh) now.replaceWith(fresh);
        });
      }).catch(function () {});
    }
    function getJSON(u) {
      return fetch(u, { credentials: "same-origin", headers: { Accept: "application/json" } })
        .then(function (r) { return r.ok ? r.json() : null; }).catch(function () { return null; });
    }
    function applyTasks(td) {
      if (!td) return;
      var fresh = {}, go = "";
      (td.tasks || []).forEach(function (t) { fresh[t.id] = t; });
      Object.keys(fresh).forEach(function (id) {
        var t = fresh[id], before = tasks[id];
        if (t.done && before && !before.done) {
          var o = origins()[id];
          if (!t.error && t.link && o && o === here()) go = t.link;
          else setBusy(buttons[id], false);
        }
        tasks[id] = t;
      });
      Object.keys(tasks).forEach(function (id) { if (!fresh[id] && id.indexOf("local-") !== 0) delete tasks[id]; });
      if (go) location.href = go;
    }
    function poll() {
      timer = null;
      Promise.all([getJSON("/api/scans"), getJSON("/api/tasks")])
        .then(function (both) {
          applyTasks(both[1]);
          var d = both[0];
          if (!d) { render(); return; }
          var now = {};
          (d.running || []).forEach(function (s) { var k = key(s.repo, s.branch); now[k] = true; var j = jobs[k] || {}; s.done = false; s.error = j.pending ? "" : j.error; jobs[k] = s; });
          var finished = false;
          Object.keys(jobs).forEach(function (k) {
            var j = jobs[k];
            if (j.done || j.pending || now[k]) return;
            // No longer running: it finished. Find what it left.
            var sc = (d.scans || []).filter(function (x) { return key(x.repo, x.branch) === k; })[0];
            j.done = true; finished = true;
            if (sc && new Date(sc.at) >= new Date(j.at) - 1000) j.findings = (sc.critical || 0) + (sc.high || 0) + (sc.low || 0) || sc.Critical + sc.High + sc.Low;
            else j.error = "The scan did not finish; see Audit for why.";
          });
          if (finished) refreshList();
          render();
        })
        .catch(function () {})
        .then(function () {
          var busy = Object.keys(jobs).some(function (k) { return !jobs[k].done; }) || Object.keys(tasks).some(function (k) { return !tasks[k].done; });
          timer = setTimeout(poll, busy ? 1000 : 8000);
        });
    }
    function kick() { if (timer) clearTimeout(timer); timer = setTimeout(poll, 200); }
    document.querySelectorAll("form[data-scan-form]").forEach(function (f) {
      f.addEventListener("submit", function (ev) {
        if (ev.defaultPrevented) return;
        ev.preventDefault();
        var fd = new FormData(f);
        fd.set("format", "json");
        var btns = f.querySelectorAll("button");
        Array.prototype.forEach.call(btns, function (b) { b.disabled = true; });
        var k = key(fd.get("repo") || "", fd.get("branch") || "");
        fetch(f.action, { method: "POST", body: new URLSearchParams(fd), credentials: "same-origin", headers: { Accept: "application/json" } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
          .then(function (res) {
            Array.prototype.forEach.call(btns, function (b) { b.disabled = false; });
            var j = res.j || {};
            if (j.repo) k = key(j.repo, j.branch || "");
            if (!res.ok) jobs[k] = { repo: fd.get("repo") || "", branch: fd.get("branch") || "", done: true, error: j.error || j.message || "The scan could not start.", at: new Date().toISOString() };
            else jobs[k] = { repo: j.repo, branch: j.branch, at: new Date().toISOString(), pct: 0, stage: "Starting", assist: j.assist };
            try { sessionStorage.setItem(hiddenKey, JSON.stringify(hidden().filter(function (x) { return x !== k; }))); } catch (e) {}
            render(); kick();
          })
          .catch(function () { Array.prototype.forEach.call(btns, function (b) { b.disabled = false; }); f.submit(); });
      });
    });
    // data-confirm asks before a form is sent (inline handlers are blocked
    // by the Content-Security-Policy). Capture phase: it runs before the
    // background-task handler below, which skips a prevented submit.
    document.addEventListener("submit", function (ev) {
      var f = ev.target, msg = f && f.getAttribute && f.getAttribute("data-confirm");
      // Settings: turning Tomosu Intelligence off asks first.
      if (!msg && f && f.querySelectorAll) {
        Array.prototype.forEach.call(f.querySelectorAll("select[data-off-warn]"), function (sel) {
          if (!msg && sel.getAttribute("data-was") === "true" && sel.value === "false") msg = sel.getAttribute("data-off-warn");
        });
      }
      if (msg && !window.confirm(msg)) { ev.preventDefault(); ev.stopImmediatePropagation(); }
    }, true);
    document.querySelectorAll("form[data-task-form]").forEach(function (f) {
      f.addEventListener("submit", function (ev) {
        if (ev.defaultPrevented) return;
        ev.preventDefault();
        var fd = new FormData(f);
        fd.set("format", "json");
        fd.set("background", "1");
        var b = ev.submitter || f.querySelector("button[type=submit], button:not([type])");
        setBusy(b, true);
        fetch(f.action, { method: "POST", body: new URLSearchParams(fd), credentials: "same-origin", headers: { Accept: "application/json" } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
          .then(function (res) {
            var t = res.j && res.j.task;
            if (!res.ok || !t) {
              setBusy(b, false);
              var id = "local-" + Date.now();
              tasks[id] = { id: id, label: (b && b.dataset.idle || "Action").trim(), done: true, error: (res.j && (res.j.error || res.j.message)) || "It could not start.", at: new Date().toISOString() };
              render();
              return;
            }
            tasks[t.id] = t; buttons[t.id] = b;
            setOrigin(t.id, here());
            unhide("t:" + t.id);
            render(); kick();
          })
          .catch(function () { setBusy(b, false); f.submit(); });
      });
    });
    poll();
  });
})();

// PRI charts on the Dashboard and the PRI page, from the engine's own
// history of the scores Tomosu cloud returned.
(function () {
  "use strict";
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  ready(function () {
    var src = document.getElementById("pri-data");
    if (!src || !window.Charts) return;
    var d = JSON.parse(src.textContent), C = window.Charts;
    function draw(id, f) { var e = document.getElementById(id); if (!e) return; var box = document.createElement("div"); e.appendChild(box); f(box); }
    var none = "The trend builds up as scores arrive (every change, and every few hours).";
    draw("c-pri-time", function (b) { C.line(b, d.days || [], d.time || [], { title: "PRI over time", max: 100, empty: none }); });
    draw("c-pri-services", function (b) { C.line(b, d.days || [], d.services || [], { title: "service PRI trends", max: 100, empty: "No service has a score yet (needs OpenTelemetry data linked to a code index)." }); });
    draw("c-pri-now", function (b) { C.stacked(b, (d.now || []).slice().sort(function (x, y) { return x.value - y.value; }), ["value"], { title: "PRI now", noLegend: true, empty: "No scores yet." }); });
    draw("c-pri-indices", function (b) { C.bars(b, d.indices || {}, { title: "indices", empty: "No index has data yet." }); });
    draw("c-pri-score", function (b) { C.line(b, d.days || [], d.time || [], { title: "score over time", max: 100, empty: none }); });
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

// Long text and long lists: text over a few lines shows
// "See more"; tables and card lists over a page show "Show more". Nothing is
// removed, only folded. Opt out with data-nofold on an element or a parent.
(function () {
  "use strict";
  function ready(f) { if (document.readyState !== "loading") f(); else document.addEventListener("DOMContentLoaded", f); }
  var SKIP = "pre, code, textarea, nav, header, .banner, .pagehead, form.autoform, .chart, .tableview, .dash, [data-nofold]";
  function skipped(el) { return el.closest(SKIP) !== null; }
  function toggleBtn(el) {
    var b = document.createElement("button");
    b.type = "button"; b.className = "seemore"; b.textContent = "See more";
    b.addEventListener("click", function () {
      var open = el.classList.toggle("open");
      b.textContent = open ? "See less" : "See more";
    });
    el.insertAdjacentElement("afterend", b);
  }
  function clamp(el) {
    if (el.dataset.folded) return;
    el.dataset.folded = "1";
    el.classList.add("clamp");
    if (el.scrollHeight <= el.clientHeight + 2) { el.classList.remove("clamp"); return; }
    toggleBtn(el);
  }
  // Long text in table cells and cards that has no controls of its own.
  function autoClamp(root) {
    root.querySelectorAll("main td, main .card > p, main .card > div.muted, main section > p, main li").forEach(function (el) {
      if (skipped(el) || el.closest(".clamp") || el.closest(".folded")) return;
      if ((el.textContent || "").trim().length < 220) return;
      if (el.querySelector("a, button, input, select, textarea, table, pre, form, .clamp")) return;
      if (el.tagName === "TD" || el.tagName === "LI") {
        var w = document.createElement("div");
        while (el.firstChild) w.appendChild(el.firstChild);
        el.appendChild(w);
        clamp(w);
      } else {
        clamp(el);
      }
    });
  }
  function moreBar(after, hidden, step, show) {
    var bar = document.createElement("div");
    bar.className = "showmore";
    var more = document.createElement("button");
    more.type = "button";
    var all = document.createElement("button");
    all.type = "button"; all.textContent = "Show all";
    function label() {
      var left = hidden().length;
      if (!left) { bar.remove(); return; }
      more.textContent = "Show more (" + left + " more)";
      all.style.display = left > step ? "" : "none";
    }
    more.addEventListener("click", function () { show(hidden().slice(0, step)); label(); });
    all.addEventListener("click", function () { show(hidden()); label(); });
    bar.appendChild(more); bar.appendChild(all);
    after.insertAdjacentElement("afterend", bar);
    label();
  }
  function fold(items, per, after) {
    if (items.length <= per + 2) return;
    items.slice(per).forEach(function (r) { r.classList.add("folded"); });
    moreBar(after, function () { return items.filter(function (r) { return r.classList.contains("folded"); }); }, per,
      function (rs) { rs.forEach(function (r) { r.classList.remove("folded"); }); autoClamp(document); });
  }
  // Tables over a page: the ones a pager already cuts are left alone.
  function autoTables(root) {
    root.querySelectorAll("main table").forEach(function (t) {
      if (skipped(t) || t.dataset.foldedRows) return;
      var box = t.closest(".card") || t;
      var next = box.nextElementSibling;
      if (next && next.classList.contains("pager")) return;
      t.dataset.foldedRows = "1";
      var rows = Array.prototype.filter.call(t.querySelectorAll("tr"), function (r) {
        return r.closest("table") === t && !r.querySelector("th");
      });
      fold(rows, parseInt(t.getAttribute("data-page"), 10) || 10, box);
    });
  }
  // Lists of cards: more than 8 cards side by side in one container.
  function autoCards(root) {
    root.querySelectorAll("main *").forEach(function (box) {
      if (skipped(box) || box.dataset.foldedCards) return;
      var cards = Array.prototype.filter.call(box.children, function (c) { return c.classList.contains("card") && !c.classList.contains("table"); });
      if (cards.length <= 8) return;
      box.dataset.foldedCards = "1";
      fold(cards, parseInt(box.getAttribute("data-page"), 10) || 6, box);
    });
  }
  ready(function () {
    document.querySelectorAll(".clamp").forEach(function (el) {
      if (el.dataset.folded) return;
      el.dataset.folded = "1";
      if (el.scrollHeight > el.clientHeight + 2) toggleBtn(el);
    });
    autoTables(document);
    autoCards(document);
    autoClamp(document);
  });
})();
