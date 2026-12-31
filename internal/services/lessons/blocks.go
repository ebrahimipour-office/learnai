package lessons

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"learninghub/internal/viz"
)

const (
	maxPictures  = 5
	maxChecks    = 3
	maxBlockSpec = 64 << 10 // all pictures of one lesson together
)

// Dropped is a picture of the AI output that the lesson does not show; its text stands in for it when it has one.
// A picture that lost only its steps is listed too.
// "Picture" here also means a question (checks), which has a limit of its own.
type Dropped struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// blockArrays are the fields of the AI output that hold pictures, one per kind.
var blockArrays = []struct{ field, kind string }{
	{"diagrams", viz.KindDiagram},
	{"sequences", viz.KindSequence},
	{"traces", viz.KindTrace},
	{"explorers", viz.KindExplore},
	{"checks", viz.KindCheck},
}

// takeBlocks splits the pictures (by field) from the rest of the AI output, which is returned with empty arrays in
// their place. A bad picture must never cost a second generation of the whole lesson, so the schema of the output is
// checked without them and viz.New checks each one alone.
func takeBlocks(raw json.RawMessage) (rest json.RawMessage, pictures map[string]json.RawMessage) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return raw, nil // not an object: the schema check says so
	}
	pictures = map[string]json.RawMessage{}
	for _, a := range blockArrays {
		pictures[a.field] = fields[a.field]
		fields[a.field] = json.RawMessage("[]")
	}
	rest, err := json.Marshal(fields)
	if err != nil {
		return raw, nil
	}
	return rest, pictures
}

// markerRe is {{viz:id}}; groups 1 and 3 match when it has its line to itself.
var markerRe = regexp.MustCompile(`(?m)(^[ \t]*)?\{\{[ \t]*viz:[ \t]*([^{}\s]*)[ \t]*\}\}([ \t\r]*$)?`)

// placeBlocks replaces every marker of md with its picture. One that breaks a rule or is over a limit becomes its
// text, a marker without a picture goes away, and a picture without a marker is left out.
func placeBlocks(md string, pictures map[string]json.RawMessage) (string, []Dropped) {
	var dropped []Dropped
	drop := func(key, reason string) { dropped = append(dropped, Dropped{key, reason}) }
	type picture struct {
		viz.Block
		err    error
		placed bool
	}
	var pics []*picture
	byKey := map[string]*picture{}
	for _, a := range blockArrays {
		var specs []json.RawMessage
		if raw := pictures[a.field]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &specs); err != nil {
				drop("", a.field+" is not an array")
			}
		}
		for _, spec := range specs {
			b, err := viz.New(a.kind, spec)
			if byKey[b.Key] != nil {
				drop(b.Key, "the id is used twice")
				continue
			}
			p := &picture{Block: b, err: err}
			byKey[b.Key] = p
			pics = append(pics, p)
		}
	}

	code := codeLines(md)
	var out []byte
	at, drawn, checks, size := 0, 0, 0, 0
	for _, m := range markerRe.FindAllStringSubmatchIndex(md, -1) {
		if code(m[4]) {
			continue
		}
		out = append(out, md[at:m[0]]...)
		at = m[1]
		p := byKey[md[m[4]:m[5]]]
		if p == nil || p.placed || m[2] < 0 || m[6] < 0 {
			continue
		}
		p.placed = true
		var s string
		switch {
		case p.err != nil:
			drop(p.Key, p.err.Error())
		case p.Kind == viz.KindCheck && checks == maxChecks:
			drop(p.Key, "too many questions")
		case p.Kind != viz.KindCheck && drawn == maxPictures:
			drop(p.Key, "too many pictures")
		case size+len(p.Spec) > maxBlockSpec:
			drop(p.Key, "the pictures are too big together")
		default:
			if p.Kind == viz.KindCheck {
				checks++
			} else {
				drawn++
			}
			size += len(p.Spec)
			s = p.Fence()
			if p.StepsErr != nil {
				drop(p.Key, "drawn without its steps: "+p.StepsErr.Error())
			}
		}
		if s == "" {
			b := p.Block
			b.Title, b.Text = mdEscaper.Replace(b.Title), mdEscaper.Replace(b.Text)
			s = b.Plain()
		}
		// Blank lines around it: neither the text nor the fence may join a paragraph.
		out = append(bytes.TrimRight(out, " \t\r\n"), "\n\n"+strings.TrimSpace(s)+"\n\n"...)
		for at < len(md) && (md[at] == '\n' || md[at] == '\r') {
			at++
		}
	}
	for _, p := range pics {
		if !p.placed {
			reason := "no {{viz:" + p.Key + "}} on a line of its own"
			if p.err != nil {
				reason += "; " + p.err.Error()
			}
			drop(p.Key, reason)
		}
	}
	return strings.TrimSpace(string(append(out, md[at:]...))), dropped
}

// mdEscaper keeps the characters of a picture's text that Markdown would take for markup.
var mdEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "<", `\<`, "~", `\~`, "[", `\[`, "]", `\]`)

// codeLines reports whether an offset of md is inside a code block. A fence put there would end the block early
// and turn the rest of the lesson into code.
func codeLines(md string) func(int) bool {
	var ranges []text.Segment
	if strings.Contains(md, "viz:") {
		_ = ast.Walk(goldmark.DefaultParser().Parse(text.NewReader([]byte(md))), func(n ast.Node, in bool) (ast.WalkStatus, error) {
			if k := n.Kind(); in && (k == ast.KindFencedCodeBlock || k == ast.KindCodeBlock) {
				for i := range n.Lines().Len() {
					ranges = append(ranges, n.Lines().At(i))
				}
			}
			return ast.WalkContinue, nil
		})
	}
	return func(at int) bool {
		for _, r := range ranges {
			if at >= r.Start && at < r.Stop {
				return true
			}
		}
		return false
	}
}
