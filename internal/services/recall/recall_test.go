package recall

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"learninghub/internal/ai"
	"learninghub/internal/domain"
)

func TestCoverage(t *testing.T) {
	r, err := Validate(json.RawMessage(`{"keywords":[
		{"term":"slice","covered":true,"evidence":"a  slice\nhas capacity"},
		{"term":"MAP","covered":true,"evidence":"never said this"},
		{"term":"invented","covered":true,"evidence":"a slice"},
		{"term":"chan","covered":false,"evidence":""}],"misconceptions":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	n, missed := Coverage([]string{"slice", "map", "chan", "defer"}, r, "I know a slice has capacity")
	if n != 1 || !slices.Equal(missed, []string{"map", "chan", "defer"}) {
		t.Errorf("covered %d missed %v; want 1 and [map chan defer]", n, missed)
	}
}

func TestValidateAndCheckText(t *testing.T) {
	for _, raw := range []string{`{}`, `{"keywords":[],"misconceptions":[],"x":1}`, `{"keywords":[{"term":"a","covered":true}],"misconceptions":[]}`} {
		if _, err := Validate(json.RawMessage(raw)); !errors.Is(err, ai.ErrInvalidOutput) {
			t.Errorf("%s: err = %v, want ErrInvalidOutput", raw, err)
		}
	}
	if _, err := CheckText(" \n"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("empty text: %v", err)
	}
}
