package viz

import (
	"math"
	"regexp"
	"slices"
	"strconv"
)

const (
	maxExpr  = 200
	maxDepth = 32 // of parentheses, signs and powers inside one another
)

// expr is a formula of an Explore:
//
//	sum     = product { ("+" | "-") product }
//	product = unary { ("*" | "/") unary }
//	unary   = "-" unary | power
//	power   = primary [ "^" unary ]
//	primary = number | name | function "(" sum { "," sum } ")" | "(" sum ")"
//
// formula in app.js reads the same grammar; testdata/expr.json holds both to it.
type expr struct {
	value float64
	name  int // index into the values of eval; -1 = not a name
	fn    func(a []float64) float64
	args  []*expr
}

type function struct {
	args int
	fn   func(a []float64) float64
}

func one(f func(float64) float64) function {
	return function{1, func(a []float64) float64 { return f(a[0]) }}
}

var functions = map[string]function{
	"log2": one(math.Log2), "ln": one(math.Log), "sqrt": one(math.Sqrt), "exp": one(math.Exp), "abs": one(math.Abs),
	"floor": one(math.Floor), "ceil": one(math.Ceil),
	"min": {2, func(a []float64) float64 { return min(a[0], a[1]) }},
	"max": {2, func(a []float64) float64 { return max(a[0], a[1]) }},
	"+":   {2, func(a []float64) float64 { return a[0] + a[1] }},
	"-":   {2, func(a []float64) float64 { return a[0] - a[1] }},
	"*":   {2, func(a []float64) float64 { return a[0] * a[1] }},
	"/":   {2, func(a []float64) float64 { return a[0] / a[1] }},
	"^":   {2, func(a []float64) float64 { return math.Pow(a[0], a[1]) }},
	"neg": one(func(v float64) float64 { return -v }),
}

var (
	tokenRe = regexp.MustCompile(`\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|[a-z][a-z0-9_]*|\S`)
	wordRe  = regexp.MustCompile(`^[a-z]`)
	digitRe = regexp.MustCompile(`^\d`)
)

// eval gives NaN when any part of the formula has no finite value.
func (e *expr) eval(values []float64) float64 {
	if e.fn == nil {
		if e.name >= 0 {
			return values[e.name]
		}
		return e.value
	}
	var buf [2]float64
	a := buf[:len(e.args)]
	for i, x := range e.args {
		if a[i] = x.eval(values); math.IsNaN(a[i]) {
			return a[i]
		}
	}
	if v := e.fn(a); !math.IsInf(v, 0) {
		return v
	}
	return math.NaN()
}

// uses marks the names of e in used.
func (e *expr) uses(used []bool) {
	if e.fn == nil && e.name >= 0 {
		used[e.name] = true
	}
	for _, a := range e.args {
		a.uses(used)
	}
}

type exprParser struct {
	tokens []string
	names  []string
	depth  int
	err    error
}

func parseExpr(src string, names []string) (*expr, error) {
	if err := length("formula", src, 1, maxExpr); err != nil {
		return nil, err
	}
	p := &exprParser{tokens: tokenRe.FindAllString(src, -1), names: names}
	e := p.sum()
	if p.err == nil && len(p.tokens) > 0 {
		p.fail()
	}
	if p.err != nil {
		return nil, p.err
	}
	return e, nil
}

// fail keeps the first error and ends the input, so every loop of the parser ends too.
func (p *exprParser) fail() *expr {
	if p.err == nil {
		at := "the end"
		if len(p.tokens) > 0 {
			at = strconv.Quote(p.tokens[0])
		}
		p.err = invalid("formula: unexpected %s", at)
	}
	p.tokens = nil
	return &expr{name: -1}
}

// next takes the next token if it is one of want.
func (p *exprParser) next(want ...string) (string, bool) {
	if len(p.tokens) == 0 || !slices.Contains(want, p.tokens[0]) {
		return "", false
	}
	t := p.tokens[0]
	p.tokens = p.tokens[1:]
	return t, true
}

func call(op string, args ...*expr) *expr { return &expr{name: -1, fn: functions[op].fn, args: args} }

func (p *exprParser) sum() *expr {
	e := p.product()
	for op, ok := p.next("+", "-"); ok; op, ok = p.next("+", "-") {
		e = call(op, e, p.product())
	}
	return e
}

func (p *exprParser) product() *expr {
	e := p.unary()
	for op, ok := p.next("*", "/"); ok; op, ok = p.next("*", "/") {
		e = call(op, e, p.unary())
	}
	return e
}

func (p *exprParser) unary() *expr {
	if p.depth++; p.depth > maxDepth {
		return p.fail()
	}
	defer func() { p.depth-- }()
	if _, ok := p.next("-"); ok {
		return call("neg", p.unary())
	}
	e := p.primary()
	if _, ok := p.next("^"); ok {
		return call("^", e, p.unary())
	}
	return e
}

func (p *exprParser) primary() *expr {
	if _, ok := p.next("("); ok {
		e := p.sum()
		if _, ok := p.next(")"); !ok {
			return p.fail()
		}
		return e
	}
	if len(p.tokens) == 0 {
		return p.fail()
	}
	t := p.tokens[0]
	if digitRe.MatchString(t) {
		v, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return p.fail()
		}
		p.tokens = p.tokens[1:]
		return &expr{name: -1, value: v}
	}
	if i := slices.Index(p.names, t); i >= 0 {
		p.tokens = p.tokens[1:]
		return &expr{name: i}
	}
	f, ok := functions[t]
	if !ok || !isFunction(t) || len(p.tokens) < 2 || p.tokens[1] != "(" {
		return p.fail()
	}
	p.tokens = p.tokens[2:]
	args := []*expr{p.sum()}
	for len(args) < f.args {
		if _, ok := p.next(","); !ok {
			return p.fail()
		}
		args = append(args, p.sum())
	}
	if _, ok := p.next(")"); !ok {
		return p.fail()
	}
	return call(t, args...)
}

// isFunction: a formula may call name; the operators are in functions too.
func isFunction(name string) bool {
	_, ok := functions[name]
	return ok && name != "neg" && wordRe.MatchString(name)
}
