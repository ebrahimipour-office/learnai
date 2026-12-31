package viz

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
)

const (
	minActors   = 2
	maxActors   = 4
	minMessages = 2
	maxMessages = 12
	msgWrap     = 18
	msgPad      = 30.0 // of a label to the two lifelines it is between, together
)

// Actor is a column of a sequence.
type Actor struct{ ID, Label string }

// Message is an arrow between two actors. Kind is request or reply (dashed, open head). Text is its step.
type Message struct{ From, To, Kind, Label, Text string }

// Sequence is a talk of a few actors, one message per row. RTL puts the first actor on the right.
type Sequence struct {
	Actors   []Actor
	Messages []Message
	RTL      bool `json:"-"`
}

// msgID is the data-id of message i. It starts with a digit, so no actor can have it.
func msgID(i int) string { return strconv.Itoa(i + 1) }

func parseSequence(spec []byte) (*Sequence, error) {
	var s Sequence
	if err := json.Unmarshal(spec, &s); err != nil {
		return nil, invalid("%v", err)
	}
	if n := len(s.Actors); n < minActors || n > maxActors {
		return nil, invalid("%d actors, want %d to %d", n, minActors, maxActors)
	}
	if n := len(s.Messages); n < minMessages || n > maxMessages {
		return nil, invalid("%d messages, want %d to %d", n, minMessages, maxMessages)
	}
	ids := map[string]bool{}
	for i := range s.Actors {
		a := &s.Actors[i]
		if !idRe.MatchString(a.ID) {
			return nil, invalid("id %q", a.ID)
		}
		if ids[a.ID] {
			return nil, invalid("id %q is used twice", a.ID)
		}
		ids[a.ID] = true
		a.Label = clean(a.Label)
		if err := length("label of "+a.ID, a.Label, 1, maxLabel); err != nil {
			return nil, err
		}
	}
	for i := range s.Messages {
		m := &s.Messages[i]
		if !ids[m.From] || !ids[m.To] || m.From == m.To {
			return nil, invalid("message %d goes from %q to %q", i+1, m.From, m.To)
		}
		if m.Kind != "request" && m.Kind != "reply" {
			return nil, invalid("kind %q of message %d", m.Kind, i+1)
		}
		m.Label, m.Text = clean(m.Label), clean(m.Text)
		if err := length(fmt.Sprintf("label of message %d", i+1), m.Label, 1, maxLabel); err != nil {
			return nil, err
		}
	}
	return &s, nil
}

// steps is one step per message. As in a diagram, a bad text costs the picture its steps only.
func (s *Sequence) steps() ([]Step, error) {
	var out []Step
	for i, m := range s.Messages {
		if err := length(fmt.Sprintf("text of message %d", i+1), m.Text, 1, maxStepText); err != nil {
			return nil, err
		}
		out = append(out, Step{Show: []string{m.From, msgID(i), m.To}, Text: m.Text})
	}
	return out, nil
}

// row is where a message is drawn: its label is centred on (x, y) and its arrow runs at line from x0 to x1.
type row struct {
	label            []string
	x, y, w, h, line float64
	x0, x1           float64
}

// layout places a checked sequence. The columns are as far apart as the actors and the labels between them need.
func (s *Sequence) layout() (actors []*box, rows []row, W, H float64) {
	at, headH := map[string]int{}, 0.0
	for i, a := range s.Actors {
		at[a.ID] = i
		b := &box{node: i, label: wrap(a.Label, wrapAt)}
		b.w, b.h = widest(b.label, nodeFont)+2*padX, float64(len(b.label))*lineH+2*padY
		b.w = math.Max(b.w, 70)
		headH = math.Max(headH, b.h)
		actors = append(actors, b)
	}
	gaps := make([]float64, len(actors)-1) // between the middles of actor i and i+1
	for i := range gaps {
		gaps[i] = (actors[i].w+actors[i+1].w)/2 + gapX
	}
	rows = make([]row, len(s.Messages))
	for span := 1; span < len(actors); span++ { // short messages first: they leave less to widen for the long ones
		for i, m := range s.Messages {
			lo, hi := min(at[m.From], at[m.To]), max(at[m.From], at[m.To])
			if hi-lo != span {
				continue
			}
			r := &rows[i]
			r.label = wrap(m.Label, msgWrap)
			r.w, r.h = widest(r.label, edgeFont)+6, float64(len(r.label))*labH
			more := r.w + msgPad
			for _, g := range gaps[lo:hi] {
				more -= g
			}
			for k := lo; more > 0 && k < hi; k++ {
				gaps[k] += more / float64(span)
			}
		}
	}
	x := 4 + actors[0].w/2
	for i, b := range actors {
		if i > 0 {
			x += gaps[i-1]
		}
		b.x, b.y = x, 4+headH/2
		W = math.Max(W, x+b.w/2+4)
	}
	if s.RTL {
		for _, b := range actors {
			b.x = W - b.x
		}
	}
	y := 4 + headH
	for i, m := range s.Messages {
		r := &rows[i]
		r.x0, r.x1 = actors[at[m.From]].x, actors[at[m.To]].x
		r.x, r.y = (r.x0+r.x1)/2, y+14+r.h/2
		y += 14 + r.h + 7
		r.line = y
	}
	return actors, rows, W, y + 18
}

func widest(lines []string, size float64) float64 {
	w := 0.0
	for _, l := range lines {
		w = math.Max(w, textW(l, size))
	}
	return w
}

// svg uses the classes of a diagram, so the player and the CSS treat actors as nodes and messages as edges.
func (s *Sequence) svg(title string) string {
	actors, rows, W, H := s.layout()
	var b strings.Builder
	svgOpen(&b, W, H, title)
	for i, a := range actors {
		fmt.Fprintf(&b, `<g class="node box" data-id="%s"><path class="life" d="M%.1f %.1fV%.1f"/><rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4.0"/>`,
			html.EscapeString(s.Actors[i].ID), a.x, a.y+a.h/2, H-4, a.x-a.w/2, a.y-a.h/2, a.w, a.h)
		svgText(&b, a.x, a.y, lineH, a.label, "")
		b.WriteString(`</g>`)
	}
	for i, r := range rows {
		kind := s.Messages[i].Kind
		fmt.Fprintf(&b, `<g class="edge %s" data-id="%s"><path d="M%.1f %.1fH%.1f"/>`, kind, msgID(i), r.x0, r.line, r.x1)
		dx := math.Copysign(1, r.x1-r.x0)
		if kind == "reply" {
			fmt.Fprintf(&b, `<path class="head" d="M%.1f %.1fL%.1f %.1fL%.1f %.1f"/>`, r.x1-dx*9, r.line-5, r.x1, r.line, r.x1-dx*9, r.line+5)
		} else {
			arrow(&b, r.x1, r.line, dx, 0)
		}
		// The background keeps a lifeline that the message crosses out of its label.
		fmt.Fprintf(&b, `<rect class="lbg" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3"/>`, r.x-r.w/2, r.y-r.h/2, r.w, r.h)
		svgText(&b, r.x, r.y, labH, r.label, "lab")
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg>`)
	return b.String()
}
