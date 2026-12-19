package evaluation

import (
	"testing"

	"learninghub/internal/fsx"
)

func TestQuoteInAnswer(t *testing.T) {
	ans := []byte("@hub:x\n[q01] t\n" + fsx.AnswerMarker + "\nمقدار   صفر\nاست. برش‌ها را با append بسازید. x\n")
	for _, c := range []struct {
		q, kw string
		want  bool
	}{
		{"مقدار صفر است.", "", true},
		{"  مقدار\tصفر ", "", true},
		{"برشها را با append", "", true},   // no ZWNJ in the quote
		{"برش ها را با APPEND", "", true},  // space for ZWNJ, case
		{"برشها را با appendي", "", false}, // ي is folded to ی, still not in the answer
		{"مقدار صفر اسـت", "", true},       // kashida
		{"ساختگی است و نیست", "", false},
		{"", "", false},
		{"x", "", false},             // one letter is in every answer
		{"x", "slice header", false}, // a short quote does not prove a long keyword
		{"برش", "برش", true},         // unless the keyword itself is short
	} {
		if got := QuoteInAnswer(ans, c.q, c.kw); got != c.want {
			t.Errorf("QuoteInAnswer(%q, %q) = %v, want %v", c.q, c.kw, got, c.want)
		}
	}
}
