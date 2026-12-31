package viz

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
	"unicode"
)

// Dir is the direction of s by all its letters. dir="auto" goes by the first one, and "Goroutineهای زیاد" is
// Persian that opens with a Latin word.
func Dir(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.In(r, unicode.Arabic, unicode.Hebrew) && unicode.IsLetter(r) }) {
		return "rtl"
	}
	return "ltr"
}

// svgText writes one label; all its lines have the direction of the whole label.
func svgText(b *strings.Builder, x, y, lh float64, lines []string, class string) {
	dir := Dir(strings.Join(lines, ""))
	y0 := y - float64(len(lines)-1)*lh/2
	for i, l := range lines {
		fmt.Fprintf(b, `<text x="%.1f" y="%.1f" direction="%s" class="%s">%s</text>`, x, y0+float64(i)*lh, dir, class, html.EscapeString(l))
	}
}

func arrow(b *strings.Builder, x, y, dx, dy float64) {
	n := math.Hypot(dx, dy)
	dx, dy = dx/n, dy/n
	fmt.Fprintf(b, `<path class="head" d="M%.1f %.1fL%.1f %.1fL%.1f %.1fZ"/>`, x, y, x-dx*9-dy*4.5, y-dy*9+dx*4.5, x-dx*9+dy*4.5, y-dy*9-dx*4.5)
}

func svgOpen(b *strings.Builder, w, h float64, title string) {
	fmt.Fprintf(b, `<svg class="%s" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" role="img" aria-label="%s">`, fit(w), w, h, w, h, html.EscapeString(title))
}

// svg draws d with SVG attributes and classes only: the CSP blocks inline styles.
func (d *Diagram) svg(title string) string {
	boxes, routes, W, H := layout(d)
	var b strings.Builder
	svgOpen(&b, W, H, title)
	port := func(n *box, other *box, list []*box) float64 { // spread the lines along the side, in the order of where they go
		if n.node < 0 || len(list) < 2 {
			return n.x
		}
		l := append([]*box(nil), list...)
		sort.SliceStable(l, func(i, j int) bool { return l[i].x < l[j].x })
		for i, o := range l {
			if o == other {
				step := math.Min(26, (n.w-24)/float64(len(l)-1))
				return n.x + (float64(i)-float64(len(l)-1)/2)*step
			}
		}
		return n.x
	}
	for i, r := range routes {
		cls := "edge"
		if r.reversed {
			cls += " rev"
		}
		fmt.Fprintf(&b, `<g class="%s" data-id="%s"><path d="`, cls, html.EscapeString(d.Edges[i].ID))
		var x0, y0 float64
		for k := 1; k < len(r.pts); k++ {
			p, q := r.pts[k-1], r.pts[k]
			if k == 1 {
				x0, y0 = port(p, q, p.down), p.y+p.h/2
				fmt.Fprintf(&b, "M%.1f %.1f", x0, y0)
			}
			x1, y1 := q.x, q.y
			if k == len(r.pts)-1 {
				x1, y1 = port(q, p, q.up), q.y-q.h/2
			}
			m := (y0 + y1) / 2
			fmt.Fprintf(&b, "C%.1f %.1f %.1f %.1f %.1f %.1f", x0, m, x1, m, x1, y1)
			x0, y0 = x1, y1
		}
		b.WriteString(`"/>`)
		first, last := r.pts[0], r.pts[len(r.pts)-1]
		if r.reversed {
			arrow(&b, port(first, r.pts[1], first.down), first.y+first.h/2, 0, -1)
		} else {
			arrow(&b, x0, last.y-last.h/2, 0, 1)
		}
		for _, p := range r.pts {
			if p.node < 0 && p.label != nil {
				fmt.Fprintf(&b, `<rect class="lbg" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3"/>`, p.x-p.w/2, p.y-p.h/2, p.w, p.h)
				svgText(&b, p.x, p.y, labH, p.label, "lab")
			}
		}
		b.WriteString(`</g>`)
	}
	for _, x := range boxes {
		if x.node < 0 {
			continue
		}
		n := d.Nodes[x.node]
		rx := 4.0
		if n.Style == "state" {
			rx = x.h / 2
		}
		fmt.Fprintf(&b, `<g class="node %s" data-id="%s"><rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f"/>`, n.Style, html.EscapeString(n.ID), x.x-x.w/2, x.y-x.h/2, x.w, x.h, rx)
		svgText(&b, x.x, x.y, lineH, x.label, "")
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// fit: a slightly wide picture shrinks to a phone's width with its 13px labels still about 12px; a wider one scrolls.
func fit(w float64) string {
	if w <= 330 {
		return "fit"
	}
	return "wide"
}
