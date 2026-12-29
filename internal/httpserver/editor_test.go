package httpserver_test

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
)

// T23.5 / AC-6: saving twice keeps the first version in history/; the header stays; limits hold.
func TestAnswerEditor(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, abs := e.answerID("q01")
	save := func(text string) int {
		return e.post("/files/"+id+"/edit", url.Values{"content": {text}}, false).Code
	}
	if c := save("one\r\n"); c != 303 {
		t.Fatalf("first save: %d", c)
	}
	if c := save("two"); c != 303 {
		t.Fatalf("second save: %d", c)
	}
	cur, _ := os.ReadFile(abs)
	if !strings.HasPrefix(string(cur), "// @hub:") || !strings.HasSuffix(string(cur), "\ntwo") {
		t.Errorf("current answer: %q", cur)
	}
	h1, err := os.ReadFile(filepath.Join(filepath.Dir(abs), "history", "q01-hello.0001.go"))
	if err != nil {
		es, _ := os.ReadDir(filepath.Join(filepath.Dir(abs), "history"))
		t.Fatalf("history: %v %v", err, es)
	}
	h2, _ := os.ReadFile(filepath.Join(filepath.Dir(abs), "history", "q01-hello.0002.go"))
	if !strings.HasSuffix(string(h1), "package main\n") || !strings.HasSuffix(string(h2), "\none\n") {
		t.Errorf("history: %q %q", h1, h2)
	}
	if c := save("two"); c != 303 { // unchanged text adds no history
		t.Errorf("same save: %d", c)
	}
	if es, _ := os.ReadDir(filepath.Join(filepath.Dir(abs), "history")); len(es) != 2 {
		t.Errorf("history entries after no-op save: %d", len(es))
	}
	if c := save(strings.Repeat("x", 300000)); c != 422 {
		t.Errorf("oversize: %d", c)
	}
	if c := save("a\x00b"); c != 422 {
		t.Errorf("binary: %d", c)
	}
	if c := e.post("/files/999999/edit", url.Values{"content": {"x"}}, false).Code; c != 404 {
		t.Errorf("unknown file: %d", c)
	}
	if body := e.get("/files/" + id + "/edit").Body.String(); !strings.Contains(body, "two") {
		t.Errorf("editor page lacks the answer")
	}

	var wg sync.WaitGroup // concurrent saves: every earlier version survives
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); save("v" + strings.Repeat("y", i+1)) }()
	}
	wg.Wait()
	if es, _ := os.ReadDir(filepath.Join(filepath.Dir(abs), "history")); len(es) != 7 {
		t.Errorf("history entries after 5 concurrent saves: %d, want 7", len(es))
	}
}

// A chapter project file is editable too; its history goes outside the Go module so go test never sees it.
func TestProjectEditor(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	rel := "topics/x/answers/v1/project/calc/calc.go"
	abs := filepath.Join(e.base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("package calc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO files (id, topic_id, kind, owner_type, rel_path, sha256, size_bytes) VALUES (901, 1, 'answer', 'project', ?, 'h', 1)`, rel); err != nil {
		t.Fatal(err)
	}
	rec := e.post("/files/901/edit", url.Values{"content": {"package calc\n\nfunc Add(a, b int) int { return a + b }\n"}}, false)
	if rec.Code != 303 || rec.Header().Get("Location") != "/topics/1/project?saved=901" {
		t.Fatalf("save: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if cur, _ := os.ReadFile(abs); !strings.Contains(string(cur), "func Add") {
		t.Errorf("current: %q", cur)
	}
	h, err := os.ReadFile(filepath.Join(e.base, "topics/x/answers/v1/history/project/calc/calc.0001.go"))
	if err != nil || string(h) != "package calc\n" {
		t.Errorf("history: %q %v", h, err)
	}
	if body := e.get("/files/901/edit").Body.String(); !strings.Contains(body, `href="/topics/1/project"`) || strings.Contains(body, `class="question"`) {
		t.Error("editor lacks the link back to the project tab, or shows a brief that does not exist")
	}

	// CR-147: the brief is above the box, closed; the project tab confirms the save.
	spec := filepath.Join(e.base, "topics/x/.internal/project-v1.json")
	if err := os.MkdirAll(filepath.Dir(spec), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, []byte(`{"brief":"Build a calculator."}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (900, 1, 'rubric', 'topics/x/.internal/project-v1.json', 'h', 1)`,
		`INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (900, 'project', 'topic:1', 1, 'succeeded')`,
		`INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (7, 1, 1, 900, 900)`,
		`UPDATE files SET owner_id = 7 WHERE id = 901`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if body := e.get("/files/901/edit").Body.String(); !strings.Contains(body, "Build a calculator.") || !strings.Contains(body, `<details class="question"><summary>`) {
		t.Error("the editor lacks the closed project brief")
	}
	if body := e.get("/topics/1/project?saved=901").Body.String(); !strings.Contains(body, `data-saved="0:`+rel+`"`) {
		t.Error("the project tab does not confirm the save")
	}
}

// CR-146: a save that started from an older version is refused once, with both texts on the page.
func TestAnswerEditorConflict(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, abs := e.answerID("q01")
	baseRe := regexp.MustCompile(`name="base" value="([0-9a-f]{64})"`)
	baseOf := func(body string) string {
		t.Helper()
		m := baseRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatal("no base in the page")
		}
		return m[1]
	}
	save := func(text, base string) *httptest.ResponseRecorder {
		return e.post("/files/"+id+"/edit", url.Values{"content": {text}, "base": {base}}, false)
	}
	history := func(want int) {
		t.Helper()
		if es, _ := os.ReadDir(filepath.Join(filepath.Dir(abs), "history")); len(es) != want {
			t.Errorf("history has %d entries, want %d", len(es), want)
		}
	}
	base := baseOf(e.get("/files/" + id + "/edit").Body.String()) // both tabs open the same version
	if c := save("first tab", base).Code; c != 303 {
		t.Fatalf("first tab: %d", c)
	}
	// Refused for another reason first: the page must keep the old base, or the next save would hide the conflict.
	if rec := save("a\x00b", base); rec.Code != 422 || baseOf(rec.Body.String()) != base || !strings.Contains(rec.Body.String(), " data-unsaved>") {
		t.Errorf("refused text: %d, or the page lost its base or data-unsaved", rec.Code)
	}
	rec := save("second tab", base)
	page := rec.Body.String()
	if rec.Code != 409 || !strings.Contains(page, ">second tab</textarea>") || !strings.Contains(page, "<pre>first tab</pre>") || !strings.Contains(page, " data-unsaved>") {
		t.Fatalf("second tab: %d %s", rec.Code, page)
	}
	if cur, _ := os.ReadFile(abs); !strings.HasSuffix(string(cur), "\nfirst tab") {
		t.Errorf("a refused save changed the answer: %q", cur)
	}
	history(1)
	if c := save("first tab", base).Code; c != 303 { // the same text twice is no conflict
		t.Errorf("same text: %d", c)
	}
	history(1)
	if c := save("second tab", baseOf(page)).Code; c != 303 {
		t.Errorf("second save on purpose: %d", c)
	}
	if cur, _ := os.ReadFile(abs); !strings.HasSuffix(string(cur), "\nsecond tab") {
		t.Errorf("answer: %q", cur)
	}
	history(2)
}

// CR-147: the editor shows its own question, the exercises tab links to it, and the tab confirms a save.
func TestAnswerEditorQuestion(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, _ := e.answerID("q01")
	var rel string
	if err := e.db.Writer().QueryRow(`SELECT f.rel_path FROM exercise_sets s JOIN files f ON f.id = s.exercises_file WHERE s.is_current = 1`).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(e.base, filepath.FromSlash(rel))
	if err := os.WriteFile(md, []byte("# Set\n\n## [q01] Hello handler\n\nFirst question.\n\n## [q02] Explain context\n\nSecond question.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	page := e.get("/files/" + id + "/edit").Body.String()
	if !strings.Contains(page, "q01 · Hello handler") || !strings.Contains(page, "First question.") || strings.Contains(page, "Second question.") {
		t.Error("the editor must show its question and no other")
	}
	if !strings.Contains(e.get("/topics/1/exercises").Body.String(), `href="/files/`+id+`/edit"`) {
		t.Error("the exercises tab lacks the link to the editor")
	}
	rec := e.post("/files/"+id+"/edit", url.Values{"content": {"mine"}}, false)
	if loc := rec.Header().Get("Location"); loc != "/topics/1/answers?saved="+id {
		t.Fatalf("after the save: %q", loc)
	}
	const mark = `data-saved="0:topics/`
	if !strings.Contains(e.get("/topics/1/answers?saved="+id).Body.String(), mark) {
		t.Error("no message after the save")
	}
	for _, p := range []string{"/topics/1/answers", "/topics/1/answers?saved=999999", "/topics/1/answers?saved=x", "/topics/2/answers?saved=" + id} {
		if strings.Contains(e.get(p).Body.String(), "data-saved") {
			t.Errorf("%s shows the message", p)
		}
	}
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	if rec := e.get("/files/" + id + "/edit"); rec.Code != 200 || !strings.Contains(rec.Body.String(), ">mine</textarea>") {
		t.Errorf("without exercises.md: %d", rec.Code)
	}
}

// CR-145: app.js keeps the typed answer in this tab, puts it back with its base, warns before leaving, and
// drops it after a save or a sign-out.
func TestAnswerDraft(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host")
	}
	appJS := newEnv(t).do(httptest.NewRequest("GET", "/static/app.js", nil)).Body.String()
	script := `
const assert = require("assert"), code = process.argv[1], kept = {}; // sessionStorage: its entries are own keys, like the real one
for (const [k, f] of Object.entries({ getItem: (k) => kept[k] ?? null, setItem: (k, v) => { kept[k] = v; }, removeItem: (k) => { delete kept[k]; } }))
  Object.defineProperty(kept, k, { value: f });
function open({ text = "", base = "b1", user = 1, unsaved, saved } = {}) {
  const on = {}, discard = {}, form = { dataset: { draft: user + ":a.go" }, getAttribute: () => "/files/5/edit", contains: (f) => f === content };
  if (unsaved) form.dataset.unsaved = "";
  const content = { value: text, defaultValue: text, form, focus() {}, closest: (s) => (s === "form[data-unsaved]" && unsaved ? form : null) };
  const note = { hidden: true, querySelector: () => ({ addEventListener: (_, f) => { discard.click = f; } }) };
  form.elements = { content, base: { value: base } };
  const listen = (evt, fn) => { (on[evt] ??= []).push(fn); };
  const document = {
    getElementById: (id) => (id === "draft-note" ? note : null),
    addEventListener: listen, defaultView: { addEventListener: listen }, body: { addEventListener() {} },
    querySelector: (s) => (s === "form[data-draft]" && !saved ? form : s === "[data-saved]" && saved ? { dataset: { saved } } : null),
    querySelectorAll: (s) => (s === "textarea" && !saved ? [content] : []),
  };
  new Function("document", "sessionStorage", "setTimeout", "clearTimeout", code)(document, kept, (f) => { f(); }, () => {});
  const fire = (evt, ev) => { for (const f of on[evt] ?? []) f(ev); return ev; };
  return { content, form, note, discard,
    type(v) { content.value = v; fire("input", { target: content }); },
    submit: (f) => fire("submit", { target: f }),
    asks() { let asked = false; fire("beforeunload", { preventDefault() { asked = true; } }); return asked; } };
}
let p = open({ text: "old" });
assert(!p.asks(), "nothing typed");
p.type("new");
assert(p.asks(), "unsent text");
p.submit(p.form);
assert(!p.asks(), "the text is being sent");

p = open({ text: "newer", base: "b2" }); // back from /login; another tab saved meanwhile
assert.deepEqual([p.content.value, p.form.elements.base.value, p.note.hidden], ["new", "b1", false]);
assert(p.asks(), "restored text is unsent");
assert.equal(open({ text: "old", user: 2 }).content.value, "old", "another user's draft");
p.discard.click();
assert.deepEqual([p.content.value, p.form.elements.base.value, p.note.hidden, Object.keys(kept)], ["newer", "b2", true, []]);

p.type("x");
open({ saved: "1:a.go" });
assert.deepEqual(Object.keys(kept), [], "saved");

p = open({ text: "typed", base: "b3", unsaved: true }); // the 409 page
assert(p.asks(), "an error page holds unsent text");
assert.deepEqual(JSON.parse(kept["draft:1:a.go"]), { text: "typed", base: "b3" });
kept.other = "stays";
p.submit({ getAttribute: () => "/logout", contains: () => false });
assert.deepEqual(Object.keys(kept), ["other"], "signed out");
`
	if out, err := exec.Command(node, "-e", script, appJS).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// CR-97: an editor save over the disk quota is refused and changes nothing.
// CR-98: a save whose write fails changes nothing.
// CR-140: at the moment of the write the old answer is still in place and already in history/.
func TestAnswerEditorQuotaAndFailedWrite(t *testing.T) {
	full := false
	e := newEnv(t, func(s *httpserver.Settings) {
		s.Admit = func(int64) error {
			if full {
				return domain.ErrQuota
			}
			return nil
		}
	})
	e.exerciseSet()
	id, abs := e.answerID("q01")
	hist := filepath.Join(filepath.Dir(abs), "history")
	before, _ := os.ReadFile(abs)
	check := func(what string, want int) {
		t.Helper()
		if c := e.post("/files/"+id+"/edit", url.Values{"content": {"new text"}}, false).Code; c != want {
			t.Errorf("%s: %d, want %d", what, c, want)
		}
		if cur, _ := os.ReadFile(abs); string(cur) != string(before) {
			t.Errorf("%s: answer changed to %q", what, cur)
		}
		if es, _ := os.ReadDir(hist); len(es) != 0 {
			t.Errorf("%s: history has %d entries", what, len(es))
		}
	}
	full = true
	check("over quota", 422)
	full = false
	orig := *httpserver.WriteAnswer
	*httpserver.WriteAnswer = func(*fsx.Root, string, []byte, os.FileMode) error {
		if cur, err := os.ReadFile(abs); err != nil || !bytes.Equal(cur, before) {
			t.Errorf("answer during the write: %q %v", cur, err)
		}
		if h, err := os.ReadFile(filepath.Join(hist, "q01-hello.0001.go")); err != nil || !bytes.Equal(h, before) {
			t.Errorf("history during the write: %q %v", h, err)
		}
		return errors.New("disk full")
	}
	defer func() { *httpserver.WriteAnswer = orig }()
	check("failed write", 500)
}

// FR-32: an uploaded file replaces the answer under the same checks; its own header is not doubled.
func TestAnswerEditorUpload(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	id, abs := e.answerID("q01")
	orig, _ := os.ReadFile(abs)
	upload := func(content string) (int, string) {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("csrf_token", e.sm.CSRFToken())
		_ = mw.WriteField("content", "typed text")
		fw, _ := mw.CreateFormFile("file", "a.go")
		_, _ = fw.Write([]byte(content))
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/files/"+id+"/edit", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := e.do(req)
		return rec.Code, rec.Body.String()
	}
	for _, bad := range []string{"a\x00b", "\xff\xfe", strings.Repeat("x", 2000)} {
		if c, page := upload(bad); c != 422 || !strings.Contains(page, "typed text") {
			t.Errorf("bad upload: %d; the typed text must stay", c)
		}
	}
	if cur, _ := os.ReadFile(abs); !bytes.Equal(cur, orig) {
		t.Errorf("a refused upload changed the answer: %q", cur)
	}
	if c, _ := upload(string(orig) + "// mine\r\n"); c != 303 {
		t.Fatalf("upload: %d", c)
	}
	want := strings.Replace(string(orig), "LINE ---\n\n", "LINE ---\n", 1) + "// mine\n" // the editor drops the blank line
	if cur, _ := os.ReadFile(abs); string(cur) != want || strings.Count(want, "@hub:") != 1 {
		t.Errorf("answer: %q", cur)
	}
	if h, err := os.ReadFile(filepath.Join(filepath.Dir(abs), "history", "q01-hello.0001.go")); err != nil || !bytes.Equal(h, orig) {
		t.Errorf("history: %q %v", h, err)
	}
}

// CR-134: the CSP (style-src 'self') drops inline styles, so a template must not rely on one: the answer
// editor was narrow and not monospace.
func TestTemplatesHaveNoInlineStyle(t *testing.T) {
	files, err := filepath.Glob("../ui/templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %v %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("style=")) || bytes.Contains(b, []byte("<style")) {
			t.Errorf("%s has an inline style, which the CSP blocks", filepath.Base(f))
		}
	}
}
