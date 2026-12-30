package httpserver_test

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/httpserver"
)

// T26.1: snippets are fine, and a reported line is always one of the text.
func TestGoCheck(t *testing.T) {
	for _, c := range []struct {
		name, src, out string
		lines          []int
	}{
		{"empty", "", "", nil},
		{"comments", "// todo\n", "// todo\n", nil},
		{"file", "package main\nfunc  main() {}\n", "package main\n\nfunc main() {}\n", nil},
		{"function only", "func f() int { return  1 }\n", "func f() int { return 1 }\n", nil},
		{"statements only", "x:=1\n", "x := 1\n", nil},
		{"no last brace", "package main\n\nfunc main() {\n", "", []int{3}},
		{"snippet, parser stops past the end", "x := 1\nif x {\n", "", []int{2}},
		{"first three only", "package main\nfunc a( {\n}\nfunc b) {}\nvar = 3\nfunc c[ {}\n", "", []int{2, 3, 4}},
		{"only newlines", "\n\n", "\n\n", nil},
	} {
		out, errs := httpserver.GoCheck(c.src)
		if len(c.lines) > 0 {
			c.out = c.src // broken code stays as it is
		}
		if out != c.out {
			t.Errorf("%s: %q, want %q", c.name, out, c.out)
		}
		if len(errs) != len(c.lines) {
			t.Errorf("%s: errors %v, want lines %v", c.name, errs, c.lines)
			continue
		}
		for i, e := range errs {
			if e.Line != c.lines[i] || e.Msg == "" || e.Text != strings.TrimSpace(strings.Split(c.src, "\n")[e.Line-1]) {
				t.Errorf("%s: error %d is %+v, want line %d", c.name, i, e, c.lines[i])
			}
		}
	}
	if _, errs := httpserver.GoCheck(strings.Repeat("(", 200000)); len(errs) == 0 {
		t.Error("deep nesting gave no error")
	}
}

const (
	syntaxBadge = `class="badge warn" href="/files/`
	brokenGo    = "package main\n\nfunc main() {\n"
)

// T26.1: a broken Go answer is saved; its row and the editor say so. Other files are not checked.
func TestAnswerEditorSyntax(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, abs := e.answerID("q01")
	md, _ := e.answerID("q02")
	answers := func() string { return e.get("/topics/1/answers").Body.String() }
	editor := func(id string) string { return e.get("/files/" + id + "/edit").Body.String() }
	save := func(id, text string) {
		t.Helper()
		if c := e.post("/files/"+id+"/edit", url.Values{"content": {text}}, false).Code; c != 303 {
			t.Fatalf("save: %d", c)
		}
	}

	raw, _ := os.ReadFile(abs)
	if strings.Contains(answers(), syntaxBadge) {
		t.Error("an unanswered file has the badge")
	}
	save(id, brokenGo)
	save(md, brokenGo)
	if p := answers(); strings.Count(p, syntaxBadge) != 1 || !strings.Contains(p, syntaxBadge+id+`/edit"`) {
		t.Error("only the .go row must have the badge")
	}
	if p := editor(id); !strings.Contains(p, `data-line="3"`) || !strings.Contains(p, `<code dir="ltr">func main() {</code>`) || !strings.Contains(p, `value="format"`) {
		t.Errorf("the editor lacks the error or the Format button: %s", p)
	}
	if p := editor(md); strings.Contains(p, "data-line") || strings.Contains(p, `value="format"`) {
		t.Error("a .md answer is checked as Go")
	}
	e.evaluate("q01")
	save(id, brokenGo+"\t// more\n") // changed since the evaluation
	if !strings.Contains(answers(), syntaxBadge) {
		t.Error("a changed answer lacks the badge")
	}
	save(id, "func f() int { return 1 }\n") // a snippet without a package line
	if strings.Contains(answers(), syntaxBadge) || strings.Contains(editor(id), "data-line") {
		t.Error("valid code is reported")
	}
	if err := os.WriteFile(abs, append(raw, "\nfunc "+strings.Repeat("x", 2000)...), 0o644); err != nil { // the test limit is 1024
		t.Fatal(err)
	}
	if strings.Contains(answers(), syntaxBadge) || strings.Contains(editor(id), "data-line") {
		t.Error("a file over the size limit is checked")
	}
}

// T26.1: the project tab marks a broken Go file, and only that one.
func TestProjectSyntaxBadge(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	for rel, text := range map[string]string{".internal/project-v1.json": `{"brief":"b"}`, "answers/v1/project/go.mod": "module x\n",
		"answers/v1/project/bad.go": brokenGo, "answers/v1/project/ok.go": "package main\n"} {
		abs := filepath.Join(e.base, "topics/x", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (900, 1, 'rubric', 'topics/x/.internal/project-v1.json', 'h', 1)`,
		`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES
			(901, 1, 'answer', 'project', 7, 'topics/x/answers/v1/project/bad.go', 'h', 1),
			(902, 1, 'answer', 'project', 7, 'topics/x/answers/v1/project/go.mod', 'h', 1),
			(903, 1, 'answer', 'project', 7, 'topics/x/answers/v1/project/ok.go', 'h', 1)`,
		`INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (900, 'project', 'topic:1', 1, 'succeeded')`,
		`INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (7, 1, 1, 900, 900)`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if p := e.get("/topics/1/project").Body.String(); strings.Count(p, syntaxBadge) != 1 || !strings.Contains(p, syntaxBadge+`901/edit"`) {
		t.Error("the project tab must mark bad.go and nothing else")
	}
}

// T26.1: Format changes the text box only; Save still finds a conflict with another tab.
func TestAnswerEditorFormat(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, abs := e.answerID("q01")
	md, mdAbs := e.answerID("q02")
	post := func(id, action, text, base string) (int, string) {
		rec := e.post("/files/"+id+"/edit", url.Values{"action": {action}, "content": {text}, "base": {base}}, false)
		return rec.Code, rec.Body.String()
	}
	before, _ := os.ReadFile(abs)
	mdBefore, _ := os.ReadFile(mdAbs)
	base := strings.Repeat("0", 64) // another tab saved meanwhile
	c, p := post(id, "format", "package main\nfunc  main() {}\n", base)
	if c != 200 || !strings.Contains(p, ">package main\n\nfunc main() {}\n</textarea>") || !strings.Contains(p, " data-unsaved>") || !strings.Contains(p, `name="base" value="`+base+`"`) {
		t.Errorf("format: %d %s", c, p)
	}
	if c, p := post(id, "format", brokenGo, base); c != 200 || !strings.Contains(p, ">"+brokenGo+"</textarea>") || !strings.Contains(p, `data-line="3"`) {
		t.Errorf("format of broken code: %d %s", c, p)
	}
	if c, _ := post(id, "format", "a\x00b", base); c != 422 {
		t.Errorf("format of binary text: %d", c)
	}
	if c, p := post(md, "format", "x:=1", ""); c != 200 || !strings.Contains(p, ">x:=1</textarea>") {
		t.Errorf("format of a .md answer: %d", c)
	}
	if cur, _ := os.ReadFile(abs); string(cur) != string(before) {
		t.Errorf("format changed the answer: %q", cur)
	}
	if cur, _ := os.ReadFile(mdAbs); string(cur) != string(mdBefore) {
		t.Errorf("format changed the .md answer: %q", cur)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(abs), "history")); !os.IsNotExist(err) {
		t.Errorf("format made a history folder: %v", err)
	}
	if c, p := post(id, "", brokenGo, base); c != 409 || !strings.Contains(p, `data-line="3"`) {
		t.Errorf("save after another tab: %d", c)
	}
}

// T26.1: a click on an error selects its line in the text box.
func TestSyntaxErrorClick(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host")
	}
	js, err := os.ReadFile("../ui/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("assert"), text = "one\ntwo\nthree";
let click, sel;
const content = { value: text, defaultValue: text, focus() {}, getBoundingClientRect: () => ({ top: 0 }), closest: () => null, setSelectionRange: (a, b) => { sel = content.value.slice(a, b); } };
const form = { dataset: { draft: "1:a.go" }, elements: { content, base: { value: "b" } } };
const els = { "draft-note": { querySelector: () => ({ addEventListener() {} }) }, "syntax-errors": { addEventListener: (_, f) => { click = f; } } };
const document = { getElementById: (id) => els[id] ?? null, addEventListener() {}, body: { addEventListener() {} }, defaultView: { addEventListener() {}, scrollBy() {} },
  querySelector: (s) => (s === "form[data-draft]" ? form : null), querySelectorAll: () => [] };
new Function("document", "sessionStorage", process.argv[1])(document, { getItem: () => null, setItem() {}, removeItem() {} });
for (const [line, want] of [["1", "one"], ["2", "two"], ["3", "three"], ["9", ""]]) {
  click({ target: { closest: () => ({ dataset: { line } }) } });
  assert.equal(sel, want);
}
click({ target: { closest: () => null } }); // beside a button
`
	if out, err := exec.Command(node, "-e", script, string(js)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// T26.2: Tab, Shift+Tab, Enter and Esc in a code answer; a .md answer has none of it.
func TestEditorKeys(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, _ := e.answerID("q01")
	if p := e.get("/files/" + id + "/edit").Body.String(); !strings.Contains(p, "data-indent=\"\t\" aria-describedby=\"editor-keys\"") || !strings.Contains(p, `id="editor-keys"`) {
		t.Error("a .go answer must indent with a tab and say how to leave the box")
	}
	id, _ = e.answerID("q02")
	if p := e.get("/files/" + id + "/edit").Body.String(); strings.Contains(p, "data-indent") || strings.Contains(p, "editor-keys") {
		t.Error("a .md answer must keep the normal Tab key")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host")
	}
	js, err := os.ReadFile("../ui/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("assert"), on = {};
let inputs = 0, native = false;
const box = { dataset: {}, closest: () => box, focus() {}, dispatchEvent() { inputs++; },
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; },
  setRangeText(s, a, b) { this.value = this.value.slice(0, a) + s + this.value.slice(b); this.setSelectionRange(a + s.length, a + s.length); } };
const document = { getElementById: () => null, addEventListener: (k, f) => (on[k] ??= []).push(f), body: { addEventListener() {} },
  querySelector: () => null, querySelectorAll: () => [],
  execCommand(cmd, _, s) {
    assert.equal(cmd, s ? "insertText" : "delete");
    if (native) box.setRangeText(s, box.selectionStart, box.selectionEnd);
    return native;
  } };
new Function("document", process.argv[1])(document);
// "|" marks the caret, or both ends of the selection
function set(s, indent) {
  const [a, b, c] = s.split("|");
  box.value = a + b + (c ?? "");
  box.setSelectionRange(a.length, a.length + (c === undefined ? 0 : b.length));
  if (indent) box.dataset.indent = indent; else delete box.dataset.indent;
}
function key(k, more) {
  let stopped = false;
  if (k === "Enter") { // the browser's own new line comes first
    box.setRangeText("\n", box.selectionStart, box.selectionEnd);
    for (const f of on.input) f({ target: box, inputType: "insertLineBreak" });
    return true;
  }
  for (const f of on.keydown) f({ target: box, key: k, code: k, preventDefault() { stopped = true; }, ...more });
  return stopped;
}
const shift = { shiftKey: true };
function is(want, why) {
  const { value: v, selectionStart: a, selectionEnd: b } = box;
  assert.equal(v.slice(0, a) + "|" + (a === b ? "" : v.slice(a, b) + "|") + v.slice(b), want, why);
}
for (native of [true, false]) {
  for (const [from, k, more, want, indent = "\t"] of [
    ["a|b", "Tab", {}, "a\t|b"],
    ["a|b", "Tab", {}, "a    |b", "    "],
    ["x\na|a\n\n\tb\nc|c\ny", "Tab", {}, "x\n|\taa\n\n\t\tb\n\tcc|\ny"],
    ["|a\n|b", "Tab", {}, "|\ta|\nb"],
    ["x\n\ta|b", "Tab", shift, "x\na|b"],
    ["|\tab", "Tab", shift, "|ab"],
    ["\t|", "Tab", shift, "|"],
    ["  a|", "Tab", shift, "a|", "    "],
    ["a|b", "Tab", shift, "a|b"],
    ["func main() {|", "Enter", {}, "func main() {\n\t|"],
    ["\tif x { |y", "Enter", {}, "\tif x { \n\t\t|y"],
    ["\tx|\n", "Enter", {}, "\tx\n\t|\n"],
    ["def f():|", "Enter", {}, "def f():\n    |", "    "],
    ["|\n\ta", "Enter", {}, "\n|\n\ta"],
    ["\ta|bc|d", "Enter", {}, "\ta\n\t|d"],
  ]) {
    set(from, indent);
    assert(key(k, more), from);
    is(want, JSON.stringify(from) + " " + k);
  }
  const text = "x\n  one\n\n\ttwo\nthree\ny";
  set("x\n|  one\n\n\ttwo\nthree|\ny", "\t");
  key("Tab");
  assert.notEqual(box.value, text);
  key("Tab", shift);
  assert.equal(box.value, text, "Tab and then Shift+Tab");
}
assert(inputs > 0, "the fallback must fire input, which keeps the draft");

set("a|", "\t");
key("Escape");
key("Shift", shift);
assert(!key("Tab", shift), "Esc and then Shift+Tab leaves");
for (const f of on.focusout) f({ target: box });
assert(key("Tab"), "the next visit indents again");
key("Escape");
key("b");
assert(key("Tab"), "typing after Esc");
for (const more of [{ ctrlKey: true }, { altKey: true }, { metaKey: true }, { isComposing: true }]) assert(!key("Tab", more));
set("a:|", "");
assert(!key("Tab"), "prose");
key("Enter");
is("a:\n|", "prose");
`
	if out, err := exec.Command(node, "-e", script, string(js)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
