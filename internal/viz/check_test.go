package viz

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const smallCheck = `{"id":"c1","question":"Q","code":"","options":[{"text":"A","correct":false,"feedback":"no"},{"text":"B","correct":true,"feedback":"yes"}]}`

func TestCheckQuestion(t *testing.T) {
	spec, err := os.ReadFile("testdata/select.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(KindCheck, spec)
	if err != nil {
		t.Fatal(err)
	}
	if b.Check == nil || len(b.Check.Options) != 3 || !strings.Contains(b.Check.Code, "\n\tfmt.Println") || b.Title != "" || b.SVG() != "" {
		t.Errorf("block %+v", b)
	}
	// Search and the AI see the question and its options, never the answer.
	if got, want := b.Plain(), "[پرسش] خروجی این برنامه چیست؟ (sent | full | برنامه deadlock می‌شود)"; got != want {
		t.Errorf("plain %q, want %q", got, want)
	}
	found := Find([]byte("a\n\n" + b.Fence() + "\nb\n"))
	if len(found) != 1 || found[0].Err != nil || found[0].SHA256 != b.SHA256 {
		t.Errorf("fence does not come back: %+v", found)
	}

	b, err = New(KindCheck, []byte(strings.Replace(smallCheck, `"code":""`, `"code":"\r\n  a\u202e\r\n\tb\u0007 \n\n"`, 1)))
	if err != nil || b.Check.Code != "  a\n\tb" {
		t.Errorf("code %+v, err %v", b.Check, err)
	}

	option := `{"text":"A","correct":false,"feedback":"no"}`
	for name, c := range map[string][2]string{
		"bad id":        {`"id":"c1"`, `"id":"C 1"`},
		"no question":   {`"question":"Q"`, `"question":" "`},
		"long question": {`"question":"Q"`, `"question":"` + strings.Repeat("ب", maxQuestion+1) + `"`},
		"long code":     {`"code":""`, `"code":"` + strings.Repeat("x", maxCode+1) + `"`},
		"one option":    {option + ",", ""},
		"six options":   {option, option + strings.Repeat(`,{"text":"x","correct":false,"feedback":"n"}`, maxOptions-1)},
		"none correct":  {`"correct":true`, `"correct":false`},
		"two correct":   {`"correct":false`, `"correct":true`},
		"no feedback":   {`"feedback":"no"`, `"feedback":""`},
		"long feedback": {`"feedback":"no"`, `"feedback":"` + strings.Repeat("x", maxFeedback+1) + `"`},
		"empty option":  {`"text":"A"`, `"text":""`},
		"long option":   {`"text":"A"`, `"text":"` + strings.Repeat("x", maxOption+1) + `"`},
		"same option":   {`"text":"A"`, `"text":" B"`},
		"wrong type":    {`"correct":true`, `"correct":"yes"`},
	} {
		spec := strings.Replace(smallCheck, c[0], c[1], 1)
		if spec == smallCheck {
			t.Fatalf("%s: nothing replaced", name)
		}
		b, err := New(KindCheck, []byte(spec))
		if !errors.Is(err, ErrInvalid) || b.Check != nil {
			t.Errorf("%s: err %v, check %+v", name, err, b.Check)
		}
		if name == "none correct" && b.Plain() != "[پرسش] Q" {
			t.Errorf("a broken question reads %q", b.Plain())
		}
	}
}
