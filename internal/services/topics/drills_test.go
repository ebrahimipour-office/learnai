package topics_test

import (
	"testing"

	"learninghub/internal/services/topics"
)

func TestDiffLine(t *testing.T) {
	for _, c := range []struct {
		pred, real string
		want       int
	}{
		{"a\nb\n", "a\nb\n", 0},
		{"a  \r\nb\r\n\r\n\n", "a\nb\n", 0}, // CRLF, trailing spaces and blank lines
		{"a\nc", "a\nb\n", 2},
		{"a", "a\nb", 2},
		{"a\nb\nc", "a\nb", 3},
		{" a", "a", 1}, // leading space counts
		{"", "a", 1},
	} {
		if got := topics.DiffLine(c.pred, c.real); got != c.want {
			t.Errorf("DiffLine(%q, %q) = %d, want %d", c.pred, c.real, got, c.want)
		}
	}
}
