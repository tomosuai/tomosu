// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// spacingCSS keeps text, buttons and cards from touching or overlapping:
// headings and forms inside table cards get the same
// inset as the table, and button labels never wrap or spill out. Appended
// last so it applies across every page.
const spacingCSS = `
.idxtest{display:flex;gap:12px;align-items:center;flex-wrap:wrap;padding:12px 14px;border-top:1px solid var(--line)}.idxtest .muted{font-size:12px;flex:1 1 280px}
.card.table>h2,.card.table>h3,.card.table>h4{padding:12px 18px 6px;margin:0!important}
.card.table>form,.card.table>p,.card.table>.pager,.card.table>a.btn,.card.table>button{margin:12px 18px 16px}
button,.btn,a.btn,.ib,.gtbtns .ib{white-space:nowrap;flex-shrink:0}
.gtools{flex-wrap:wrap}
.pagehead{flex-wrap:wrap;row-gap:10px}
.sthead{flex-wrap:wrap;row-gap:4px}
.tiles .tile span{overflow-wrap:anywhere}
`
