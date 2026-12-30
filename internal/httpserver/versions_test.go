package httpserver_test

import (
	"html"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	versionLinkRe = regexp.MustCompile(`href="/files/\d+/edit\?old=(\d+)"`)
	versionTextRe = regexp.MustCompile(`(?s)<pre dir="ltr"><code>(.*?)</code></pre>`)
)

// T26.3: earlier versions are listed newest first, open read-only and come back through an ordinary save.
func TestAnswerVersions(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	exID, exAbs := e.answerID("q01")
	projRel := "topics/x/answers/v1/project/calc/calc.go"
	projAbs := filepath.Join(e.base, filepath.FromSlash(projRel))
	if err := os.MkdirAll(filepath.Dir(projAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projAbs, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO files (id, topic_id, kind, owner_type, rel_path, sha256, size_bytes) VALUES (901, 1, 'answer', 'project', ?, 'h', 1)`, projRel); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ name, id, abs, first string }{
		{"exercise", exID, exAbs, filepath.Join(filepath.Dir(exAbs), "history", "q01-hello.0001.go")},
		{"project", "901", projAbs, filepath.Join(e.base, "topics/x/answers/v1/history/project/calc/calc.0001.go")},
	} {
		t.Run(f.name, func(t *testing.T) {
			edit := "/files/" + f.id + "/edit"
			save := func(text string) {
				t.Helper()
				if c := e.post(edit, url.Values{"content": {text}}, false).Code; c != 303 {
					t.Fatalf("save: %d", c)
				}
			}
			list := func(page string) (out []string) {
				for _, m := range versionLinkRe.FindAllStringSubmatch(page, -1) {
					out = append(out, m[1])
				}
				return out
			}
			open := func(n string) string {
				t.Helper()
				page := e.get(edit + "?old=" + n).Body.String()
				m := versionTextRe.FindStringSubmatch(page)
				if m == nil {
					t.Fatalf("version %s is not on the page", n)
				}
				return html.UnescapeString(m[1])
			}
			if p := e.get(edit).Body.String(); strings.Contains(p, `id="versions"`) {
				t.Error("a list without a version")
			}
			save("one <b>\n")
			save("\ttwo\n")
			save("three")
			page := e.get(edit).Body.String()
			if got := list(page); !slices.Equal(got, []string{"3", "2", "1"}) || strings.Contains(page, "data-put-version") {
				t.Errorf("versions %v, or one is open", got)
			}
			for n, want := range map[string]string{"1": "package main\n", "2": "one <b>\n", "3": "\ttwo\n"} {
				if got := open(n); got != want {
					t.Errorf("version %s: %q, want %q", n, got, want)
				}
			}
			page = e.get(edit + "?old=2").Body.String()
			if !strings.Contains(page, ">three</textarea>") || strings.Count(page, `aria-current="true">`) != 1 || !strings.Contains(page, "data-put-version") {
				t.Error("an open version must leave the text box alone, be marked and have the button")
			}
			for _, bad := range []string{"99", "0", "-1", "x", "1/../2"} {
				if c := e.get(edit + "?old=" + bad).Code; c != 404 {
					t.Errorf("?old=%s: %d", bad, c)
				}
			}
			save(open("2"))
			if cur, _ := os.ReadFile(f.abs); !strings.HasSuffix(string(cur), "one <b>\n") {
				t.Errorf("restored: %q", cur)
			}
			if got := list(e.get(edit).Body.String()); !slices.Equal(got, []string{"4", "3", "2", "1"}) || open("4") != "three" {
				t.Errorf("the replaced text is not the newest version: %v", got)
			}
			past := time.Date(2020, 1, 2, 12, 0, 0, 0, time.UTC)
			if err := os.Chtimes(f.first, past, past); err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(`(2020|۲۰۲۰|۱۳۹۸)`).MatchString(e.get(edit).Body.String()) {
				t.Error("the list lacks the time of a version")
			}
		})
	}
	if c := e.get("/files/999999/edit?old=1").Code; c != 404 {
		t.Errorf("unknown file: %d", c)
	}
}

// T26.3: "Put in the editor" replaces the whole text box as one undoable step.
func TestPutVersionClick(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host")
	}
	js, err := os.ReadFile("../ui/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("assert"), clicks = [], cmds = [];
const content = { value: "unsaved", defaultValue: "saved", focus() {}, closest: () => null, setSelectionRange(a, b) { this.sel = [a, b]; } };
const form = { dataset: { draft: "1:a.go" }, elements: { content, base: { value: "b" } } }, errors = { addEventListener() {} };
const els = { "draft-note": { querySelector: () => ({ addEventListener() {} }) }, "syntax-errors": errors };
const document = { getElementById: (id) => els[id] ?? null, addEventListener: (k, f) => { if (k === "click") clicks.push(f); }, body: { addEventListener() {} },
  querySelector: (s) => (s === "form[data-draft]" ? form : s.startsWith("#versions") ? { textContent: "old\n" } : null), querySelectorAll: () => [],
  execCommand(cmd, _, s) { cmds.push([cmd, content.sel, s]); return true; } };
new Function("document", "sessionStorage", process.argv[1])(document, { getItem: () => null, setItem() {}, removeItem() {} });
const click = (sel) => { for (const f of clicks) f({ target: { closest: (s) => (s === sel ? {} : null) }, preventDefault() {} }); };
click("elsewhere");
assert.deepEqual(cmds, []);
click("[data-put-version]");
assert.deepEqual(cmds, [["insertText", [0, 7], "old\n"]]);
assert(errors.hidden, "the errors were about the replaced text");
`
	if out, err := exec.Command(node, "-e", script, string(js)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
