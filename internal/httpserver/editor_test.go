package httpserver_test

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	if rec.Code != 303 || rec.Header().Get("Location") != "/topics/1/project" {
		t.Fatalf("save: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if cur, _ := os.ReadFile(abs); !strings.Contains(string(cur), "func Add") {
		t.Errorf("current: %q", cur)
	}
	h, err := os.ReadFile(filepath.Join(e.base, "topics/x/answers/v1/history/project/calc/calc.0001.go"))
	if err != nil || string(h) != "package calc\n" {
		t.Errorf("history: %q %v", h, err)
	}
	if body := e.get("/files/901/edit").Body.String(); !strings.Contains(body, `href="/topics/1/project"`) {
		t.Error("editor lacks the link back to the project tab")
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
