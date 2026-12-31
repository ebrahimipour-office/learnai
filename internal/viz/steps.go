package viz

import (
	"encoding/json"
	"strings"
)

const (
	maxSteps    = 10
	maxStepText = 300
)

// Step is one position of the player (app.js): the parts of the picture it lights up, and a sentence.
type Step struct {
	Show []string
	Text string
}

// IDs is Show as an HTML attribute; an id has no space.
func (s Step) IDs() string { return strings.Join(s.Show, " ") }

// Dir is for the dir attribute of Text.
func (s Step) Dir() string { return Dir(s.Text) }

// parseSteps reads the steps of a spec; known are the ids they may show. No steps is not an error.
func parseSteps(spec []byte, known map[string]bool) ([]Step, error) {
	var s struct{ Steps []Step }
	if err := json.Unmarshal(spec, &s); err != nil {
		return nil, invalid("steps: %v", err)
	}
	if n := len(s.Steps); n > maxSteps {
		return nil, invalid("%d steps, over %d", n, maxSteps)
	}
	for i := range s.Steps {
		st := &s.Steps[i]
		if len(st.Show) == 0 {
			return nil, invalid("step %d shows nothing", i+1)
		}
		for _, id := range st.Show {
			if !known[id] {
				return nil, invalid("step %d shows unknown id %q", i+1, id)
			}
		}
		st.Text = clean(st.Text)
		if err := length("step text", st.Text, 1, maxStepText); err != nil {
			return nil, err
		}
	}
	return s.Steps, nil
}
