package viz

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"learninghub/internal/schema"
)

var update = flag.Bool("update", false, "rewrite the golden SVG; look at it in a browser afterwards")

const small = `{"id":"d1","title":"T","text":"X","nodes":[{"id":"a","label":"A","style":"box"},{"id":"b","label":"B","style":"state"}],"edges":[{"id":"e1","from":"a","to":"b","label":""}]}`

func mustNew(t *testing.T, spec string) Block {
	t.Helper()
	b, err := New(KindDiagram, []byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFenceRoundTrip(t *testing.T) {
	spec := strings.Replace(small, `"text":"X"`, "\"text\" : \"one\\n```\\n~~~ two\\r\\n\\u202e</script>\"", 1)
	spec = strings.ReplaceAll(spec, "},{", "},\n\n  {")
	b := mustNew(t, spec)
	if want := "one ``` ~~~ two </script>"; b.Text != want {
		t.Errorf("text %q, want %q", b.Text, want)
	}
	for _, nl := range []string{"\n", "\r\n"} {
		before, after := "# درس"+nl+nl+"متن"+nl, nl+"پایان"+nl
		src := before + strings.ReplaceAll(b.Fence(), "\n", nl) + after
		got := Find([]byte(src))
		if len(got) != 1 || got[0].Err != nil {
			t.Fatalf("found %+v", got)
		}
		if !bytes.Equal(got[0].Spec, b.Spec) || got[0].SHA256 != b.SHA256 {
			t.Errorf("spec changed:\n%s\n%s", got[0].Spec, b.Spec)
		}
		if src[:got[0].Start] != before || src[got[0].End:] != after {
			t.Errorf("range %d:%d leaves %q and %q", got[0].Start, got[0].End, src[:got[0].Start], src[got[0].End:])
		}
	}
	if got := Find([]byte(b.Fence() + "\n" + b.Fence())); len(got) != 2 || got[0].Err != nil || !errors.Is(got[1].Err, ErrInvalid) {
		t.Errorf("a repeated id must fail once: %+v", got)
	}
}

func TestPlain(t *testing.T) {
	fence := mustNew(t, small).Fence()
	indented := "- x\n\n  " + strings.ReplaceAll(strings.TrimSpace(fence), "\n", "\n  ") + "\n"
	for name, c := range map[string]struct{ in, want string }{
		"no block":        {"a\r\n\n```go\nx := \"lh-diagram\"\n```\nb", "a\r\n\n```go\nx := \"lh-diagram\"\n```\nb"},
		"block":           {"a\n\n" + fence + "\nb\n", "a\n\n[شکل: T] X\n\nb\n"},
		"no closing line": {"a\n\n" + strings.TrimSuffix(fence, "```\n"), "a\n\n[شکل: T] X\n"},
		"in a list":       {indented, indented},
		"in a quote":      {"> ```lh-diagram\n> {}\n> ```\n", "> ```lh-diagram\n> {}\n> ```\n"},
		"in other code":   {"````md\n" + fence + "````\n", "````md\n" + fence + "````\n"},
		"unknown kind":    {"```lh-new\n{\"id\":\"n1\",\"title\":\"N\",\"text\":\"Y\"}\n```\n", "[شکل: N] Y\n"},
		"bad field":       {"```lh-diagram\n{\"id\":1,\"title\":\"N\",\"text\":\"Y\"}\n```\n", "[شکل: N] Y\n"},
		"broken JSON":     {"a\n\n```lh-diagram\n{\"id\":\n```\nb\n", "a\n\nb\n"},
		"empty":           {"a\n\n```lh-diagram\n```\nb\n", "a\n\nb\n"},
	} {
		if got := string(Plain([]byte(c.in))); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

func TestCheckDiagram(t *testing.T) {
	mustNew(t, small)
	mustNew(t, strings.Replace(small, `"label":"A"`, `"label":"`+strings.Repeat("ب", maxLabel)+`"`, 1))
	many := func(n int, item func(i int) string) string {
		var s []string
		for i := range n {
			s = append(s, item(i))
		}
		return strings.Join(s, ",")
	}
	node := func(i int) string { return fmt.Sprintf(`{"id":"n%d","label":"N","style":"box"}`, i) }
	edge := func(i int) string { return fmt.Sprintf(`{"id":"x%d","from":"a","to":"b","label":""}`, i) }
	for name, c := range map[string][2]string{
		"bad id":         {`"id":"d1"`, `"id":"D 1"`},
		"no title":       {`"title":"T"`, `"title":" "`},
		"long title":     {`"title":"T"`, `"title":"` + strings.Repeat("t", maxTitle+1) + `"`},
		"no text":        {`"text":"X"`, `"text":"\u202e"`},
		"long text":      {`"text":"X"`, `"text":"` + strings.Repeat("t", maxText+1) + `"`},
		"too big":        {`"text":"X"`, `"text":"X","more":"` + strings.Repeat("t", maxSpec) + `"`},
		"empty label":    {`"label":"A"`, `"label":""`},
		"long label":     {`"label":"A"`, `"label":"` + strings.Repeat("ب", maxLabel+1) + `"`},
		"style":          {`"style":"box"`, `"style":"box\" onload=\"x"`},
		"one node":       {`,{"id":"b","label":"B","style":"state"}`, ``},
		"many nodes":     {`"nodes":[`, `"nodes":[` + many(maxNodes-1, node) + `,`},
		"many edges":     {`"edges":[`, `"edges":[` + many(maxEdges, edge) + `,`},
		"unknown target": {`"to":"b"`, `"to":"c"`},
		"edge to edge":   {`"to":"b"`, `"to":"e1"`},
		"self edge":      {`"to":"b"`, `"to":"a"`},
		"same id":        {`"id":"e1"`, `"id":"a"`},
		"wrong type":     {`"label":"A"`, `"label":5`},
	} {
		spec := strings.Replace(small, c[0], c[1], 1)
		if spec == small {
			t.Fatalf("%s: nothing replaced", name)
		}
		if b, err := New(KindDiagram, []byte(spec)); !errors.Is(err, ErrInvalid) || b.SVG() != "" {
			t.Errorf("%s: err %v, svg %q", name, err, b.SVG())
		}
	}
}

// A bad step costs the picture its steps, never the picture.
func TestCheckSteps(t *testing.T) {
	with := func(steps string) string { return strings.TrimSuffix(small, "}") + `,"steps":` + steps + `}` }
	step := func(show, text string) string { return `{"show":` + show + `,"text":"` + text + `"}` }
	good := step(`["a","e1","b"]`, "one\\n two\\u202e")
	b := mustNew(t, with(`[`+good+`,`+step(`["b"]`, strings.Repeat("ب", maxStepText))+`]`))
	if len(b.Steps) != 2 || b.StepsErr != nil || b.Steps[0].IDs() != "a e1 b" || b.Steps[0].Text != "one two" {
		t.Errorf("steps %+v, err %v", b.Steps, b.StepsErr)
	}
	mustNew(t, with(`[`+strings.Repeat(good+",", maxSteps-1)+good+`]`))
	for _, spec := range []string{small, with(`[]`), with(`null`)} {
		if b := mustNew(t, spec); len(b.Steps) > 0 || b.StepsErr != nil {
			t.Errorf("%s: steps %+v, err %v", spec, b.Steps, b.StepsErr)
		}
	}
	for name, steps := range map[string]string{
		"unknown id": `[` + good + `,` + step(`["a","zz"]`, "x") + `]`,
		"shows none": `[` + step(`[]`, "x") + `]`,
		"no text":    `[` + step(`["a"]`, " ") + `]`,
		"long text":  `[` + step(`["a"]`, strings.Repeat("t", maxStepText+1)) + `]`,
		"too many":   `[` + strings.Repeat(good+",", maxSteps) + good + `]`,
		"wrong type": `[` + step(`"a"`, "x") + `]`,
		"no array":   `"a"`,
	} {
		b := mustNew(t, with(steps))
		if b.Steps != nil || !errors.Is(b.StepsErr, ErrInvalid) || b.SVG() == "" {
			t.Errorf("%s: steps %+v, err %v", name, b.Steps, b.StepsErr)
		}
	}
}

// The AI is told the limits that New applies (T27.4).
func TestSchemaLimits(t *testing.T) {
	raw, err := schema.GetSchemaBytes("ai-lesson-output.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	type node struct {
		MaxLength, MinItems, MaxItems, Maximum int
		Pattern                                string
		Enum                                   []string
		Properties                             map[string]*node
		Items                                  *node
	}
	var s struct {
		Defs map[string]*node `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	d := s.Defs["diagram"].Properties
	n, e, st := d["nodes"].Items.Properties, d["edges"].Items.Properties, d["steps"].Items.Properties
	for what, c := range map[string][2]any{
		"title": {d["title"].MaxLength, maxTitle}, "text": {d["text"].MaxLength, maxText},
		"min nodes": {d["nodes"].MinItems, minNodes}, "max nodes": {d["nodes"].MaxItems, maxNodes}, "edges": {d["edges"].MaxItems, maxEdges},
		"node label": {n["label"].MaxLength, maxLabel}, "edge label": {e["label"].MaxLength, maxLabel},
		"steps": {d["steps"].MaxItems, maxSteps}, "step text": {st["text"].MaxLength, maxStepText}, "step show": {st["show"].MinItems, 1},
		"id": {d["id"].Pattern, idRe.String()}, "node id": {n["id"].Pattern, idRe.String()}, "edge id": {e["id"].Pattern, idRe.String()},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: schema %v, code %v", what, c[0], c[1])
		}
	}
	q := s.Defs["sequence"].Properties
	a, m := q["actors"].Items.Properties, q["messages"].Items.Properties
	for what, c := range map[string][2]any{
		"title": {q["title"].MaxLength, maxTitle}, "text": {q["text"].MaxLength, maxText},
		"min actors": {q["actors"].MinItems, minActors}, "max actors": {q["actors"].MaxItems, maxActors},
		"min messages": {q["messages"].MinItems, minMessages}, "max messages": {q["messages"].MaxItems, maxMessages},
		"actor label": {a["label"].MaxLength, maxLabel}, "message label": {m["label"].MaxLength, maxLabel}, "message text": {m["text"].MaxLength, maxStepText},
		"id": {q["id"].Pattern, idRe.String()}, "actor id": {a["id"].Pattern, idRe.String()},
	} {
		if c[0] != c[1] {
			t.Errorf("sequence %s: schema %v, code %v", what, c[0], c[1])
		}
	}
	k := s.Defs["check"].Properties
	o := k["options"].Items.Properties
	for what, c := range map[string][2]any{
		"question": {k["question"].MaxLength, maxQuestion}, "code": {k["code"].MaxLength, maxCode}, "id": {k["id"].Pattern, idRe.String()},
		"min options": {k["options"].MinItems, minOptions}, "max options": {k["options"].MaxItems, maxOptions},
		"option": {o["text"].MaxLength, maxOption}, "feedback": {o["feedback"].MaxLength, maxFeedback},
	} {
		if c[0] != c[1] {
			t.Errorf("check %s: schema %v, code %v", what, c[0], c[1])
		}
	}
	tr := s.Defs["trace"].Properties
	ts := tr["steps"].Items.Properties
	v, row := ts["vars"].Items.Properties, ts["rows"].Items.Properties
	for what, c := range map[string][2]any{
		"title": {tr["title"].MaxLength, maxTitle}, "text": {tr["text"].MaxLength, maxText}, "id": {tr["id"].Pattern, idRe.String()},
		"language": {tr["language"].MaxLength, maxLanguage}, "code": {tr["code"].MaxLength, maxTraceCode},
		"steps": {tr["steps"].MaxItems, maxTraceSteps}, "min steps": {tr["steps"].MinItems, 1}, "line": {ts["line"].Maximum, maxLines}, "step text": {ts["text"].MaxLength, maxStepText},
		"vars": {ts["vars"].MaxItems, maxVars}, "rows": {ts["rows"].MaxItems, maxRows}, "cells": {row["cells"].MaxItems, maxCells},
		"name": {v["name"].MaxLength, maxName}, "value": {v["value"].MaxLength, maxValue}, "row name": {row["name"].MaxLength, maxName}, "cell": {row["cells"].Items.MaxLength, maxCell},
	} {
		if c[0] != c[1] {
			t.Errorf("trace %s: schema %v, code %v", what, c[0], c[1])
		}
	}
	x := s.Defs["explorer"].Properties
	ax, sl, cu := x["x"].Properties, x["sliders"].Items.Properties, x["curves"].Items.Properties
	for what, c := range map[string][2]any{
		"title": {x["title"].MaxLength, maxTitle}, "text": {x["text"].MaxLength, maxText}, "id": {x["id"].Pattern, idRe.String()},
		"x name": {ax["name"].Pattern, idRe.String()}, "x label": {ax["label"].MaxLength, maxLabel}, "y label": {x["y_label"].MaxLength, maxLabel},
		"sliders": {x["sliders"].MaxItems, maxSliders}, "slider name": {sl["name"].Pattern, idRe.String()}, "slider label": {sl["label"].MaxLength, maxLabel},
		"min curves": {x["curves"].MinItems, 1}, "curves": {x["curves"].MaxItems, maxCurves}, "curve label": {cu["label"].MaxLength, maxLabel}, "formula": {cu["expr"].MaxLength, maxExpr},
	} {
		if c[0] != c[1] {
			t.Errorf("explorer %s: schema %v, code %v", what, c[0], c[1])
		}
	}
	for _, kind := range m["kind"].Enum {
		if _, err := New(KindSequence, []byte(strings.Replace(smallSeq, `"kind":"request"`, `"kind":"`+kind+`"`, 1))); err != nil {
			t.Error(err)
		}
	}
	for _, style := range n["style"].Enum {
		mustNew(t, strings.Replace(small, `"style":"box"`, `"style":"`+style+`"`, 1))
	}
}

func TestLayoutNoOverlap(t *testing.T) {
	words := []string{"Runnable", "در انتظار", "مقدار کپی‌شده", "سرور احراز هویت", "Load Balancer", "صف کارها", "پایان", "تخصیص روی Heap", strings.Repeat("W", maxLabel)}
	labels := []string{"", "", "پذیرش", "ارسال توکن", "timeout", "بازگشت نتیجه به کاربر"}
	for seed := range uint64(5000) {
		r := rand.New(rand.NewPCG(seed, 0))
		n := minNodes + r.IntN(maxNodes-minNodes+1)
		d := &Diagram{}
		for i := range n {
			d.Nodes = append(d.Nodes, Node{fmt.Sprint("n", i), words[r.IntN(len(words))], "box"})
		}
		add := func(a, b int) {
			d.Edges = append(d.Edges, Edge{fmt.Sprint("e", len(d.Edges)), fmt.Sprint("n", a), fmt.Sprint("n", b), labels[r.IntN(len(labels))]})
		}
		for i := 1; i < n; i++ {
			add(r.IntN(i), i)
		}
		for range r.IntN(maxEdges - len(d.Edges) + 1) {
			if a, b := r.IntN(n), r.IntN(n); a != b {
				add(a, b)
			}
		}
		boxes, _, w, h := layout(d)
		for i, a := range boxes {
			if a.x-a.w/2 < 0 || a.x+a.w/2 > w || a.y-a.h/2 < 0 || a.y+a.h/2 > h {
				t.Fatalf("seed %d: box %+v is outside %.0fx%.0f", seed, a, w, h)
			}
			for _, b := range boxes[i+1:] {
				if math.Abs(a.x-b.x) < (a.w+b.w)/2-.5 && math.Abs(a.y-b.y) < (a.h+b.h)/2-.5 {
					t.Fatalf("seed %d: %v overlaps %v", seed, a.label, b.label)
				}
			}
		}
	}
}

func TestLabelDirection(t *testing.T) {
	for label, want := range map[string]string{
		"Goroutineهای زیاد":        `direction="rtl" class="">Goroutineهای زیاد<`,
		"ساخت array تازه و buffer": `direction="rtl" class="">buffer<`, // a Latin line of a Persian label
		"fib(2)":                   `direction="ltr" class="">fib(2)<`,
	} {
		if svg := mustNew(t, strings.Replace(small, `"label":"A"`, `"label":"`+label+`"`, 1)).SVG(); !strings.Contains(svg, want) {
			t.Errorf("%s: no %s in\n%s", label, want, svg)
		}
	}
}

func TestWrap(t *testing.T) {
	for s, want := range map[string]string{
		"base: len 5, cap 5":           "base: len 5,|cap 5",
		"Go runtime scheduler":         "Go runtime|scheduler",
		strings.Repeat("W", 20) + " 5": strings.Repeat("W", 20) + "|5",
	} {
		if got := strings.Join(wrap(s, wrapAt), "|"); got != want {
			t.Errorf("wrap(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestSVGEscapes(t *testing.T) {
	evil := `</text><script>x\"'&\u202e\u0000`
	js := func(s string) string { return `"` + s + `"` }
	spec := strings.NewReplacer(`"title":"T"`, `"title":`+js(evil), `"label":"A"`, `"label":`+js(evil), `"label":""`, `"label":`+js(evil)).Replace(small)
	if !json.Valid([]byte(spec)) {
		t.Fatal("bad test spec")
	}
	svg := mustNew(t, spec).SVG()
	if strings.Contains(svg, "<script") || strings.ContainsAny(svg, "\u202e\x00") || strings.Contains(svg, "style=") {
		t.Errorf("unsafe SVG:\n%s", svg)
	}
	texts, dec := 0, xml.NewDecoder(strings.NewReader(svg))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not well-formed: %v\n%s", err, svg)
		}
		if c, ok := tok.(xml.CharData); ok && string(c) == `</text><script>x"'&` {
			texts++
		}
	}
	if texts != 2 {
		t.Errorf("%d of 2 labels kept their text:\n%s", texts, svg)
	}
}

func TestSVGGolden(t *testing.T) {
	spec, err := os.ReadFile("testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	b := mustNew(t, string(spec))
	got := b.SVG() + "\n"
	for range 5 {
		if b.SVG()+"\n" != got {
			t.Fatal("the same spec gave two pictures")
		}
	}
	golden(t, "testdata/goroutine.golden.svg", got)
}

func golden(t *testing.T, file, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("missing golden (run go test ./internal/viz -update): %v", err)
	}
	if got != string(want) {
		t.Errorf("SVG changed; run with -update and look at it\n%s", got)
	}
}
