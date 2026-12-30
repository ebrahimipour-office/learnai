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
