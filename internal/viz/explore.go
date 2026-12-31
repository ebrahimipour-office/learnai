package viz

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	maxSliders   = 3
	maxCurves    = 4
	maxPositions = 1000 // of one slider
	maxNumber    = 1e15 // of every value on the page
)

// The chart, in px. app.js has the same numbers: it draws the curves again when a slider moves.
const (
	plotW, plotH   = 330.0, 240.0
	plotL, plotR   = 64.0, 308.0
	plotT, plotB   = 12.0, 200.0
	plotN          = 100 // a curve is this many straight pieces
	tagGap         = 14.0
	valueDigits    = 3
	positionDigits = 6
	tickDigits     = 3
)

// Axis is the horizontal axis; Name stands for it in the formulas.
type Axis struct {
	Name, Label string
	Min, Max    float64
}

// Slider is a parameter the learner changes. Value is where it starts.
type Slider struct {
	Name, Label           string
	Min, Max, Step, Value float64
}

type Curve struct {
	Label, Expr string
	f           *expr
}

// Explore is a chart of one to four formulas with sliders. RTL writes its numbers with Persian digits.
type Explore struct {
	X       Axis
	YLabel  string `json:"y_label"`
	Sliders []Slider
	Curves  []Curve
	RTL     bool `json:"-"`
}

// Control is a slider as the page needs it: N+1 positions from Min to Max. The last one of an Explore moves along X
// and only reads the curves there.
type Control struct {
	Name, Label string
	Min, Max    float64
	N, At       int
	Text        string // the value at At
}

func (c Control) Dir() string { return Dir(c.Label) }

// value is the number at position k, without the noise of binary fractions: floor(0.3*10) must be 3.
func (c Control) value(k int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(c.Min+float64((c.Max-c.Min)*float64(k))/float64(c.N), 'g', 12, 64), 64)
	return v
}

// CurveRow is a curve in the table under the chart. Value is at the start position of every Control.
type CurveRow struct {
	K                     int // from 1: its colour and line
	N, Label, Expr, Value string
}

func (r CurveRow) Dir() string { return Dir(r.Label) }

func parseExplore(spec []byte) (*Explore, error) {
	var e Explore
	if err := json.Unmarshal(spec, &e); err != nil {
		return nil, invalid("%v", err)
	}
	if n := len(e.Sliders); n > maxSliders {
		return nil, invalid("%d sliders, over %d", n, maxSliders)
	}
	if n := len(e.Curves); n < 1 || n > maxCurves {
		return nil, invalid("%d curves, want 1 to %d", n, maxCurves)
	}
	var names []string
	seen := map[string]bool{}
	variable := func(name string, label *string, lo, hi float64) error {
		if !idRe.MatchString(name) || isFunction(name) {
			return invalid("name %q", name)
		}
		if seen[name] {
			return invalid("name %q is used twice", name)
		}
		seen[name] = true
		names = append(names, name)
		if !(lo < hi) || lo < -maxNumber || hi > maxNumber {
			return invalid("%s goes from %g to %g", name, lo, hi)
		}
		*label = clean(*label)
		return length("label of "+name, *label, 1, maxLabel)
	}
	if err := variable(e.X.Name, &e.X.Label, e.X.Min, e.X.Max); err != nil {
		return nil, err
	}
	e.YLabel = clean(e.YLabel)
	if err := length("y_label", e.YLabel, 1, maxLabel); err != nil {
		return nil, err
	}
	for i := range e.Sliders {
		s := &e.Sliders[i]
		if err := variable(s.Name, &s.Label, s.Min, s.Max); err != nil {
			return nil, err
		}
		if n := (s.Max - s.Min) / s.Step; !(n >= 1 && n <= maxPositions) {
			return nil, invalid("%s has step %g from %g to %g", s.Name, s.Step, s.Min, s.Max)
		}
		if s.Value < s.Min || s.Value > s.Max {
			return nil, invalid("%s starts at %g, outside %g to %g", s.Name, s.Value, s.Min, s.Max)
		}
	}
	used := make([]bool, len(names))
	for i := range e.Curves {
		c := &e.Curves[i]
		c.Label, c.Expr = clean(c.Label), clean(c.Expr)
		if err := length(fmt.Sprintf("label of curve %d", i+1), c.Label, 1, maxLabel); err != nil {
			return nil, err
		}
		var err error
		if c.f, err = parseExpr(c.Expr, names); err != nil {
			return nil, fmt.Errorf("curve %d: %w", i+1, err)
		}
		c.f.uses(used)
	}
	for i, u := range used {
		if !u && i > 0 {
			return nil, invalid("slider %q is in no formula", names[i])
		}
	}
	return &e, e.checkValues()
}

// checkValues wants every curve finite along the whole axis, at the start and with each slider at its ends and
// between them. Positions it does not try can still have no value; app.js leaves a gap in the curve there.
func (e *Explore) checkValues() error {
	controls := e.Controls()
	values := e.start()
	check := func(pieces int) error {
		for i := range pieces + 1 {
			values[0] = e.x(i, pieces)
			for k, c := range e.Curves {
				if v := c.f.eval(values); !(math.Abs(v) <= maxNumber) {
					return invalid("curve %d has no value, or one over %g, at %v", k+1, maxNumber, values)
				}
			}
		}
		return nil
	}
	if err := check(plotN); err != nil {
		return err
	}
	var try func(i int) error
	try = func(i int) error {
		if i == len(e.Sliders) {
			return check(plotN / 5)
		}
		c := controls[i]
		for q := range 5 {
			values[i+1] = c.value(c.N * q / 4)
			if err := try(i + 1); err != nil {
				return err
			}
		}
		return nil
	}
	return try(0)
}

// x is the i-th of n+1 points along the axis.
func (e *Explore) x(i, n int) float64 {
	return e.X.Min + float64((e.X.Max-e.X.Min)*float64(i))/float64(n)
}

// Controls are the sliders and then the reading position on the axis, which starts at its end.
func (e *Explore) Controls() []Control {
	var out []Control
	for _, s := range e.Sliders {
		n := math.Floor((s.Max-s.Min)/s.Step + 1e-9)
		c := Control{Name: s.Name, Label: s.Label, Min: s.Min, Max: s.Min + float64(n*s.Step), N: int(n)}
		c.At = min(int(math.Floor((s.Value-s.Min)/s.Step+.5)), c.N)
		out = append(out, c)
	}
	n := plotN
	if span := e.X.Max - e.X.Min; span <= maxPositions && e.X.Min == math.Floor(e.X.Min) && span == math.Floor(span) {
		n = int(span) // whole numbers stay whole
	}
	out = append(out, Control{Name: e.X.Name, Label: e.X.Label, Min: e.X.Min, Max: e.X.Max, N: n, At: n})
	for i := range out {
		out[i].Text = e.number(out[i].value(out[i].At), positionDigits)
	}
	return out
}

// start is the value of each name of the formulas before the learner moves anything.
func (e *Explore) start() []float64 {
	c := e.Controls()
	x := len(c) - 1
	values := []float64{c[x].value(c[x].At)}
	for _, s := range c[:x] {
		values = append(values, s.value(s.At))
	}
	return values
}

// Rows are the curves at the start.
func (e *Explore) Rows() []CurveRow {
	var out []CurveRow
	values := e.start()
	for i, c := range e.Curves {
		out = append(out, CurveRow{i + 1, e.number(float64(i+1), 1), c.Label, c.Expr, e.number(c.f.eval(values), valueDigits)})
	}
	return out
}

func (e *Explore) XDir() string { return Dir(e.X.Label) }
func (e *Explore) YDir() string { return Dir(e.YLabel) }

var persian = strings.NewReplacer("0", "۰", "1", "۱", "2", "۲", "3", "۳", "4", "۴", "5", "۵", "6", "۶", "7", "۷", "8", "۸", "9", "۹", ",", "٬", ".", "٫")

func (e *Explore) number(v float64, digits int) string {
	s := number(v, digits)
	if e.RTL {
		s = persian.Replace(s)
	}
	return s
}

// number writes v with that many significant digits, but every digit of a whole part below a million. It rounds with
// plain arithmetic, so number in app.js gives the same text. Go may fuse x*y+z unless the product is converted.
func number(v float64, digits int) string {
	a, sign := math.Abs(v), ""
	if v < 0 {
		sign = "−"
	}
	power := 0
	for m := a; m >= 10; m /= 10 {
		power++
	}
	for m := a; m > 0 && m < 1; m *= 10 {
		power--
	}
	if a > 0 && (power >= 6 || power < -3) {
		m := a
		for range power {
			m /= 10
		}
		for range -power {
			m *= 10
		}
		s := fixed(m, digits-1)
		if s == "10" {
			s = "1"
			power++
		}
		exp := strings.Replace(strconv.Itoa(power), "-", "−", 1)
		return sign + s + "×10^" + exp
	}
	s := fixed(a, max(0, digits-1-power))
	if s == "0" {
		return s
	}
	return sign + s
}

// fixed is a >= 0 with at most that many decimals and commas in its whole part.
func fixed(a float64, decimals int) string {
	p := 1.0
	for range decimals {
		p *= 10
	}
	s := strconv.FormatFloat(math.Floor(float64(a*p)+.5), 'f', 0, 64)
	for len(s) <= decimals {
		s = "0" + s
	}
	whole, frac := s[:len(s)-decimals], strings.TrimRight(s[len(s)-decimals:], "0")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if frac != "" {
		return whole + "." + frac
	}
	return whole
}

// nice is the smallest of 1, 2 and 5 times a power of ten that is at least v, and a fourth or fifth of it.
func nice(v float64) (top, step float64) {
	if v < 1e-12 {
		return 1, .2
	}
	p := 1.0
	for p*10 <= v {
		p *= 10
	}
	for p > v {
		p /= 10
	}
	switch v *= 1 - 1e-9; {
	case v <= p:
		return p, p / 5
	case v <= 2*p:
		return 2 * p, p / 2
	case v <= 5*p:
		return 5 * p, p
	}
	return 10 * p, 2 * p
}

type tick struct {
	At    float64 `json:"at"`
	Label string  `json:"label"`
}

// plot is what a move of a slider changes in the chart.
type plot struct {
	Paths []string  `json:"paths"`
	Tags  []float64 `json:"tags"` // y of the number at the end of each curve
	Ticks []tick    `json:"ticks"`
}

func px(v float64) string {
	return strconv.FormatFloat(math.Floor(float64(v*10)+.5)/10, 'f', -1, 64)
}

// plot draws the curves for values (of the names, X first). Zero is always on the vertical axis.
func (e *Explore) plot(values []float64) plot {
	values = append([]float64(nil), values...)
	ys := make([][]float64, len(e.Curves))
	lo, hi := 0.0, 0.0
	for k, c := range e.Curves {
		for i := range plotN + 1 {
			values[0] = e.x(i, plotN)
			v := c.f.eval(values)
			ys[k] = append(ys[k], v)
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	top, step := nice(max(hi, -lo))
	from, to := -math.Ceil(-lo/step-1e-9), math.Ceil(hi/step-1e-9) // in steps
	if rows := math.Floor(top/step + .5); hi >= -lo {
		to = rows
	} else {
		from = -rows
	}
	y := func(v float64) float64 {
		return plotB - float64((plotB-plotT)*float64(v/step-from))/(to-from)
	}
	var p plot
	for t := from; t <= to; t++ {
		p.Ticks = append(p.Ticks, tick{y(t * step), e.number(t*step, tickDigits)})
	}
	for k := range ys {
		var d strings.Builder
		for i, v := range ys[k] {
			d.WriteString(map[bool]string{true: "M", false: "L"}[i == 0])
			d.WriteString(px(plotL+(plotR-plotL)*float64(i)/plotN) + " " + px(y(v)))
		}
		p.Paths = append(p.Paths, d.String())
		p.Tags = append(p.Tags, y(ys[k][plotN]))
	}
	spread(p.Tags)
	return p
}

// spread moves the tags apart until each has its own line, inside the chart.
func spread(tags []float64) {
	order := make([]int, len(tags))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return tags[order[a]] < tags[order[b]] })
	for i := 1; i < len(order); i++ {
		tags[order[i]] = max(tags[order[i]], tags[order[i-1]]+tagGap)
	}
	floor := plotB
	for i := len(order) - 1; i >= 0; i-- {
		tags[order[i]] = min(tags[order[i]], floor)
		floor = tags[order[i]] - tagGap
	}
}

// svg draws the chart at the start.
func (e *Explore) svg(title string) string {
	p := e.plot(e.start())
	var b strings.Builder
	svgOpen(&b, plotW, plotH, title)
	b.WriteString(`<g class="ticks">`)
	for _, t := range p.Ticks {
		fmt.Fprintf(&b, `<path d="M%s %sH%s"/><text class="y" x="%s" y="%s">%s</text>`, px(plotL), px(t.At), px(plotR), px(plotL-6), px(t.At), t.Label)
	}
	b.WriteString(`</g>`)
	_, step := nice(e.X.Max - e.X.Min)
	if max(-e.X.Min, e.X.Max) >= 1e4 { // long numbers need more room
		step *= 2
	}
	for t := math.Ceil(e.X.Min/step - 1e-9); t*step <= e.X.Max+step*1e-9; t++ {
		x := plotL + (plotR-plotL)*(t*step-e.X.Min)/(e.X.Max-e.X.Min)
		fmt.Fprintf(&b, `<path class="mark" d="M%s %sv4"/><text class="x" x="%s" y="%s">%s</text>`, px(x), px(plotB), px(x), px(plotB+13), e.number(t*step, positionDigits))
	}
	fmt.Fprintf(&b, `<text class="x name" x="%s" y="%s">%s</text>`, px((plotL+plotR)/2), px(plotB+30), html.EscapeString(e.X.Name))
	fmt.Fprintf(&b, `<path class="axis" d="M%s %sV%sH%s"/><path class="guide" d="M%s %sV%s"/>`, px(plotL), px(plotT), px(plotB), px(plotR), px(plotR), px(plotT), px(plotB))
	for i, d := range p.Paths {
		fmt.Fprintf(&b, `<path class="curve k%d" d="%s"/>`, i+1, d)
	}
	for i, y := range p.Tags {
		fmt.Fprintf(&b, `<text class="tag" x="%s" y="%s">%s</text>`, px(plotR+11), px(y), e.number(float64(i+1), 1))
	}
	b.WriteString(`</svg>`)
	return b.String()
}
