// Package viz is the pictures of a lesson ("blocks", docs/lesson-visuals.md): the AI describes one as a small
// JSON object, this package checks it, stores it in the lesson's Markdown and draws it. It knows no
// database, file or HTTP.
package viz

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"learninghub/internal/bidi"
	"learninghub/internal/fsx"
)

const (
	KindDiagram  = "diagram"  // nodes and edges: states, flows, architecture
	KindSequence = "sequence" // messages between a few actors: protocols, authentication, channels
	KindTrace    = "trace"    // code run line by line, with its values
	KindExplore  = "explore"  // curves of formulas, with sliders
	KindCheck    = "check"    // a question with options; its answer is stored
)

const (
	fencePrefix = "lh-"
	maxTitle    = 120
	maxText     = 800
	maxSpec     = 16 << 10
)

// ErrInvalid is a block that breaks a rule of docs/lesson-visuals.md §8; its Text is shown instead.
var ErrInvalid = errors.New("invalid block")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

var idRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)

// Block is one picture. Title and Text are clean one-line text, not HTML.
type Block struct {
	Key    string // unique in its lesson: d1
	Kind   string
	Title  string
	Text   string // the whole picture in sentences: stands in for it wherever it cannot be drawn
	Spec   []byte // compact JSON
	SHA256 string // of Spec
	Steps  []Step // in order; nil when there are none or one of them breaks a rule

	// StepsErr is why Steps is nil although the spec has some. The picture is still drawn.
	StepsErr error

	Check *Check // of a KindCheck block that passed New; such a block has no title and no SVG
	Trace *Trace // of a KindTrace block that passed New; the page writes it as HTML, so it has no SVG either

	Explore *Explore // of a KindExplore block that passed New: what the page shows around the SVG

	drawing interface{ svg(title string) string } // nil for a Check and a Trace, and when the block did not pass New
}

// New checks spec. On an error the block still has whatever title and text could be read.
func New(kind string, spec []byte) (Block, error) {
	b := Block{Kind: kind}
	spec = []byte(bidi.Strip(string(spec))) // as the page does with the whole file: one block, one hash
	if len(spec) > maxSpec {
		return b, invalid("%d bytes, over %d", len(spec), maxSpec)
	}
	var head struct{ ID, Title, Text, Question string }
	err := json.Unmarshal(spec, &head) // a wrong type in one field still fills the others
	b.Key, b.Title, b.Text = head.ID, clean(head.Title), clean(head.Text)
	if kind == KindCheck {
		b.Title, b.Text = "", clean(head.Question)
	}
	if err != nil {
		return b, invalid("%v", err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, spec); err != nil {
		return b, invalid("%v", err)
	}
	b.Spec = buf.Bytes()
	b.SHA256 = fsx.HashBytes(b.Spec)
	if !idRe.MatchString(b.Key) {
		return b, invalid("id %q", b.Key)
	}
	if kind == KindCheck {
		if b.Check, err = parseCheck(b.Spec); err == nil {
			b.Text = b.Check.plain()
		}
		return b, err
	}
	if err := length("title", b.Title, 1, maxTitle); err != nil {
		return b, err
	}
	if err := length("text", b.Text, 1, maxText); err != nil {
		return b, err
	}
	switch kind {
	case KindDiagram:
		var d *Diagram
		if d, err = parseDiagram(b.Spec); err == nil {
			b.drawing = d
			b.Steps, b.StepsErr = parseSteps(b.Spec, d.ids())
		}
	case KindSequence:
		var s *Sequence
		if s, err = parseSequence(b.Spec); err == nil {
			s.RTL = Dir(b.Text) == "rtl" // the longest text of the block: the language of the lesson
			b.drawing = s
			b.Steps, b.StepsErr = s.steps()
		}
	case KindTrace:
		b.Trace, err = parseTrace(b.Spec)
	case KindExplore:
		if b.Explore, err = parseExplore(b.Spec); err == nil {
			b.Explore.RTL = Dir(b.Text) == "rtl"
			b.drawing = b.Explore
		} else {
			b.Explore = nil
		}
	default:
		err = invalid("unknown kind %q", kind)
	}
	return b, err
}

// TitleDir and TextDir are for the dir attribute.
func (b Block) TitleDir() string { return Dir(b.Title) }
func (b Block) TextDir() string  { return Dir(b.Text) }

// SVG draws the block; "" for a Check, a Trace and when it did not pass New. Every text of the block is escaped in it.
func (b Block) SVG() string {
	if b.drawing == nil {
		return ""
	}
	return b.drawing.svg(b.Title)
}

// Fence is the block as it stands in lesson.md. The JSON is one line that starts with "{", so nothing
// inside it can close the fence.
func (b Block) Fence() string {
	return "```" + fencePrefix + b.Kind + "\n" + string(b.Spec) + "\n```\n"
}

// Plain is the block as text, for search and for the AI; "" when it has no text.
func (b Block) Plain() string {
	if b.Text == "" {
		return ""
	}
	if b.Kind == KindCheck {
		return "[پرسش] " + b.Text
	}
	if b.Title == "" {
		return "[شکل] " + b.Text
	}
	return "[شکل: " + b.Title + "] " + b.Text
}

// Found is the block fence Node at src[Start:End] (whole lines). Err is why the block cannot be drawn.
type Found struct {
	Block
	Node       ast.Node
	Start, End int
	Err        error
}

// Find lists the block fences of a lesson in order. Only top-level ones count: one inside a list, a quote or
// another code block is ordinary code.
func Find(src []byte) []Found {
	if !bytes.Contains(src, []byte(fencePrefix)) {
		return nil
	}
	return FindIn(goldmark.DefaultParser().Parse(text.NewReader(src)), src)
}

// FindIn is Find in src already parsed as doc.
func FindIn(doc ast.Node, src []byte) []Found {
	var out []Found
	seen := map[string]bool{}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		c, ok := n.(*ast.FencedCodeBlock)
		if !ok {
			continue
		}
		kind, ok := strings.CutPrefix(string(c.Language(src)), fencePrefix)
		if !ok {
			continue
		}
		f := Found{Node: c, Start: bytes.LastIndexByte(src[:c.Info.Segment.Start], '\n') + 1}
		f.End = lineEnd(src, c.Info.Segment.Start)
		if l := c.Lines(); l.Len() > 0 {
			f.End = l.At(l.Len() - 1).Stop
		}
		// goldmark does not keep the closing line; without one the fence runs to the end of the lesson.
		if stop := lineEnd(src, f.End); closesFence(src[f.End:stop]) {
			f.End = stop
		}
		f.Block, f.Err = New(kind, bytes.TrimSpace(c.Lines().Value(src)))
		if f.Err == nil && seen[f.Key] {
			f.Err = invalid("id %q is used twice", f.Key)
		}
		seen[f.Key] = true
		out = append(out, f)
	}
	return out
}

func lineEnd(src []byte, from int) int {
	if i := bytes.IndexByte(src[from:], '\n'); i >= 0 {
		return from + i + 1
	}
	return len(src)
}

func closesFence(line []byte) bool {
	line = bytes.TrimSpace(line)
	return len(line) >= 3 && (len(bytes.Trim(line, "`")) == 0 || len(bytes.Trim(line, "~")) == 0)
}

// Plain is the lesson with every block as text. A lesson without blocks comes back unchanged.
func Plain(src []byte) []byte {
	found := Find(src)
	if len(found) == 0 {
		return src
	}
	var out bytes.Buffer
	at := 0
	for _, f := range found {
		out.Write(src[at:f.Start])
		if p := f.Plain(); p != "" {
			out.WriteString(p + "\n")
		}
		at = f.End
	}
	out.Write(src[at:])
	return out.Bytes()
}

// clean makes AI text one line without control or BiDi override characters.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, bidi.Strip(s))
	return strings.Join(strings.Fields(s), " ")
}

func length(what, s string, lo, hi int) error {
	if n := utf8.RuneCountInString(s); n < lo || n > hi {
		return invalid("%s has %d characters, want %d to %d", what, n, lo, hi)
	}
	return nil
}
