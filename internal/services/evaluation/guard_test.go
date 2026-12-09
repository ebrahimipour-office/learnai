package evaluation

import (
	"testing"

	"learninghub/internal/fsx"
)

func TestQuoteInAnswer(t *testing.T) {
	ans := []byte("@hub:x\n[q01] t\n" + fsx.AnswerMarker + "\nمقدار   صفر\nاست.\n")
	for q, want := range map[string]bool{"مقدار صفر است.": true, "  مقدار\tصفر ": true, "ساختگی": false, "": false} {
		if got := QuoteInAnswer(ans, q); got != want {
			t.Errorf("QuoteInAnswer(%q) = %v, want %v", q, got, want)
		}
	}
}
