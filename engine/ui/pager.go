// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"net/url"
	"strconv"
)

// Pager is one page of a long list.
type Pager struct {
	Page, Pages, Per, Total, From, To int
	// Prev and Next are links to the neighbouring pages ("" at the ends).
	Prev, Next string
	// Links are the page numbers to show (0 means a gap).
	Links []PageLink
}

// PageLink is one numbered link.
type PageLink struct {
	N    int
	Href string
	On   bool
}

// paginate cuts n items into pages of per, reading the page number from
// q[param] and keeping the other query values in the links.
func paginate(q url.Values, param string, n, per int) Pager {
	if param == "" {
		param = "page"
	}
	pages := (n + per - 1) / per
	page, _ := strconv.Atoi(q.Get(param))
	if page < 1 {
		page = 1
	}
	if pages > 0 && page > pages {
		page = pages
	}
	p := Pager{Page: page, Pages: pages, Per: per, Total: n, From: (page - 1) * per, To: min(page*per, n)}
	if p.From > n {
		p.From = n
	}
	link := func(k int) string {
		v := url.Values{}
		for key, vals := range q {
			v[key] = append([]string{}, vals...)
		}
		v.Del("done")
		v.Del("problem")
		if k <= 1 {
			v.Del(param)
		} else {
			v.Set(param, strconv.Itoa(k))
		}
		if s := v.Encode(); s != "" {
			return "?" + s
		}
		return "?"
	}
	if page > 1 {
		p.Prev = link(page - 1)
	}
	if page < pages {
		p.Next = link(page + 1)
	}
	last := 0
	for k := 1; k <= pages; k++ {
		if k == 1 || k == pages || (k >= page-2 && k <= page+2) {
			if last != 0 && k-last > 1 {
				p.Links = append(p.Links, PageLink{})
			}
			p.Links = append(p.Links, PageLink{N: k, Href: link(k), On: k == page})
			last = k
		}
	}
	return p
}

// pageOf returns the items of the current page.
func pageOf[T any](items []T, p Pager) []T {
	if p.From >= len(items) {
		return nil
	}
	return items[p.From:p.To]
}

const pagerHTML = `{{define "pager"}}{{if gt .Pages 1}}<nav class="pager" aria-label="Pages">{{if .Prev}}<a href="{{.Prev}}" rel="prev">‹ Previous</a>{{else}}<span class="off">‹ Previous</span>{{end}}
{{range .Links}}{{if eq .N 0}}<span class="gap">…</span>{{else if .On}}<span class="on" aria-current="page">{{.N}}</span>{{else}}<a href="{{.Href}}">{{.N}}</a>{{end}}{{end}}
{{if .Next}}<a href="{{.Next}}" rel="next">Next ›</a>{{else}}<span class="off">Next ›</span>{{end}}<span class="muted count">{{.From1}}–{{.To}} of {{.Total}}</span></nav>{{end}}{{end}}`

// From1 is the first item's number, counted from 1.
func (p Pager) From1() int { return p.From + 1 }
