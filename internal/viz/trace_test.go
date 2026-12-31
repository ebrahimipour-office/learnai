package viz

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const smallTrace = `{"id":"t1","title":"T","text":"X","language":"Go","code":"\n\tx := 1\nx++","steps":[{"line":2,"text":"one","vars":[{"name":"x","value":"1"}],"rows":[{"name":"r","cells":["1",""],"mark":[1]}]}]}`

func TestCheckTrace(t *testing.T) {
	b, err := New(KindTrace, []byte(smallTrace))
	if err != nil || b.Trace == nil || b.SVG() != "" || b.Plain() != "[شکل: T] X" {
		t.Fatalf("block %+v, err %v", b, err)
	}
	if l := b.Trace.Lines(); len(l) != 3 || l[1] != (Line{2, "\tx := 1"}) { // a blank first line still counts
		t.Errorf("lines %+v", l)
	}
	if f := Find([]byte(b.Fence())); len(f) != 1 || f[0].Err != nil || f[0].Kind != KindTrace || f[0].SHA256 != b.SHA256 {
		t.Errorf("fence round trip: %+v", f)
	}
	step := `{"line":2,"text":"one","vars":[],"rows":[]},`
	for name, c := range map[string][2]string{
		"line 0":         {`"line":2`, `"line":0`},
		"line after end": {`"line":2`, `"line":4`},
		"line as text":   {`"line":2`, `"line":"2"`},
		"no language":    {`"Go"`, `" "`},
		"no code":        {`\n\tx := 1\nx++`, `\n \n`},
		"many lines":     {`x++`, strings.Repeat(`\n`, maxLines-2) + "x"},
		"long code":      {`x++`, strings.Repeat("x", maxTraceCode)},
		"no steps":       {`"steps":[`, `"steps":[],"x":[`},
		"many steps":     {`"steps":[`, `"steps":[` + strings.Repeat(step, maxTraceSteps)},
		"no text":        {`"text":"one"`, `"text":""`},
		"many vars":      {`"vars":[`, `"vars":[` + strings.Repeat(`{"name":"y","value":"1"},`, maxVars)},
		"var twice":      {`"vars":[`, `"vars":[{"name":" x","value":"2"},`},
		"var and row":    {`"name":"r"`, `"name":"x"`},
		"no value":       {`"value":"1"`, `"value":""`},
		"long value":     {`"value":"1"`, `"value":"` + strings.Repeat("1", maxValue+1) + `"`},
		"many rows":      {`"rows":[`, `"rows":[{"name":"a"},{"name":"b"},{"name":"c"},`},
		"many cells":     {`"cells":[`, `"cells":[` + strings.Repeat(`"0",`, maxCells-1)},
		"long cell":      {`"cells":["1"`, `"cells":["` + strings.Repeat("1", maxCell+1) + `"`},
		"mark after end": {`"mark":[1]`, `"mark":[2]`},
		"mark below 0":   {`"mark":[1]`, `"mark":[-1]`},
	} {
		spec := strings.Replace(smallTrace, c[0], c[1], 1)
		if spec == smallTrace {
			t.Fatalf("%s: nothing replaced", name)
		}
		if b, err := New(KindTrace, []byte(spec)); !errors.Is(err, ErrInvalid) || b.Trace != nil || b.Text != "X" {
			t.Errorf("%s: err %v, block %+v", name, err, b)
		}
	}
}

func TestTraceChanged(t *testing.T) {
	spec, err := os.ReadFile("testdata/reverse.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(KindTrace, spec)
	if err != nil {
		t.Fatal(err)
	}
	show := func(tr *Trace) string { // * is changed, ! is marked
		var out []string
		for _, s := range tr.Steps {
			var p []string
			for _, v := range s.Vars {
				x := v.Name + "=" + v.Value
				if v.Changed {
					x += "*"
				}
				p = append(p, x)
			}
			for _, r := range s.Rows {
				for _, c := range r.View {
					x := c.Text
					if c.Changed {
						x += "*"
					}
					if c.Marked {
						x += "!"
					}
					p = append(p, x)
				}
			}
			out = append(out, strings.Join(p, " "))
		}
		return strings.Join(out, "\n")
	}
	want := "10 200 3000\ni=0* j=2* 10! 200 3000!\ni=0 j=2 3000*! 200 10*!\ni=1* j=1* 3000 200! 10\n3000 200 10"
	if got := show(b.Trace); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// A cell that was added, one that went away, and a value that comes back after a step without it.
	b, err = New(KindTrace, []byte(`{"id":"t1","title":"T","text":"X","language":"Go","code":"x","steps":[
		{"line":1,"text":"s","vars":[{"name":"x","value":"1"}],"rows":[{"name":"r","cells":["a"]}]},
		{"line":1,"text":"s","rows":[{"name":"r","cells":["a","b"]}]},
		{"line":1,"text":"s","vars":[{"name":"x","value":"1"}],"rows":[{"name":"r","cells":["b"]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := show(b.Trace), "x=1 a\na b*\nx=1* b*"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
