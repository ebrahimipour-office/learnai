package viz

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

const smallSeq = `{"id":"s1","title":"T","text":"X","actors":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"messages":[{"from":"a","to":"b","kind":"request","label":"L","text":"one"},{"from":"b","to":"a","kind":"reply","label":"M","text":"two"}]}`

func TestCheckSequence(t *testing.T) {
	b, err := New(KindSequence, []byte(smallSeq))
	if err != nil || b.StepsErr != nil || len(b.Steps) != 2 || b.Steps[0].IDs() != "a 1 b" || b.Steps[1].IDs() != "b 2 a" || b.Steps[1].Text != "two" {
		t.Fatalf("steps %+v, err %v, %v", b.Steps, err, b.StepsErr)
	}
	for _, id := range []string{"a", "b", "1", "2"} { // what the player looks for
		if strings.Count(b.SVG(), `data-id="`+id+`"`) != 1 {
			t.Errorf("no part %s in %s", id, b.SVG())
		}
	}
	if f := Find([]byte(b.Fence())); len(f) != 1 || f[0].Err != nil || f[0].Kind != KindSequence || f[0].SHA256 != b.SHA256 {
		t.Errorf("fence round trip: %+v", f)
	}
	msg := `{"from":"a","to":"b","kind":"request","label":"L","text":"x"},`
	for name, c := range map[string][2]string{
		"one actor":     {`,{"id":"b","label":"B"}`, ``},
		"many actors":   {`"actors":[`, `"actors":[{"id":"c","label":"C"},{"id":"d","label":"D"},{"id":"e","label":"E"},`},
		"same actor":    {`{"id":"b"`, `{"id":"a"`},
		"bad actor":     {`{"id":"b"`, `{"id":"1"`},
		"no label":      {`"label":"A"`, `"label":" "`},
		"long label":    {`"label":"A"`, `"label":"` + strings.Repeat("ب", maxLabel+1) + `"`},
		"one message":   {`,{"from":"b","to":"a","kind":"reply","label":"M","text":"two"}`, ``},
		"many messages": {`"messages":[`, `"messages":[` + strings.Repeat(msg, maxMessages-1)},
		"to itself":     {`"to":"b"`, `"to":"a"`},
		"unknown actor": {`"to":"b"`, `"to":"z"`},
		"kind":          {`"kind":"reply"`, `"kind":"reply\" onload=\"x"`},
		"empty message": {`"label":"L"`, `"label":""`},
		"long message":  {`"label":"L"`, `"label":"` + strings.Repeat("t", maxLabel+1) + `"`},
		"wrong type":    {`"label":"L"`, `"label":5`},
	} {
		spec := strings.Replace(smallSeq, c[0], c[1], 1)
		if spec == smallSeq {
			t.Fatalf("%s: nothing replaced", name)
		}
		if b, err := New(KindSequence, []byte(spec)); !errors.Is(err, ErrInvalid) || b.SVG() != "" {
			t.Errorf("%s: err %v, svg %q", name, err, b.SVG())
		}
	}
	for _, text := range []string{"", strings.Repeat("t", maxStepText+1)} {
		b, err := New(KindSequence, []byte(strings.Replace(smallSeq, `"text":"one"`, `"text":"`+text+`"`, 1)))
		if err != nil || b.Steps != nil || !errors.Is(b.StepsErr, ErrInvalid) || b.SVG() == "" {
			t.Errorf("a bad message text must cost the steps only: %v, %v, %+v", err, b.StepsErr, b.Steps)
		}
	}
}

func TestSequenceEscapes(t *testing.T) {
	evil := `</text><script>x\"'&`
	b, err := New(KindSequence, []byte(strings.NewReplacer(`"T"`, `"`+evil+`"`, `"A"`, `"`+evil+`"`, `"L"`, `"`+evil+`"`).Replace(smallSeq)))
	if err != nil {
		t.Fatal(err)
	}
	if svg := b.SVG(); strings.Contains(svg, "<script") || strings.Contains(svg, "style=") || strings.Count(svg, "&lt;script&gt;") != 3 {
		t.Errorf("unsafe SVG:\n%s", svg)
	}
}

// Labels stay in the frame, between their own two lifelines and off the other rows.
func TestSequenceLayout(t *testing.T) {
	words := []string{"A", "Browser", "سرور احراز هویت", "SYN-ACK, seq=300", "نام و ایمیل کاربر، برای نمایش در صفحه", strings.Repeat("W", maxLabel)}
	for seed := range uint64(5000) {
		r := rand.New(rand.NewPCG(seed, 0))
		s := &Sequence{RTL: seed%2 == 0}
		n := minActors + r.IntN(maxActors-minActors+1)
		for i := range n {
			s.Actors = append(s.Actors, Actor{fmt.Sprint("a", i), words[r.IntN(len(words))]})
		}
		for range minMessages + r.IntN(maxMessages-minMessages+1) {
			from := r.IntN(n)
			to := (from + 1 + r.IntN(n-1)) % n
			s.Messages = append(s.Messages, Message{From: fmt.Sprint("a", from), To: fmt.Sprint("a", to), Label: words[r.IntN(len(words))]})
		}
		actors, rows, w, h := s.layout()
		top := 0.0
		for i, a := range actors {
			if a.x-a.w/2 < 3.9 || a.x+a.w/2 > w-3.9 {
				t.Fatalf("seed %d: actor %v is outside %.0f", seed, a.label, w)
			}
			if i > 0 && math.Abs(a.x-actors[i-1].x) < (a.w+actors[i-1].w)/2+gapX-.5 || i > 0 && (a.x < actors[i-1].x) != s.RTL {
				t.Fatalf("seed %d: actors %d and %d are out of place", seed, i-1, i)
			}
			top = max(top, a.y+a.h/2)
		}
		for i, m := range rows {
			if m.x-m.w/2 < min(m.x0, m.x1)+msgPad/2-.5 || m.x+m.w/2 > max(m.x0, m.x1)-msgPad/2+.5 {
				t.Fatalf("seed %d: message %d %v is wider than its arrow", seed, i, m.label)
			}
			if m.y-m.h/2 < top || m.y+m.h/2 > m.line {
				t.Fatalf("seed %d: message %d overlaps", seed, i)
			}
			top = m.line
		}
		if top > h {
			t.Fatalf("seed %d: the last arrow is outside", seed)
		}
	}
}

// login is Persian (first actor on the right, one message across three columns), handshake English.
func TestSequenceGolden(t *testing.T) {
	for _, name := range []string{"login", "handshake"} {
		spec, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		b, err := New(KindSequence, spec)
		if err != nil || b.StepsErr != nil {
			t.Fatal(name, err, b.StepsErr)
		}
		golden(t, "testdata/"+name+".golden.svg", b.SVG()+"\n")
		actors, _, _, _ := b.drawing.(*Sequence).layout()
		if rtl := actors[0].x > actors[1].x; rtl != (name == "login") {
			t.Errorf("%s: first actor on the right: %v", name, rtl)
		}
	}
}
