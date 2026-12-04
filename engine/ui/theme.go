// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// modernCSS is the console's look: cooler neutrals, a dark menu that stays
// open on wide screens, page headers with a rule under them, panels with an
// icon, a title and a status badge, and rows of actions with one button
// each. It only restyles existing classes and adds new ones, so pages keep
// their markup, addresses and forms. It comes last in the stylesheet, so it
// wins over the older rules it replaces.
const modernCSS = `
:root{--bg:#f5f6f8;--fg:#1a1d21;--muted:#5d6672;--line:#e2e5ea;--card:#fff;--ok:#1d7a4c;--bad:#c0362c;--accent:#2d6bd8;--on-accent:#fff;--warn:#a35f00;
--side:#16181c;--side-fg:#b9c0ca;--side-hi:#262a31;--side-line:#2a2e35;--shadow:0 1px 2px rgba(16,24,40,.05),0 1px 3px rgba(16,24,40,.04)}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]){--bg:#111316;--fg:#e8eaed;--muted:#9aa3ae;--line:#2b3036;--card:#181b1f;--ok:#5cc28f;--bad:#f2867d;--accent:#7fa6ff;--on-accent:#0d1530;--warn:#f0b35a;
--side:#0c0d10;--side-fg:#a9b1bc;--side-hi:#1f232a;--side-line:#22262c;--shadow:0 1px 2px rgba(0,0,0,.3)}}
:root[data-theme=dark]{--bg:#111316;--fg:#e8eaed;--muted:#9aa3ae;--line:#2b3036;--card:#181b1f;--ok:#5cc28f;--bad:#f2867d;--accent:#7fa6ff;--on-accent:#0d1530;--warn:#f0b35a;
--side:#0c0d10;--side-fg:#a9b1bc;--side-hi:#1f232a;--side-line:#22262c;--shadow:0 1px 2px rgba(0,0,0,.3)}
body{font:15px/1.55 Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif;-webkit-font-smoothing:antialiased}
main{padding:28px 28px 56px}h1{font-size:24px;font-weight:650;letter-spacing:-.01em;margin:0 0 6px}
h2{font-size:15px;font-weight:650;margin:28px 0 10px}
.pagehead{padding-bottom:16px;margin:0 0 20px;border-bottom:1px solid var(--line)}.pagehead .sub{font-size:14px;line-height:1.55}
.card,.rows,.tile{border-radius:10px;box-shadow:var(--shadow)}
.tile b{font-weight:650}
button,.btn{font-weight:550;border-radius:7px;padding:8px 16px;transition:background .12s,border-color .12s,filter .12s;line-height:20px}
button:hover,.btn:hover{filter:brightness(.94)}button.secondary,.btn.secondary{background:var(--card);border-color:color-mix(in srgb,var(--accent) 55%,var(--line))}
button.secondary:hover,.btn.secondary:hover{filter:none;background:color-mix(in srgb,var(--accent) 7%,var(--card))}
button:focus-visible,.btn:focus-visible,a:focus-visible,input:focus-visible,select:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
input[type=text],input[type=password],select,textarea{border-radius:7px;background:var(--card)}
input[type=text]:focus,select:focus,textarea:focus{border-color:var(--accent)}
.banner{border-radius:10px;border:1px solid var(--line);border-left-width:4px;background:var(--card);box-shadow:var(--shadow)}
.banner.good{border-color:color-mix(in srgb,var(--ok) 35%,var(--line));border-left-color:var(--ok);background:color-mix(in srgb,var(--ok) 6%,var(--card))}
.banner.bad{border-color:color-mix(in srgb,var(--bad) 35%,var(--line));border-left-color:var(--bad);background:color-mix(in srgb,var(--bad) 6%,var(--card))}
.lockbar{background:color-mix(in srgb,var(--accent) 9%,var(--card))}
table th{font-size:12px;font-weight:600;text-transform:uppercase;letter-spacing:.04em;color:var(--muted)}
.chip,.tag{border-radius:999px}

/* The menu: dark, with the page's name highlighted. */
.side{background:var(--side);border-right:1px solid var(--side-line);color:var(--side-fg)}
.side:hover,.side:focus-within,html.pinned .side{box-shadow:4px 0 24px rgba(0,0,0,.18)}html.pinned .side{box-shadow:none}
.side .brand{color:#fff;padding:16px 14px 12px}
.side a.item{color:var(--side-fg);border-left:0;margin:1px 8px;padding:8px 10px;border-radius:7px;gap:12px}
.side a.item:hover{color:#fff;background:var(--side-hi)}
.side a.item.on{color:#fff;background:var(--side-hi);font-weight:600}
.side a.item.on svg{color:#8fb3ff}
.side .grp{border-top-color:var(--side-line);color:#7d8590;padding-left:18px}
.side .pin,.side .who{color:var(--side-fg)}.side .who a,.side .who button{color:#8fb3ff}
.side .who .dot{background:#3b6fe0;color:#fff}

/* Panels: an icon, a title and what it is for, and a status badge. */
.panel-head{display:flex;gap:14px;align-items:center;padding:0 0 14px;margin:0 0 6px;border-bottom:1px solid var(--line)}
.panel-head>div{flex:1;min-width:0}.panel-head h2{margin:0;font-size:16px}.panel-head .muted{font-size:13px}
.picon{flex:none;width:38px;height:38px;border-radius:9px;display:grid;place-items:center;background:color-mix(in srgb,var(--accent) 10%,var(--card));border:1px solid color-mix(in srgb,var(--accent) 25%,var(--line));color:var(--accent)}
.picon svg{width:20px;height:20px;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.picon.gh svg{fill:currentColor;stroke:none}
.pill{flex:none;display:inline-flex;align-items:center;gap:6px;font-size:12px;font-weight:600;border-radius:999px;padding:3px 10px;border:1px solid var(--line);color:var(--muted);background:var(--card);white-space:nowrap}
.pill::before{content:"";width:7px;height:7px;border-radius:50%;background:currentColor}
.pill.ok{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 35%,var(--line));background:color-mix(in srgb,var(--ok) 7%,var(--card))}
.pill.wait{color:var(--warn);border-color:color-mix(in srgb,var(--warn) 35%,var(--line));background:color-mix(in srgb,var(--warn) 7%,var(--card))}
.panel+.panel{margin-top:16px}

/* Rows of actions: icon, what and why, one button. */
.actrows{display:grid}
form.actrow,.actrow{display:flex;gap:14px;align-items:center;padding:14px 0;border-top:1px solid var(--line);margin:0}
.actrows>.actrow:first-child{border-top:0}
.actrow>div{flex:1;min-width:0}.actrow strong{display:block;font-weight:600}.actrow .muted{font-size:13px}
.actrow input[type=text]{margin-top:8px;width:min(100%,340px)}
.actrow button,.actrow .btn{flex:none}
.actrow.done strong{color:var(--muted);font-weight:500}.actrow.done .picon{color:var(--ok);background:color-mix(in srgb,var(--ok) 10%,var(--card));border-color:color-mix(in srgb,var(--ok) 25%,var(--line))}
.actrow.done{padding:9px 0}.actrow.done .picon{width:30px;height:30px}.actrow.done .picon svg{width:16px;height:16px}
.actrow.done strong{display:inline}.actrow.done .muted{margin-left:8px}
td:has(>a>.sev){white-space:nowrap}
select.fixedsel{width:260px;max-width:100%}
.restartbar{position:sticky;top:0;z-index:16;display:flex;gap:12px;align-items:center;justify-content:center;flex-wrap:wrap;padding:8px 16px;font-size:14px;background:color-mix(in srgb,var(--warn) 12%,var(--card));border-bottom:1px solid color-mix(in srgb,var(--warn) 35%,var(--line))}
.restartbar form{margin:0}
/* Code page: one card per rule. */
.cardshead{display:flex;align-items:baseline;gap:8px;margin:14px 0 10px;font-size:15px}
.rcards{display:grid;gap:14px}
.rcard{display:flex;background:var(--card);border:1px solid var(--line);border-radius:10px;box-shadow:var(--shadow);position:relative}
.rcard:has(details.pop[open]){z-index:20}
.rmain{flex:1;min-width:0}
.rhead{display:flex;align-items:center;gap:10px;flex-wrap:wrap;padding:14px 16px 4px}
.rname{font-weight:650;font-size:16px;color:var(--fg);text-decoration:none}.rname:hover{text-decoration:underline}
.rtags{margin-left:auto;display:flex;gap:6px;flex-wrap:wrap;align-items:center}
.rtag{display:inline-flex;align-items:center;gap:4px;font-size:12px;color:var(--muted)}.rtag svg{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round;stroke-linejoin:round}
.rdesc{padding:2px 16px 12px;font-size:14px;color:var(--fg);max-width:90ch;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.rdesc.open{display:block}.rmoretext{padding:0 16px 10px;font-size:13px;background:none;border:0;color:var(--accent);cursor:pointer;justify-self:start}
.rlocs{border-top:1px solid var(--line)}
.loc{display:grid;grid-template-columns:minmax(0,1fr) auto minmax(104px,auto) auto;gap:14px;align-items:center;padding:9px 16px;border-top:1px solid var(--line)}
.loc .lstate{justify-self:start;flex-wrap:wrap;row-gap:4px;min-width:0}.loc .icons{justify-content:flex-end}
.rlocs>.loc:first-child{border-top:0}.loc:hover{background:color-mix(in srgb,var(--accent) 4%,transparent)}
.lwhere{min-width:0;display:flex;gap:8px;align-items:baseline;overflow:hidden}
.lfile{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:13px;color:var(--accent);text-decoration:none;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.lwhere .muted{font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.lmeta{display:flex;gap:14px;font-size:13px;color:var(--muted);white-space:nowrap}.lmeta span{display:inline-flex;gap:5px;align-items:center}
.lmeta svg{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.lstate .pill{text-transform:capitalize}.pill.open{color:var(--accent);border-color:color-mix(in srgb,var(--accent) 35%,var(--line));background:color-mix(in srgb,var(--accent) 7%,var(--card))}
.loc.done{opacity:.75}
.rmore>summary{cursor:pointer;padding:10px 16px;border-top:1px solid var(--line);color:var(--accent);font-size:14px;list-style:none}.rmore>summary::-webkit-details-marker{display:none}
.rmore>summary::before{content:"⌄ ";}.rmore[open]>summary{display:none}
.prstrip{display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin:8px 0 4px;font-size:13px}
.prlabel{display:inline-flex;gap:6px;align-items:center;color:var(--muted);margin-right:2px}
.prchip{display:inline-flex;gap:4px;align-items:center;border:1px solid var(--line);border-radius:999px;padding:2px 10px;text-decoration:none;color:var(--fg);background:var(--card)}
.prchip:hover{border-color:var(--accent)}
button.linkbtn{background:none;border:0;padding:2px 4px;color:var(--accent);font-weight:500;font-size:13px}button.linkbtn:hover{text-decoration:underline;filter:none}
.prall{margin-left:auto;color:var(--muted);font-size:13px}
.prpanel{margin:8px 0 4px;padding:12px 16px}.prhead{display:flex;gap:10px;align-items:baseline;flex-wrap:wrap;margin-bottom:6px}.prhead strong{display:inline-flex;gap:6px;align-items:center}
.prrow{display:flex;gap:8px;align-items:center;flex-wrap:wrap;padding:6px 0;border-top:1px solid var(--line)}.prrow:first-of-type{border-top:0}.prname{margin-right:4px}
/* Pop-up after Accept or Reject. */
.toasts{position:fixed;top:16px;right:16px;z-index:60;display:grid;gap:8px;width:min(380px,calc(100vw - 32px))}
.toast{background:var(--card);border:1px solid var(--line);border-left:4px solid var(--ok);border-radius:10px;box-shadow:0 8px 28px rgba(0,0,0,.18);padding:10px 14px;font-size:14px;display:flex;gap:10px;align-items:flex-start;animation:toastin .15s ease-out}
.toast.bad{border-left-color:var(--bad)}.toast a{font-weight:600}.toast button{margin-left:auto;background:none;border:0;color:var(--muted);padding:0 2px;font-size:18px;line-height:1}
@keyframes toastin{from{transform:translateY(-6px);opacity:0}to{transform:none;opacity:1}}
@media (max-width:760px){.loc{grid-template-columns:1fr auto auto;}.lmeta{grid-column:1/-1;order:3}}
details.cellmore>summary{cursor:pointer;color:var(--accent);font-family:inherit;white-space:nowrap}details.cellmore[open]>summary{margin-bottom:4px}details.cellmore div{padding:1px 0}
a.tile{color:inherit;text-decoration:none}a.tile:hover{border-color:var(--accent)}
.actnote{font-size:13px;color:var(--muted);padding-top:12px;border-top:1px solid var(--line)}
.ghstatus .ghrow{padding:10px 0}.ghstatus .ghrow+.ghrow{border-top:1px solid var(--line)}
.ghstatus .ghstep.ok{background:var(--ok);border-color:var(--ok)}
.recommend{margin:0 0 20px}.recommend .panel-head{border-bottom:0;padding-bottom:4px}
.recommend .progress{flex:none;font-size:13px;color:var(--muted)}
/* Grids never ask for more than the screen has. */
.tiles{grid-template-columns:repeat(auto-fit,minmax(min(150px,100%),1fr))}.grid2{grid-template-columns:repeat(auto-fit,minmax(min(280px,100%),1fr))}
main{min-width:0}.filters select,.repopicker select{max-width:100%;min-width:0}
@media (max-width:640px){.tiles{grid-template-columns:repeat(2,minmax(0,1fr))}.lockbar{font-size:13px}.panel-head{flex-wrap:wrap}main{padding:20px 16px 48px}form.actrow,.actrow{flex-wrap:wrap}.actrow button,.actrow .btn{width:100%}}
`

// polishCSS refines modernCSS: calmer surfaces and spacing, sentence-case
// table headers with roomy rows everywhere, a clearer active menu item,
// tinted severity on finding cards, and two dashboard cards to a row. Like
// modernCSS it only restyles existing classes, so markup, addresses, text
// and forms are unchanged. It comes last, after modernCSS.
const polishCSS = `/* Polish: a calmer, more spacious look. Only restyles existing classes, so
   markup, addresses and forms stay as they are. Rules that must beat a
   page's own stylesheet are prefixed with "html body". */
:root{--bg:#f6f7f9;--fg:#14171c;--muted:#5b6472;--line:#e4e7ec;--line2:#eef0f3;--card:#fff;--accent:#2f6bea;--accent-soft:color-mix(in srgb,var(--accent) 9%,var(--card));
--r:12px;--r-sm:8px;--shadow:0 1px 2px rgba(16,24,40,.04),0 1px 1px rgba(16,24,40,.02);--shadow-hi:0 6px 24px -8px rgba(16,24,40,.18),0 2px 6px -2px rgba(16,24,40,.06);
--side:#0f1115;--side-fg:#a8b0bc;--side-hi:#1c2027;--side-line:#20242b}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]){--bg:#0e1013;--fg:#e9ebee;--muted:#98a1ad;--line:#262a31;--line2:#1d2026;--card:#15181c;--accent:#7ea3ff;
--shadow:0 1px 2px rgba(0,0,0,.35);--shadow-hi:0 10px 30px -10px rgba(0,0,0,.6);--side:#0a0b0e;--side-hi:#1a1d23;--side-line:#1c1f25}}
:root[data-theme=dark]{--bg:#0e1013;--fg:#e9ebee;--muted:#98a1ad;--line:#262a31;--line2:#1d2026;--card:#15181c;--accent:#7ea3ff;
--shadow:0 1px 2px rgba(0,0,0,.35);--shadow-hi:0 10px 30px -10px rgba(0,0,0,.6);--side:#0a0b0e;--side-hi:#1a1d23;--side-line:#1c1f25}
html{scroll-behavior:smooth}
body{font-size:14.5px;line-height:1.55;font-feature-settings:"cv11","ss01";text-rendering:optimizeLegibility}
::selection{background:color-mix(in srgb,var(--accent) 22%,transparent)}
main{padding:32px 36px 64px}
/* No entrance animation on main: the menu is drawn inside main, and any
   transform on main pulls the fixed menu into the page while it runs.
   Moving between pages swaps them in place instead of repainting blank. */
@view-transition{navigation:auto}
::view-transition-old(root),::view-transition-new(root){animation-duration:.12s}
@media (prefers-reduced-motion:reduce){::view-transition-old(root),::view-transition-new(root){animation:none}}
h1{font-size:26px;font-weight:700;letter-spacing:-.022em;line-height:1.2}
h2{font-size:15.5px;font-weight:650;letter-spacing:-.01em;margin:32px 0 12px}
h3{letter-spacing:-.005em}
a{text-underline-offset:2px;text-decoration-thickness:1px}
code,.code{font-size:.92em}

/* Page header: title, a quiet line of what it is, actions on the right. */
.pagehead{padding-bottom:20px;margin:0 0 24px;border-bottom:1px solid var(--line)}
.pagehead .sub{font-size:14.5px;color:var(--muted);max-width:78ch}
.pagehead a:not(.btn){text-decoration:none;font-weight:550;font-size:14px}.pagehead a:not(.btn):hover{text-decoration:underline}

/* Surfaces. */
.card,.rows,.tile,.rcard,.banner,.panel{border-radius:var(--r);border-color:var(--line);box-shadow:var(--shadow)}
.card{padding:20px}.card.table{padding:6px 0 0}.card.table>table{margin:0}
.card.table>.muted,.card.table>span.muted{display:block;padding:14px 18px 18px}

/* Figures: big number, small label, a lift on the ones you can click. */
html body .tiles{gap:12px;grid-template-columns:repeat(auto-fit,minmax(min(128px,100%),1fr))}
.tile{padding:16px 18px;transition:border-color .15s,box-shadow .15s,transform .15s}
.tile b{font-size:26px;font-weight:700;letter-spacing:-.02em;line-height:1.15}
.tile span{font-size:12.5px;line-height:1.4;display:block;margin-top:4px}
a.tile:hover{transform:translateY(-1px);box-shadow:var(--shadow-hi)}

/* Tables everywhere: sentence-case headers on a quiet band, roomy rows. */
table{font-size:13.5px}
html body table th{text-transform:none;letter-spacing:0;font-size:12.5px;font-weight:550;color:var(--muted);background:color-mix(in srgb,var(--bg) 55%,var(--card));padding:9px 12px;border-bottom:1px solid var(--line);white-space:nowrap}
html body table td{padding:11px 12px;border-bottom:1px solid var(--line2)}
html body table tr:last-child td{border-bottom:0}
html body table th:first-child,html body table td:first-child{padding-left:18px}html body table th:last-child,html body table td:last-child{padding-right:18px}
html body table tr:hover>td{background:color-mix(in srgb,var(--accent) 3.5%,transparent)}
html body .card.table table th:first-child{border-top-left-radius:0}
html body table.inner th{background:none;padding:6px 10px}html body table.inner td{padding:6px 10px}

/* Buttons and fields. */
main button,main .btn{border-radius:var(--r-sm);font-weight:560}
button.secondary,.btn.secondary{border-color:var(--line);color:var(--fg)}
button.secondary:hover,.btn.secondary:hover{border-color:color-mix(in srgb,var(--accent) 45%,var(--line));background:var(--accent-soft)}
main button:active,main .btn:active{transform:translateY(.5px)}
.btn.compact,button.compact{padding:4px 11px;font-size:13px}
input[type=text],input[type=password],input[type=email],input[type=number],input[type=search],select,textarea{border-radius:var(--r-sm);border:1px solid var(--line);transition:border-color .12s,box-shadow .12s}
input[type=text],input[type=password],input[type=email],input[type=number],input[type=search],select{min-height:36px}
input:focus,select:focus,textarea:focus{outline:none;border-color:var(--accent);box-shadow:0 0 0 3px color-mix(in srgb,var(--accent) 18%,transparent)}
label{font-size:13.5px}
.ib{border-radius:var(--r-sm);transition:color .12s,border-color .12s,background .12s}.ib:hover{background:var(--accent-soft)}

/* Chips, tags, pills: soft, rounded, consistent. */
.chip{border-radius:999px;border-color:var(--line);background:var(--card);font-size:12.5px}
.chips{gap:8px}
.pill{font-weight:600}

/* Banners: a tinted card with a coloured edge. */
.banner{padding:12px 16px;border-left-width:3px}
.lockbar{border-bottom:1px solid color-mix(in srgb,var(--accent) 18%,var(--line));font-size:13.5px}

/* The menu: deeper, with a clear active item. */
.side{background:var(--side)}
.side .brand{padding:18px 14px 14px;letter-spacing:-.01em}
.side a.item{border-radius:var(--r-sm);margin:1px 8px;padding:8px 10px;font-size:14px;transition:background .12s,color .12s}
.side a.item.on{background:color-mix(in srgb,var(--accent) 22%,var(--side));color:#fff;box-shadow:inset 2px 0 0 var(--accent)}
.side a.item.on svg{color:#a9c2ff}
.side .grp{font-size:10.5px;letter-spacing:.08em;margin-top:6px}

/* Severity: a thin coloured edge on finding cards and in the dashboard.s
   severity figures (red critical, amber high, grey low); no count block. */
:root{--sev-critical:var(--bad);--sev-high:#d97706;--sev-low:color-mix(in srgb,var(--muted) 55%,var(--card))}
html body .rcard{overflow:hidden}
html body .rcard.sev-critical{border-left:3px solid var(--sev-critical)}
html body .rcard.sev-high{border-left:3px solid var(--sev-high)}
html body .rcard.sev-low{border-left:3px solid var(--sev-low)}
html body .rcard{transition:box-shadow .15s}html body .rcard:hover{box-shadow:var(--shadow-hi)}
.rhead{padding:15px 18px 4px}.rdesc{padding:2px 18px 12px;color:color-mix(in srgb,var(--fg) 85%,var(--muted))}.loc{padding:10px 18px}

/* Panels and recommended actions. */
.panel-head h2{font-size:16px}
.picon{border-radius:10px}
.actrow{transition:background .12s}

/* Dashboard: two cards to a row, so each chart has room. */
html body .dash{grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}
@media (max-width:900px){html body .dash{grid-template-columns:minmax(0,1fr)}}
html body .chart{padding:20px 22px}
html body .chart h3{font-size:14px;font-weight:650;margin:0 0 14px}

/* Small screens. */
@media (max-width:640px){main{padding:20px 16px 48px}h1{font-size:22px}html body table td,html body table th{padding-left:10px;padding-right:10px}}
`

// featureCSS styles Auto Fix, the confidence pills, Reset filters, the
// "Why" cards on a finding's page and the larger logo in the menu. It
// comes last.
const featureCSS = `
html body .side .brand{padding:16px 11px 12px;gap:12px}
html body .side .brand svg{width:34px;height:34px}
html body .side .brand .label{font-size:19px;font-weight:700;letter-spacing:-.015em}
.confpill{display:inline-flex;align-items:center;justify-content:center;min-width:40px;height:22px;padding:0 7px;margin-right:8px;border-radius:999px;font-size:11.5px;font-weight:650;font-variant-numeric:tabular-nums;cursor:help;border:1px solid transparent;vertical-align:middle}
.confpill.high{color:var(--ok);background:color-mix(in srgb,var(--ok) 12%,transparent);border-color:color-mix(in srgb,var(--ok) 30%,transparent)}
.confpill.medium{color:var(--warn);background:color-mix(in srgb,var(--warn) 12%,transparent);border-color:color-mix(in srgb,var(--warn) 30%,transparent)}
.fixready{display:inline-block;font-size:11px;font-weight:600;padding:1px 7px;border-radius:6px;border:1px solid var(--line);color:var(--muted);vertical-align:middle;cursor:help;white-space:nowrap;margin-right:6px}.fixready.fr-ready{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 30%,transparent)}.fixready.fr-review{color:var(--fg)}
.wfactors li.base{color:var(--muted);list-style:none}
.confpill.low{color:var(--bad);background:color-mix(in srgb,var(--bad) 10%,transparent);border-color:color-mix(in srgb,var(--bad) 28%,transparent)}
.chips .confpill{margin-right:0}
html body .lstate{display:flex;align-items:center;justify-content:flex-end}
.resetf{font-size:13px;white-space:nowrap;margin-left:4px}
html body .cardshead{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.cardsgap{flex:1}
.fixhead{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}.fixhead h2{margin-bottom:8px}
form.autofix{margin:0}
html body button.afbtn{display:inline-flex;align-items:center;gap:7px;padding:8px 16px;border-radius:999px;border:0;color:#fff;font-weight:620;background:linear-gradient(135deg,#6d4aff,#2d6bd8);box-shadow:0 4px 14px -6px rgba(77,74,255,.6);cursor:pointer}
html body button.afbtn:hover{filter:brightness(1.07);transform:translateY(-1px)}
html body button.afbtn[disabled]{opacity:.45;cursor:not-allowed;transform:none;box-shadow:none}
button.afbtn svg{width:16px;height:16px;fill:currentColor;stroke:none}
html body button.bulkbtn{padding:8px 14px;border-radius:999px;font-weight:600;cursor:pointer;background:transparent;border:1px solid currentColor}
html body button.bulkbtn.accept{color:#1a7f4b}
html body button.bulkbtn.reject{color:#c0392b}
html body button.bulkbtn:hover{filter:brightness(1.1)}
html body button.bulkbtn[disabled]{opacity:.45;cursor:not-allowed}
form.bulk,span.bulk{margin-left:8px}
@media (prefers-color-scheme:dark){html body button.bulkbtn.accept{color:#4cc38a}html body button.bulkbtn.reject{color:#ff7b6b}}
.afsum{display:flex;gap:12px;flex-wrap:wrap;margin:6px 0 14px}
.afk{display:flex;align-items:baseline;gap:8px;padding:12px 18px;border-radius:12px;background:var(--card);border:1px solid var(--line)}
.afk b{font-size:24px;font-variant-numeric:tabular-nums}.afk span{color:var(--muted);font-size:13px}
.afk.accept b{color:var(--ok)}.afk.reject b{color:var(--bad)}.afk.leave b{color:var(--muted)}
.afact{display:inline-block;padding:2px 9px;border-radius:999px;font-size:12px;font-weight:650;white-space:nowrap;border:1px solid var(--line)}
.afact.accept{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 40%,transparent);background:color-mix(in srgb,var(--ok) 10%,transparent)}
.afact.reject{color:var(--bad);border-color:color-mix(in srgb,var(--bad) 40%,transparent);background:color-mix(in srgb,var(--bad) 8%,transparent)}
.afact.leave{color:var(--muted)}
table.afplan td{vertical-align:top}table.afplan input[type=checkbox]{width:16px;height:16px;min-height:0;accent-color:var(--accent)}
table.afplan tr.af-leave td{opacity:.8}
.afapply{display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin-top:14px}
.whygrid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(300px,100%),1fr));gap:14px;margin:4px 0 14px}
.wcard{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:16px 18px;display:flex;flex-direction:column;gap:10px;min-width:0}
.wcard header{display:flex;align-items:center;gap:10px}
.wcard h3{margin:0;font-size:13px;font-weight:650;color:var(--muted);text-transform:uppercase;letter-spacing:.04em}
.wicon{width:30px;height:30px;border-radius:9px;display:grid;place-items:center;flex:none;background:color-mix(in srgb,var(--accent) 12%,transparent);color:var(--accent)}
.wicon svg{width:17px;height:17px;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.wicon.prod{background:color-mix(in srgb,var(--bad) 11%,transparent);color:var(--bad)}
.wicon.risk{background:color-mix(in srgb,var(--warn) 13%,transparent);color:var(--warn)}
.wicon.fix,.wicon.record{background:color-mix(in srgb,var(--ok) 12%,transparent);color:var(--ok)}
.wicon.agent{background:color-mix(in srgb,#6d4aff 14%,transparent);color:#7a5cff}
.wlead{margin:0;font-size:15px;font-weight:560;line-height:1.45;overflow-wrap:anywhere}
.wnote{margin:-4px 0 0;font-size:13px;color:var(--muted);line-height:1.45}
.muted-card .wlead{color:var(--muted);font-weight:450}
.wmeter .wbar{height:8px;border-radius:999px;background:color-mix(in srgb,var(--muted) 16%,transparent);overflow:hidden}
.wmeter .wbar span{display:block;height:100%;border-radius:999px;background:var(--accent)}
.wmeter.high .wbar span{background:var(--ok)}.wmeter.medium .wbar span{background:var(--warn)}.wmeter.low .wbar span{background:var(--bad)}
.wml{display:flex;justify-content:space-between;gap:8px;font-size:12px;color:var(--muted);margin-top:5px}.wml b{color:var(--fg);font-variant-numeric:tabular-nums}
.wchips{display:flex;flex-wrap:wrap;gap:6px}
.wchips span{font-size:12px;padding:2px 8px;border-radius:999px;border:1px solid var(--line);color:var(--muted);overflow-wrap:anywhere}
.wcard ul{list-style:none;margin:0;padding:0;display:grid;gap:5px;font-size:13px}
.wticks li::before{content:"✓";color:var(--ok);font-weight:700;margin-right:7px}
.wwarns li::before{content:"!";display:inline-grid;place-items:center;width:15px;height:15px;border-radius:50%;background:color-mix(in srgb,var(--warn) 18%,transparent);color:var(--warn);font-size:11px;font-weight:800;margin-right:7px}
.wfactors li b{display:inline-block;min-width:30px;font-variant-numeric:tabular-nums}
.wfactors li.up b{color:var(--ok)}.wfactors li.down b{color:var(--bad)}
.wmore{margin-top:auto;font-size:13px;color:var(--muted)}
.wmore summary{cursor:pointer;color:var(--accent);font-weight:560;list-style:none}.wmore summary::-webkit-details-marker{display:none}
.wmore summary::after{content:" ▾"}.wmore[open] summary::after{content:" ▴"}
.wmore div{margin-top:4px;overflow-wrap:anywhere}
details.fulltrail{margin-top:4px}details.fulltrail summary{cursor:pointer;font-weight:600}
`

// priCSS styles the locked PRI preview (card, Runtime column, PRI page).
const priCSS = `
.pagehead.withpri{display:flex;align-items:flex-start;justify-content:space-between;gap:20px}
.svchead{display:flex;align-items:flex-start;justify-content:space-between;gap:20px;margin-bottom:8px}
a.pricard{display:flex;flex-direction:column;align-items:center;gap:5px;width:204px;flex:none;padding:12px 14px 12px;border:1px solid var(--line);border-radius:14px;background:var(--card);color:inherit;text-decoration:none;position:relative;transition:box-shadow .15s,transform .15s}
a.pricard:hover{box-shadow:0 8px 24px -14px rgba(0,0,0,.35);transform:translateY(-1px);text-decoration:none}
.pritop{display:flex;align-items:center;justify-content:space-between;width:100%}
.prititle{font-size:11.5px;font-weight:700;letter-spacing:.06em;color:var(--muted);text-transform:uppercase;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:140px}
.prifor{text-transform:none;letter-spacing:0;font-weight:550}
.prilock{display:grid;place-items:center;width:24px;height:24px;border-radius:50%;background:color-mix(in srgb,var(--muted) 14%,transparent);color:var(--muted)}
.prilock svg,.minilock{width:13px;height:13px;fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round}
.priwrap{position:relative;width:96px;height:96px}
.priring{width:96px;height:96px;display:block}
.pritrack{fill:none;stroke:color-mix(in srgb,var(--muted) 18%,transparent);stroke-width:10}
.priarc{fill:none;stroke-width:10;stroke-linecap:round;opacity:.55;filter:saturate(.7)}
.priarc.mini{stroke:#4caf6a;stroke-width:4;opacity:.6}
.pritrack{stroke-width:10}.primini .pritrack{stroke-width:4}
.pricenter{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:2px}
.priblur{filter:blur(6px);user-select:none;opacity:.75}
.pricenter b{font-size:30px;font-weight:600;line-height:1}
.priband{font-size:10.5px;letter-spacing:.12em;text-transform:uppercase;color:var(--muted);font-weight:650}
.pribands{display:flex;gap:4px;font-size:10.5px;font-weight:600}
.pribands span,.pribandlist li{padding:1px 6px;border-radius:999px;border:1px solid var(--line)}
.b-fragile{color:var(--bad)}.b-good{color:var(--warn)}.b-reliable{color:var(--ok)}
.pricta{font-size:12px;font-weight:620;color:var(--accent);white-space:nowrap}
.pripending{font-size:11.5px;color:var(--muted);text-align:center;line-height:1.35}
a.primini{position:relative;display:inline-grid;place-items:center;width:36px;height:36px;color:inherit;text-decoration:none}
a.primini svg:first-child{width:36px;height:36px;position:absolute;inset:0}
a.primini .priblur{font-size:11px;font-weight:700;filter:blur(2.5px)}
a.primini .minilock{position:absolute;right:-6px;bottom:-2px;width:14px;height:14px;padding:2px;border-radius:50%;background:var(--card);color:var(--muted);box-shadow:0 0 0 1px var(--line)}
.prigrid{display:grid;grid-template-columns:minmax(220px,260px) 1fr;gap:16px;align-items:start}
.pricardbig{display:grid;place-items:center;padding:18px}.pricardbig a.pricard{border:0;width:100%;pointer-events:none}
.prisign{display:flex;gap:10px;flex-wrap:wrap;margin:10px 0}
.btn.prigo{display:inline-flex;align-items:center;gap:8px;padding:9px 16px;border-radius:10px;border:1px solid var(--line);background:var(--card);color:var(--fg);font-weight:600;text-decoration:none}
.btn.prigo.github{background:#24292f;color:#fff;border-color:#24292f}
.btn.prigo[aria-disabled=true]{opacity:.5;cursor:not-allowed}
a.pricard.unlocked .priarc,a.pricard.pending .priarc{opacity:1;filter:none}
.priarc.live{stroke:var(--accent);opacity:1;filter:none}
.band-fragile .priarc.live{stroke:var(--bad)}.band-good .priarc.live{stroke:var(--warn)}.band-reliable .priarc.live{stroke:var(--ok)}
.pricard.unlocked .priband.b-fragile{color:var(--bad)}.pricard.unlocked .priband.b-good{color:var(--warn)}.pricard.unlocked .priband.b-reliable{color:var(--ok)}
.prilock.open{color:var(--ok);background:color-mix(in srgb,var(--ok) 14%,transparent)}
.pribands span.on{font-weight:760;background:color-mix(in srgb,currentColor 12%,transparent)}
.pricard.pending .prinone{color:var(--muted);font-weight:500}.pricard.pending .pricta{color:var(--muted);font-weight:500;white-space:normal;text-align:center}
a.primini .prinum{position:relative;font-size:11px;font-weight:700}
a.primini.pending .prinum{color:var(--muted);font-weight:500}
.prisign form{display:flex;gap:10px;flex-wrap:wrap;margin:0}
button.btn.prigo{cursor:pointer;font:inherit;font-weight:600}
.pribandlist{list-style:none;padding:0;display:flex;gap:8px;flex-wrap:wrap}
@media (max-width:760px){.pagehead.withpri,.svchead{flex-direction:column}.prigrid{grid-template-columns:1fr}}
`

// weekCSS styles the agent's This week cards.
const weekCSS = `
.weekgrid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(200px,100%),1fr));gap:12px;margin-bottom:8px}
.wkcard{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:14px 16px;display:flex;flex-direction:column;gap:4px}
.wkcard h3{margin:0;font-size:12px;font-weight:650;color:var(--muted);text-transform:uppercase;letter-spacing:.05em}
.wkcard b{font-size:28px;font-weight:650;font-variant-numeric:tabular-nums;line-height:1.1}
.wkcard p{margin:0;font-size:13px;color:var(--muted);line-height:1.45}
.wkcase{margin-top:auto;padding-top:6px;font-size:11.5px;color:var(--accent)}
.wkcard.hi{border-color:color-mix(in srgb,var(--accent) 45%,var(--line))}
`
