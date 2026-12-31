package viz

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	maxLines      = 25
	maxTraceCode  = 2000
	maxLanguage   = 20
	maxTraceSteps = 15
	maxVars       = 8
	maxRows       = 3
	maxCells      = 12
	maxName       = 40
	maxValue      = 80
	maxCell       = 20
)

// Trace is code run line by line. The values are what the AI says they are: nothing here runs the code.
type Trace struct {
	Language string
	Code     string
	Steps    []TraceStep
}

// TraceStep is the state right after Line ran.
type TraceStep struct {
	Line int // from 1
	Text string
	Vars []Var
	Rows []Row
}

// Var is a variable. Changed is New's: the step before has no such variable or another value for it.
type Var struct {
	Name, Value string
	Changed     bool `json:"-"`
}

// Row is an array, slice, stack or queue, drawn as cells from index 0. Mark are the indexes the step is about.
type Row struct {
	Name  string
	Cells []string
	Mark  []int
	View  []Cell `json:"-"`
}

// Cell is one of Row.Cells as the page shows it.
type Cell struct {
	Text            string
	Marked, Changed bool
}

// Line is one line of Code; N is from 1, as in TraceStep.Line.
type Line struct {
	N    int
	Text string
}

func (t *Trace) Lines() []Line {
	var out []Line
	for i, l := range strings.Split(t.Code, "\n") {
		out = append(out, Line{i + 1, l})
	}
	return out
}

// Dir is for the dir attribute of Text.
func (s TraceStep) Dir() string { return Dir(s.Text) }

func parseTrace(spec []byte) (*Trace, error) {
	var t Trace
	if err := json.Unmarshal(spec, &t); err != nil {
		return nil, invalid("%v", err)
	}
	t.Language = clean(t.Language)
	if err := length("language", t.Language, 1, maxLanguage); err != nil {
		return nil, err
	}
	t.Code = codeText(t.Code) // keeps blank lines at the start: the steps count them
	if err := length("code", t.Code, 1, maxTraceCode); err != nil {
		return nil, err
	}
	lines := len(t.Lines())
	if lines > maxLines {
		return nil, invalid("%d lines of code, over %d", lines, maxLines)
	}
	if n := len(t.Steps); n < 1 || n > maxTraceSteps {
		return nil, invalid("%d steps, want 1 to %d", n, maxTraceSteps)
	}
	for i := range t.Steps {
		s := &t.Steps[i]
		if s.Line < 1 || s.Line > lines {
			return nil, invalid("step %d is at line %d of %d", i+1, s.Line, lines)
		}
		s.Text = clean(s.Text)
		if err := length(fmt.Sprintf("text of step %d", i+1), s.Text, 1, maxStepText); err != nil {
			return nil, err
		}
		if err := s.parseValues(); err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	t.compare()
	return &t, nil
}

func (s *TraceStep) parseValues() error {
	if len(s.Vars) > maxVars || len(s.Rows) > maxRows {
		return invalid("%d variables and %d rows, over %d and %d", len(s.Vars), len(s.Rows), maxVars, maxRows)
	}
	names := map[string]bool{} // of variables and rows: the change of a value is found by its name
	name := func(p *string) error {
		*p = clean(*p)
		if names[*p] {
			return invalid("%q is there twice", *p)
		}
		names[*p] = true
		return length("name", *p, 1, maxName)
	}
	for i := range s.Vars {
		v := &s.Vars[i]
		if err := name(&v.Name); err != nil {
			return err
		}
		v.Value = clean(v.Value)
		if err := length("value of "+v.Name, v.Value, 1, maxValue); err != nil {
			return err
		}
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if err := name(&r.Name); err != nil {
			return err
		}
		if n := len(r.Cells); n > maxCells {
			return invalid("%d cells in %s, over %d", n, r.Name, maxCells)
		}
		r.View = make([]Cell, len(r.Cells))
		for k, c := range r.Cells {
			r.View[k].Text = clean(c)
			if err := length(fmt.Sprintf("cell %d of %s", k, r.Name), r.View[k].Text, 0, maxCell); err != nil {
				return err
			}
		}
		for _, k := range r.Mark {
			if k < 0 || k >= len(r.Cells) {
				return invalid("%s has no cell %d", r.Name, k)
			}
			r.View[k].Marked = true
		}
	}
	return nil
}

// compare sets Changed against the step before. In the first step nothing has changed yet.
func (t *Trace) compare() {
	for i := 1; i < len(t.Steps); i++ {
		vars, rows := map[string]string{}, map[string][]Cell{}
		for _, v := range t.Steps[i-1].Vars {
			vars[v.Name] = v.Value
		}
		for _, r := range t.Steps[i-1].Rows {
			rows[r.Name] = r.View
		}
		for k := range t.Steps[i].Vars {
			v := &t.Steps[i].Vars[k]
			old, ok := vars[v.Name]
			v.Changed = !ok || old != v.Value
		}
		for _, r := range t.Steps[i].Rows {
			old := rows[r.Name]
			for k := range r.View {
				r.View[k].Changed = k >= len(old) || old[k].Text != r.View[k].Text
			}
		}
	}
}
