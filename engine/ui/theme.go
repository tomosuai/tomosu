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
.rcount{border-radius:9px 0 0 9px}
.rcount{flex:none;width:56px;display:flex;justify-content:center;padding-top:16px;font-weight:700;font-size:15px;color:#fff;background:var(--muted)}
.rcard.sev-critical .rcount{background:var(--bad)}.rcard.sev-high .rcount{background:#c77700}.rcard.sev-low .rcount{background:color-mix(in srgb,var(--muted) 70%,var(--card))}
.rmain{flex:1;min-width:0}
.rhead{display:flex;align-items:center;gap:10px;flex-wrap:wrap;padding:14px 16px 4px}
.rname{font-weight:650;font-size:16px;color:var(--fg);text-decoration:none}.rname:hover{text-decoration:underline}
.rtags{margin-left:auto;display:flex;gap:6px;flex-wrap:wrap;align-items:center}
.rtag{display:inline-flex;align-items:center;gap:4px;font-size:12px;color:var(--muted)}.rtag svg{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round;stroke-linejoin:round}
.rdesc{padding:2px 16px 12px;font-size:14px;color:var(--fg);max-width:90ch;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.rdesc.open{display:block}.rmoretext{padding:0 16px 10px;font-size:13px;background:none;border:0;color:var(--accent);cursor:pointer;justify-self:start}
.rlocs{border-top:1px solid var(--line)}
.loc{display:grid;grid-template-columns:minmax(0,1fr) auto 104px 104px;gap:14px;align-items:center;padding:9px 16px;border-top:1px solid var(--line)}
.loc .lstate{justify-self:start}.loc .icons{justify-content:flex-end}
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
@media (max-width:760px){.loc{grid-template-columns:1fr auto auto;}.lmeta{grid-column:1/-1;order:3}.rcount{width:40px}}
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
