package viz

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

type exprTable struct {
	Names map[string]float64
	Good  [][2]any
	Bad   []string
}

func readTable(t testing.TB) (tab exprTable, names []string, values []float64) {
	t.Helper()
	raw, err := os.ReadFile("testdata/expr.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &tab); err != nil {
		t.Fatal(err)
	}
	for n, v := range tab.Names {
		names, values = append(names, n), append(values, v)
	}
	return tab, names, values
}

func TestExpr(t *testing.T) {
	tab, names, values := readTable(t)
	for _, c := range tab.Good {
		src := c[0].(string)
		e, err := parseExpr(src, names)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got := e.eval(values)
		if want, ok := c[1].(float64); ok && !(math.Abs(got-want) <= 1e-12*math.Abs(want)) || !ok && !math.IsNaN(got) {
			t.Errorf("%s = %v, want %v", src, got, c[1])
		}
	}
	bad := append(tab.Bad, strings.Repeat("(", 40)+"1"+strings.Repeat(")", 40), strings.Repeat("-", 40)+"1", "1"+strings.Repeat("^1", 40), "1"+strings.Repeat("+1", maxExpr/2))
	for _, src := range bad {
		if _, err := parseExpr(src, names); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: err %v", src, err)
		}
	}
}

func FuzzExpr(f *testing.F) {
	tab, _, _ := readTable(f)
	for _, c := range tab.Good {
		f.Add(c[0].(string), 1.0)
	}
	for _, src := range tab.Bad {
		f.Add(src, 0.0)
	}
	f.Fuzz(func(t *testing.T, src string, n float64) {
		e, err := parseExpr(src, []string{"n", "c"})
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
			return
		}
		if v := e.eval([]float64{n, 2}); math.IsInf(v, 0) && !math.IsInf(n, 0) {
			t.Fatalf("%q = %v", src, v)
		}
	})
}

const smallExplore = `{"id":"x1","title":"T","text":"X","x":{"name":"n","label":"N","min":0,"max":10},"y_label":"Y","sliders":[{"name":"c","label":"C","min":0.1,"max":1,"step":0.1,"value":0.3}],"curves":[{"label":"A","expr":"c*n"}]}`

func TestCheckExplore(t *testing.T) {
	b, err := New(KindExplore, []byte(smallExplore))
	if err != nil || b.Explore == nil || !strings.HasPrefix(b.SVG(), `<svg class="fit"`) || b.Plain() != "[شکل: T] X" {
		t.Fatalf("block %+v, err %v", b, err)
	}
	if f := Find([]byte(b.Fence())); len(f) != 1 || f[0].Err != nil || f[0].Kind != KindExplore || f[0].SHA256 != b.SHA256 {
		t.Errorf("fence round trip: %+v", f)
	}
	c := b.Explore.Controls()
	if len(c) != 2 || c[0].N != 9 || c[0].At != 2 || c[0].Text != "0.3" || c[0].value(9) != 1 || c[1].N != 10 || c[1].Text != "10" || c[1].Name != "n" {
		t.Errorf("controls %+v", c)
	}
	if r := b.Explore.Rows(); len(r) != 1 || r[0].Value != "3" {
		t.Errorf("rows %+v", r)
	}
	slider := func(name string) string {
		return `{"name":"` + name + `","label":"C","min":0,"max":1,"step":0.1,"value":0},`
	}
	curve := `{"label":"A","expr":"n"},`
	for name, r := range map[string][2]string{
		"x name":            {`"name":"n"`, `"name":"N"`},
		"x is a function":   {`"name":"n"`, `"name":"exp"`},
		"x without label":   {`"label":"N"`, `"label":" "`},
		"empty range":       {`"max":10`, `"max":0`},
		"huge range":        {`"max":10`, `"max":1e16`},
		"range as text":     {`"max":10`, `"max":"10"`},
		"no y label":        {`"y_label":"Y"`, `"y_label":""`},
		"long label":        {`"label":"A"`, `"label":"` + strings.Repeat("a", maxLabel+1) + `"`},
		"many sliders":      {`"sliders":[`, `"sliders":[` + slider("d") + slider("e") + slider("f")},
		"slider twice":      {`"sliders":[`, `"sliders":[` + slider("c")},
		"slider named as x": {`"name":"c"`, `"name":"n"`},
		"unused slider":     {`"sliders":[`, `"sliders":[` + slider("d")},
		"no step":           {`"step":0.1`, `"step":0`},
		"negative step":     {`"step":0.1`, `"step":-0.1`},
		"tiny step":         {`"step":0.1`, `"step":0.0001`},
		"step over range":   {`"step":0.1`, `"step":5`},
		"value outside":     {`"value":0.3`, `"value":1.1`},
		"no curves":         {`"curves":[`, `"curves":[],"y":[`},
		"many curves":       {`"curves":[`, `"curves":[` + strings.Repeat(curve, maxCurves)},
		"unknown name":      {`"c*n"`, `"c*n*k"`},
		"no formula":        {`"c*n"`, `""`},
		"infinite at 0":     {`"c*n"`, `"c/n"`},
		"infinite inside":   {`"c*n"`, `"c/(n-5)"`},
		"no value at end":   {`"c*n"`, `"n+sqrt(0.9-c)"`}, // of the slider
		"too large":         {`"c*n"`, `"c*10^(2*n)"`},
	} {
		spec := strings.Replace(smallExplore, r[0], r[1], 1)
		if spec == smallExplore {
			t.Fatalf("%s: nothing replaced", name)
		}
		if b, err := New(KindExplore, []byte(spec)); !errors.Is(err, ErrInvalid) || b.Explore != nil || b.SVG() != "" || b.Text != "X" {
			t.Errorf("%s: err %v, block %+v", name, err, b)
		}
	}
}

func TestNumber(t *testing.T) {
	for _, c := range []struct {
		v      float64
		digits int
		want   string
	}{
		{0, 3, "0"}, {math.Copysign(0, -1), 3, "0"}, {5, 3, "5"}, {0.25, 3, "0.25"}, {12.375, 3, "12.4"}, {12.375, 6, "12.375"}, {0.30000000000000004, 6, "0.3"},
		{1234.5, 3, "1,235"}, {999999, 3, "999,999"}, {1e6, 3, "1×10^6"}, {-1.234e9, 3, "−1.23×10^9"}, {9.999e7, 3, "1×10^8"}, {0.00012, 3, "1.2×10^−4"}, {-0.5, 3, "−0.5"}, {0.0012, 3, "0.0012"},
	} {
		if got := number(c.v, c.digits); got != c.want {
			t.Errorf("number(%v, %d) = %s, want %s", c.v, c.digits, got, c.want)
		}
	}
	if got := (&Explore{RTL: true}).number(-1234567.8, 3); got != "−۱٫۲۳×۱۰^۶" {
		t.Errorf("Persian: %s", got)
	}
}

// Tags have a line each, inside the chart, however close the curves end.
func TestSpread(t *testing.T) {
	for _, tags := range [][]float64{{100, 100, 100, 100}, {200, 199, 200, 12}, {12, 12, 13, 12}, {150}} {
		spread(tags)
		slices.Sort(tags)
		for i, y := range tags {
			if y < plotT || y > plotB || i > 0 && y-tags[i-1] < tagGap-1e-9 {
				t.Errorf("tags %v", tags)
			}
		}
	}
}

// app.js reads the same formulas and draws the same chart as this package.
func TestExploreInBrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host; skipping node test")
	}
	js, err := os.ReadFile("../ui/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	from, to := strings.Index(string(js), "const finite ="), strings.Index(string(js), "// Each control gets")
	if from < 0 || to < from {
		t.Fatal("the functions of the chart are not in app.js")
	}
	type chart struct {
		X       Axis
		Names   []string
		Exprs   []string
		Values  []float64
		Persian bool
		Plot    plot
	}
	type num struct {
		V      float64
		Digits int
		Want   string
	}
	var in struct {
		Table  exprTable
		Charts []chart
		Nums   []num
	}
	in.Table, _, _ = readTable(t)
	growth, err := os.ReadFile("testdata/growth.json")
	if err != nil {
		t.Fatal(err)
	}
	negative := strings.NewReplacer(`"c*n"`, `"-c*n"`, `}]}`, `},{"label":"B","expr":"c-n/20"},{"label":"C","expr":"0*n"}]}`).Replace(smallExplore)
	for _, spec := range []string{smallExplore, string(growth), negative, strings.Replace(smallExplore, "c*n", "c*n*10^12", 1), strings.Replace(smallExplore, "c*n", "c*n/10^9", 1)} {
		b, err := New(KindExplore, []byte(spec))
		if err != nil {
			t.Fatal(err)
		}
		e := b.Explore
		slider := e.Controls()[0]
		for k := range slider.N + 1 {
			c := chart{X: e.X, Names: []string{e.X.Name, slider.Name}, Values: []float64{e.X.Max, slider.value(k)}, Persian: e.RTL}
			for _, x := range e.Curves {
				c.Exprs = append(c.Exprs, x.Expr)
			}
			c.Plot = e.plot(c.Values)
			in.Charts = append(in.Charts, c)
		}
	}
	for _, v := range []float64{0, 1, 0.5, 2.5, 0.125, 12.375, 99.95, 100.5, 1234.5, 999999.6, 1e6, 9.996e7, 1.005e12, 1e15, 0.001, 0.0005, 3e-9, -7.25, 1.0 / 3} {
		for _, d := range []int{3, 6} {
			in.Nums = append(in.Nums, num{v, d, number(v, d)})
		}
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", string(js[from:to])+`
const assert = require("assert");
const { Table, Charts, Nums } = JSON.parse(require("fs").readFileSync(0, "utf8"));
const names = Object.keys(Table.Names);
for (const [src, want] of Table.Good) {
  const got = formula(src, names)(Table.Names);
  assert(want === null ? Number.isNaN(got) : Math.abs(got - want) <= 1e-12 * Math.abs(want), src + " = " + got);
}
for (const src of [...Table.Bad, "(".repeat(40) + "1" + ")".repeat(40), "-".repeat(40) + "1"]) assert.throws(() => formula(src, names), undefined, src);
for (const n of Nums) assert.strictEqual(number(n.V, n.Digits, false), n.Want);
for (const c of Charts) {
  const env = Object.fromEntries(c.Names.map((n, i) => [n, c.Values[i]]));
  const got = plot(c.Exprs.map((s) => formula(s, c.Names)), { name: c.X.Name, min: c.X.Min, max: c.X.Max }, env, c.Persian);
  // log2 and pow may differ in the last bit, which can move a rounded pixel by 0.1
  const near = (a, b, what) => { assert.strictEqual(a.length, b.length, what); a.forEach((v, i) => assert(Math.abs(v - b[i]) < 0.11, what + " " + v + " " + b[i])); };
  assert.deepStrictEqual(got.ticks.map((t) => t.label), c.Plot.ticks.map((t) => t.label));
  near(got.ticks.map((t) => t.at), c.Plot.ticks.map((t) => t.at), "tick");
  near(got.tags, c.Plot.tags, "tag");
  got.paths.forEach((p, i) => {
    const nums = (d) => d.split(/[ML ]/).slice(1).map(Number);
    assert.strictEqual(p.replace(/[\d.]+/g, ""), c.Plot.paths[i].replace(/[\d.]+/g, ""));
    near(nums(p), nums(c.Plot.paths[i]), "path");
  });
}
const gap = plot([formula("1/(n-5)", ["n"]), formula("ln(-n)", ["n"])], { name: "n", min: 0, max: 10 }, {}, false);
assert.strictEqual(gap.paths[0].split("M").length, 3);
assert.strictEqual(gap.paths[1], "");
`)
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("app.js and the server do not agree (%v): %s", err, out)
	}
}
