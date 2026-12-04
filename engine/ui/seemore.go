// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// seeMoreCSS folds long text and long lists across the console:
// long text shows its first lines with "See more", and long
// tables and card lists show their first rows with "Show more". Nothing is
// removed; console.js only folds it until opened.
const seeMoreCSS = `
.clamp{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:var(--lines,3);overflow:hidden}
.clamp[data-lines="1"]{--lines:1}.clamp[data-lines="2"]{--lines:2}
.clamp.open{display:block;-webkit-line-clamp:unset;overflow:visible}
.seemore{background:none;border:0;padding:2px 0 0;margin:0;color:var(--accent,#2563eb);font:inherit;font-size:12.5px;cursor:pointer;box-shadow:none;min-height:0}
.seemore:hover{text-decoration:underline;background:none}
.folded{display:none!important}
.showmore{display:flex;justify-content:center;gap:12px;padding:10px 0 2px;font-size:13px}
.showmore button{background:none;border:1px solid var(--line,#e5e7eb);color:var(--fg,inherit);padding:5px 12px;border-radius:8px;font:inherit;font-size:13px;cursor:pointer;box-shadow:none}
.showmore button:hover{background:var(--hover,rgba(0,0,0,.04))}
`
