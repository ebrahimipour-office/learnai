package lessons_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"learninghub/internal/ai"
	"learninghub/internal/render"
	"learninghub/internal/services/lessons"
	"learninghub/internal/viz"
)

// diagram is a small valid diagram; edits are old, new pairs applied to its JSON.
func diagram(id string, edits ...string) json.RawMessage {
	s := `{"id":"` + id + `","title":"T","text":"text of ` + id + `","nodes":[{"id":"a","label":"A","style":"box"},{"id":"b","label":"B","style":"state"}],"edges":[{"id":"e1","from":"a","to":"b","label":""}]}`
	return json.RawMessage(strings.NewReplacer(edits...).Replace(s))
}

// withDiagrams is output(text) with a diagrams field; nil leaves the field out.
func withDiagrams(t *testing.T, text string, diagrams any) json.RawMessage {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(output(text, "k"), &m); err != nil {
		t.Fatal(err)
	}
	if diagrams != nil {
		m["diagrams"] = diagrams
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// T27.4: pictures are checked one by one and never make the output invalid.
func TestValidateBlocks(t *testing.T) {
	long := strings.Repeat("ب", 41)
	fence := func(id string) string {
		b, err := viz.New(viz.KindDiagram, diagram(id))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(b.Fence())
	}
	type list = []json.RawMessage
	var many list
	manyMD, manyWant := "# درس", "# درس"
	for i := range 6 {
		id := fmt.Sprintf("d%d", i)
		many = append(many, diagram(id))
		manyMD += "\n\n{{viz:" + id + "}}"
		if i < 5 {
			manyWant += "\n\n" + fence(id)
		}
	}
	manyWant += "\n\n[شکل: T] text of d5"
	var big list
	bigMD := "# درس"
	for i := range 5 { // each under 16 KB, over 64 KB together
		id := fmt.Sprintf("d%d", i)
		big = append(big, diagram(id, `"title"`, `"note":"`+strings.Repeat("n", 15<<10)+`","title"`))
		bigMD += "\n\n{{viz:" + id + "}}"
	}

	badStep := diagram("d1", `"label":""}]`, `"label":""}],"steps":[{"show":["zz"],"text":"x"}]`)
	for _, c := range []struct {
		name, md string
		diagrams any
		want     string // "" = not compared
		dropped  string // keys
	}{
		{"no field", "# درس یک\n\nمتن", nil, "# درس یک\n\nمتن", ""},
		{"empty", "# درس یک\n\nمتن", list{}, "# درس یک\n\nمتن", ""},
		{"null field", "# درس یک\n\nمتن", json.RawMessage("null"), "# درس یک\n\nمتن", ""},
		{"not an array", "# درس یک\n\n{{viz:d1}}\n\nمتن", "x", "# درس یک\n\n\n\nمتن", ""},
		{"one", "# درس\n\nقبل\n\n{{viz:d1}}\n\nبعد", list{diagram("d1")}, "# درس\n\nقبل\n\n" + fence("d1") + "\n\nبعد", ""},
		{"tight lines", "# درس\r\nقبل\r\n  {{ viz: d1 }} \r\nبعد", list{diagram("d1")}, "# درس\r\nقبل\n\n" + fence("d1") + "\n\nبعد", ""},
		{"good and bad", "# درس\n\n{{viz:d1}}\n\n{{viz:d2}}\n\nبعد", list{diagram("d1"), diagram("d2", `"label":"A"`, `"label":"`+long+`"`)},
			"# درس\n\n" + fence("d1") + "\n\n[شکل: T] text of d2\n\nبعد", "d2"},
		{"bad id", "# درس\n\n{{viz:D-1}}", list{diagram("D-1")}, "# درس\n\n[شکل: T] text of D-1", "D-1"},
		{"bad without text", "# درس\n\n{{viz:d1}}\n\nبعد", list{json.RawMessage(`{"id":"d1"}`)}, "# درس\n\n\n\nبعد", "d1"},
		{"bad step", "# درس\n\n{{viz:d1}}", list{badStep}, "# درس\n\n" + strings.Replace(fence("d1"), `"label":""}]`, `"label":""}],"steps":[{"show":["zz"],"text":"x"}]`, 1), "d1"}, // still drawn
		{"not an object", "# درس\n\nمتن اصلی", list{json.RawMessage(`5`)}, "# درس\n\nمتن اصلی", ""},
		{"markup in the text", "# درس\n\n{{viz:d1}}", list{diagram("d1", `"style":"box"`, `"style":"x"`, "text of d1", "*p <T> a_b_c `x` [y](z) \\\\")},
			"# درس\n\n[شکل: T] \\*p \\<T> a\\_b\\_c \\`x\\` \\[y\\](z) \\\\", "d1"},
		{"no marker", "# درس\n\nمتن اصلی", list{diagram("d1")}, "# درس\n\nمتن اصلی", "d1"},
		{"no picture", "# درس\n\n{{viz:d9}}\n\nمتن", list{}, "# درس\n\n\n\nمتن", ""},
		{"inside a sentence", "# درس\n\nشکل {{viz:d1}} را ببینید", list{diagram("d1")}, "# درس\n\nشکل  را ببینید", "d1"},
		{"two markers", "# درس\n\n{{viz:d1}}\n\nوسط\n\n{{viz:d1}}", list{diagram("d1")}, "# درس\n\n" + fence("d1") + "\n\nوسط", ""},
		{"same id twice", "# درس\n\n{{viz:d1}}", list{diagram("d1"), diagram("d1", "text of", "other")}, "# درس\n\n" + fence("d1"), "d1"},
		{"in code", "# درس\n\n```txt\n{{viz:d1}}\n```\n\nبعد", list{diagram("d1")}, "# درس\n\n```txt\n{{viz:d1}}\n```\n\nبعد", "d1"},
		{"in a list", "# درس\n\n1. یک\n\n   {{viz:d1}}\n\n2. دو", list{diagram("d1")}, "# درس\n\n1. یک\n\n" + fence("d1") + "\n\n2. دو", ""},
		{"too many", manyMD, many, manyWant, "d5"},
		{"too big", bigMD, big, "", "d4"},
	} {
		out, err := lessons.Validate(withDiagrams(t, c.md, c.diagrams), 0)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.want != "" && out.LessonMarkdown != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, out.LessonMarkdown, c.want)
		}
		var keys []string
		for _, d := range out.Dropped {
			if d.Reason == "" {
				t.Errorf("%s: %s dropped without a reason", c.name, d.Key)
			}
			if d.Key != "" {
				keys = append(keys, d.Key)
			}
		}
		if got := strings.Join(keys, ","); got != c.dropped {
			t.Errorf("%s: dropped %q, want %q", c.name, got, c.dropped)
		}
		for _, f := range viz.Find([]byte(out.LessonMarkdown)) {
			if f.Err != nil {
				t.Errorf("%s: stored picture %s cannot be drawn: %v", c.name, f.Key, f.Err)
			}
		}
		if c.name == "markup in the text" {
			if html := string(render.Markdown([]byte(out.LessonMarkdown))); !strings.Contains(html, "*p &lt;T&gt; a_b_c `x` [y](z) \\") {
				t.Errorf("the text reads differently on the page: %s", html)
			}
		}
	}

	// T27.6: both arrays share the markers, the ids and the limit of the lesson.
	seq := func(id string) json.RawMessage {
		return json.RawMessage(`{"id":"` + id + `","title":"S","text":"talk","actors":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"messages":[{"from":"a","to":"b","kind":"request","label":"L","text":"x"},{"from":"b","to":"a","kind":"reply","label":"M","text":"y"}]}`)
	}
	raw, err := json.Marshal(map[string]any{"keywords": list{}, "suggestions": list{},
		"lesson_markdown": "# درس\n\n{{viz:s1}}\n\n{{viz:d0}}\n\n{{viz:d1}}\n\n{{viz:d2}}\n\n{{viz:d3}}\n\n{{viz:s2}}",
		"diagrams":        many[:4], "sequences": list{seq("s1"), seq("d1"), seq("s2")}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := lessons.Validate(raw, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, f := range viz.Find([]byte(out.LessonMarkdown)) {
		kinds = append(kinds, f.Key+" "+f.Kind)
	}
	if got := strings.Join(kinds, ","); got != "s1 sequence,d0 diagram,d1 diagram,d2 diagram,d3 diagram" ||
		len(out.Dropped) != 2 || out.Dropped[0].Key != "d1" || out.Dropped[1].Key != "s2" || !strings.HasSuffix(out.LessonMarkdown, "[شکل: S] talk") {
		t.Errorf("pictures %s, dropped %+v in\n%s", got, out.Dropped, out.LessonMarkdown)
	}

	// T27.7: questions have a limit of their own; the text of a dropped one does not tell the answer.
	check := func(id string) json.RawMessage {
		return json.RawMessage(`{"id":"` + id + `","question":"Q ` + id + `","code":"","options":[{"text":"no","correct":false,"feedback":"bad"},{"text":"yes","correct":true,"feedback":"good"}]}`)
	}
	raw, err = json.Marshal(map[string]any{"keywords": list{}, "suggestions": list{},
		"lesson_markdown": manyMD + "\n\n{{viz:c1}}\n\n{{viz:c2}}\n\n{{viz:c3}}\n\n{{viz:c4}}",
		"diagrams":        many[:5], "checks": list{check("c1"), check("c2"), check("c3"), check("c4")}})
	if err != nil {
		t.Fatal(err)
	}
	if out, err = lessons.Validate(raw, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(viz.Find([]byte(out.LessonMarkdown))); n != 8 || len(out.Dropped) != 1 || out.Dropped[0].Key != "c4" ||
		!strings.HasSuffix(out.LessonMarkdown, `\[پرسش] Q c4 (no | yes)`) && !strings.HasSuffix(out.LessonMarkdown, `[پرسش] Q c4 (no | yes)`) {
		t.Errorf("%d blocks, dropped %+v in\n%s", n, out.Dropped, out.LessonMarkdown)
	}

	// T27.8: a trace is a picture like the others; one at a line that is not there becomes its text.
	trace := func(id string, line int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":"%s","title":"R","text":"run","language":"Go","code":"x := 1","steps":[{"line":%d,"text":"s","vars":[{"name":"x","value":"1"}],"rows":[]}]}`, id, line))
	}
	raw, err = json.Marshal(map[string]any{"keywords": list{}, "suggestions": list{},
		"lesson_markdown": "# درس\n\n{{viz:t1}}\n\n{{viz:t2}}\n\n{{viz:d0}}\n\n{{viz:d1}}\n\n{{viz:d2}}\n\n{{viz:d3}}\n\n{{viz:d4}}",
		"diagrams":        many[:5], "traces": list{trace("t1", 1), trace("t2", 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if out, err = lessons.Validate(raw, 0); err != nil {
		t.Fatal(err)
	}
	if f := viz.Find([]byte(out.LessonMarkdown)); len(f) != 5 || f[0].Kind != viz.KindTrace || len(out.Dropped) != 2 ||
		out.Dropped[0].Key != "t2" || out.Dropped[1].Key != "d4" || !strings.Contains(out.LessonMarkdown, "[شکل: R] run") {
		t.Errorf("%d blocks, dropped %+v in\n%s", len(f), out.Dropped, out.LessonMarkdown)
	}

	// T27.9: so is a chart; one whose formula has an unknown name becomes its text.
	explore := func(id, expr string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":"%s","title":"E","text":"chart","x":{"name":"n","label":"n","min":0,"max":9},"y_label":"y","sliders":[],"curves":[{"label":"a","expr":"%s"}]}`, id, expr))
	}
	raw, err = json.Marshal(map[string]any{"keywords": list{}, "suggestions": list{},
		"lesson_markdown": "# درس\n\n{{viz:x1}}\n\n{{viz:x2}}", "explorers": list{explore("x1", "2*n"), explore("x2", "2*k")}})
	if err != nil {
		t.Fatal(err)
	}
	if out, err = lessons.Validate(raw, 0); err != nil {
		t.Fatal(err)
	}
	if f := viz.Find([]byte(out.LessonMarkdown)); len(f) != 1 || f[0].Kind != viz.KindExplore || len(out.Dropped) != 1 ||
		out.Dropped[0].Key != "x2" || !strings.Contains(out.LessonMarkdown, "[شکل: E] chart") {
		t.Errorf("%d blocks, dropped %+v in\n%s", len(f), out.Dropped, out.LessonMarkdown)
	}

	// The rest of the output is as strict as before.
	for _, raw := range []string{`{"diagrams":[]}`, `[]`, `null`, `{"lesson_markdown":"# a long lesson","keywords":[],"suggestions":[],"diagrams":[],"x":1}`,
		`{"lesson_markdown":"\n\n{{viz:d1}}\n\n","keywords":[],"suggestions":[],"diagrams":[]}`} {
		if _, err := lessons.Validate(json.RawMessage(raw), 0); ai.Code(err) != "invalid_output" {
			t.Errorf("%s: %v, want invalid output", raw, err)
		}
	}
}
