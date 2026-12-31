package viz

import (
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"unicode"
)

const (
	nodeFont = 15.0 // px, as in app.css
	edgeFont = 13.0
	labH     = 18.0
	lineH    = 21.0
	gapX     = 22.0
	gapY     = 26.0
	padX     = 14.0
	padY     = 9.0
	wrapAt   = 17
)

// textW is a deliberately generous width estimate: Go has no font metrics.
func textW(s string, size float64) float64 {
	w := 0.0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Mn, r) || r == '\u200c':
		case r == ' ':
			w += .30
		case r >= 0x2E80: // CJK, emoji
			w += 1.05
		case r == 'M' || r == 'W' || r == '@' || r == '%':
			w += .95
		case unicode.Is(unicode.Arabic, r):
			w += .62
		case unicode.IsUpper(r) || r == 'm' || r == 'w':
			w += .74
		default:
			w += .60
		}
	}
	return w * size
}

// wrap breaks s between words into lines of about n characters. One or two characters are not left alone on the
// last line: "len 5, cap" / "5" becomes "len 5," / "cap 5".
func wrap(s string, n int) []string {
	var out []string
	cur := ""
	for _, w := range strings.Fields(s) {
		if cur != "" && len([]rune(cur))+1+len([]rune(w)) > n {
			out = append(out, cur)
			cur = w
		} else {
			cur = strings.TrimSpace(cur + " " + w)
		}
	}
	if n := len(out); n > 0 && len([]rune(cur)) <= 2 {
		if i := strings.LastIndex(out[n-1], " "); i > 0 {
			out[n-1], cur = out[n-1][:i], out[n-1][i+1:]+" "+cur
		}
	}
	return append(out, cur)
}

// box is a node, or a point an edge passes through (with the edge's label on one of them).
type box struct {
	node       int // index into Nodes, -1 = edge way-point
	label      []string
	x, y, w, h float64
	rank       int
	up, down   []*box
}

// route is one edge, always listed from the upper node down.
type route struct {
	pts      []*box // top to bottom
	reversed bool   // the arrow points up
}

// layout places a checked diagram in layers from top to bottom.
func layout(d *Diagram) (boxes []*box, routes []route, W, H float64) {
	idx := map[string]int{}
	for i, n := range d.Nodes {
		idx[n.ID] = i
		b := &box{node: i, label: wrap(n.Label, wrapAt)}
		for _, l := range b.label {
			b.w = math.Max(b.w, textW(l, nodeFont))
		}
		b.w = math.Max(b.w+2*padX, 70)
		b.h = float64(len(b.label))*lineH + 2*padY
		boxes = append(boxes, b)
	}
	// 1. break cycles: DFS in document order, an edge to a node on the stack is reversed.
	adj := make([][]int, len(d.Nodes))
	for i, e := range d.Edges {
		adj[idx[e.From]] = append(adj[idx[e.From]], i)
	}
	state := make([]int, len(d.Nodes))
	rev := make([]bool, len(d.Edges))
	var order []int
	var dfs func(int)
	dfs = func(u int) {
		state[u] = 1
		for _, ei := range adj[u] {
			v := idx[d.Edges[ei].To]
			if state[v] == 1 {
				rev[ei] = true
			} else if state[v] == 0 {
				dfs(v)
			}
		}
		state[u] = 2
		order = append(order, u)
	}
	for i := range d.Nodes {
		if state[i] == 0 {
			dfs(i)
		}
	}
	// 2. longest-path ranks, doubled: odd ranks hold edge labels, so a label can never sit on a node.
	rank := make([]int, len(d.Nodes))
	ends := func(i int) (int, int) {
		u, v := idx[d.Edges[i].From], idx[d.Edges[i].To]
		if rev[i] {
			u, v = v, u
		}
		return u, v
	}
	for pass := 0; pass < len(d.Nodes); pass++ {
		for i := range d.Edges {
			u, v := ends(i)
			if rank[v] < rank[u]+1 {
				rank[v] = rank[u] + 1
			}
		}
	}
	maxR := 0
	for i := range rank {
		boxes[i].rank = 2 * rank[i]
		maxR = max(maxR, 2*rank[i])
	}
	for i, e := range d.Edges {
		u, v := ends(i)
		r := route{pts: []*box{boxes[u]}, reversed: rev[i]}
		mid := (boxes[u].rank + boxes[v].rank) / 2
		mid -= 1 - mid%2
		for k := boxes[u].rank + 1; k < boxes[v].rank; k++ {
			b := &box{node: -1, rank: k, w: 12, h: 4}
			if k == mid && e.Label != "" {
				b.label = wrap(e.Label, 22)
				b.w, b.h = 0, float64(len(b.label))*labH+4
				for _, l := range b.label {
					b.w = math.Max(b.w, textW(l, edgeFont)+10)
				}
			}
			boxes = append(boxes, b)
			r.pts = append(r.pts, b)
		}
		r.pts = append(r.pts, boxes[v])
		for k := 1; k < len(r.pts); k++ {
			r.pts[k-1].down = append(r.pts[k-1].down, r.pts[k])
			r.pts[k].up = append(r.pts[k].up, r.pts[k-1])
		}
		routes = append(routes, r)
	}
	ranks := make([][]*box, maxR+1)
	for _, b := range boxes {
		ranks[b.rank] = append(ranks[b.rank], b)
	}
	// 3. order by barycentre, keep the order with the fewest crossings.
	setPos := func(row []*box) {
		for i, b := range row {
			b.x = float64(i)
		}
	}
	for _, r := range ranks {
		setPos(r)
	}
	mean := func(bs []*box, def float64) float64 {
		if len(bs) == 0 {
			return def
		}
		s := 0.0
		for _, b := range bs {
			s += b.x
		}
		return s / float64(len(bs))
	}
	crossings := func() int {
		c := 0
		for _, row := range ranks {
			type seg struct{ a, b float64 }
			var ss []seg
			for _, b := range row {
				for _, n := range b.down {
					ss = append(ss, seg{b.x, n.x})
				}
			}
			for i := range ss {
				for j := i + 1; j < len(ss); j++ {
					if (ss[i].a-ss[j].a)*(ss[i].b-ss[j].b) < 0 {
						c++
					}
				}
			}
		}
		return c
	}
	snap := func() [][]*box {
		o := make([][]*box, len(ranks))
		for i, r := range ranks {
			o[i] = append([]*box(nil), r...)
		}
		return o
	}
	best, bestC := snap(), crossings()
	rng := rand.New(rand.NewPCG(1, 2)) // fixed seed: the same spec always gives the same picture
	for try := 0; try < 12 && bestC > 0; try++ {
		if try > 0 {
			for _, r := range ranks {
				rng.Shuffle(len(r), func(i, j int) { r[i], r[j] = r[j], r[i] })
				setPos(r)
			}
		}
		for it := 0; it < 8; it++ {
			for i := range ranks {
				up := it%2 == 0
				r := ranks[i]
				if !up {
					r = ranks[len(ranks)-1-i]
				}
				key := map[*box]float64{}
				for _, b := range r {
					if up {
						key[b] = mean(b.up, b.x)
					} else {
						key[b] = mean(b.down, b.x)
					}
				}
				sort.SliceStable(r, func(i, j int) bool { return key[r[i]] < key[r[j]] })
				setPos(r)
			}
			if c := crossings(); c < bestC {
				best, bestC = snap(), c
			}
		}
	}
	ranks = best
	// 4. x: pack each rank, then pull every box towards its neighbours without breaking order or gaps.
	for _, r := range ranks {
		x := 0.0
		for _, b := range r {
			b.x = x + b.w/2
			x += b.w + gapX
		}
		for _, b := range r {
			b.x -= (x - gapX) / 2
		}
	}
	place := func(r []*box) {
		want := make([]float64, len(r))
		for i, b := range r {
			want[i] = mean(append(append([]*box(nil), b.up...), b.down...), b.x)
		}
		lo, hi := make([]float64, len(r)), make([]float64, len(r))
		for i, b := range r {
			lo[i] = want[i]
			if i > 0 {
				lo[i] = math.Max(want[i], lo[i-1]+(r[i-1].w+b.w)/2+gapX)
			}
		}
		for i := len(r) - 1; i >= 0; i-- {
			hi[i] = want[i]
			if i < len(r)-1 {
				hi[i] = math.Min(want[i], hi[i+1]-(r[i+1].w+r[i].w)/2-gapX)
			}
		}
		for i, b := range r {
			b.x = (lo[i] + hi[i]) / 2
		}
	}
	for it := 0; it < 30; it++ {
		for i := range ranks {
			place(ranks[i])
		}
		for i := len(ranks) - 1; i >= 0; i-- {
			place(ranks[i])
		}
	}
	minX, maxX, y := math.Inf(1), math.Inf(-1), 4.0
	for i, r := range ranks {
		h := 0.0
		for _, b := range r {
			h = math.Max(h, b.h)
			minX, maxX = math.Min(minX, b.x-b.w/2), math.Max(maxX, b.x+b.w/2)
		}
		for _, b := range r {
			b.y = y + h/2
		}
		y += h
		if i < len(ranks)-1 {
			y += gapY
		}
	}
	for _, b := range boxes {
		b.x += 4 - minX
	}
	return boxes, routes, maxX - minX + 8, y + 4
}
