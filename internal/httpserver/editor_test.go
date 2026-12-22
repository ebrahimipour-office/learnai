package httpserver_test

import (
	"errors"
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
// CR-98: a save whose write fails puts the old answer back.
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
	*httpserver.WriteAnswer = func(*fsx.Root, string, []byte, os.FileMode) error { return errors.New("disk full") }
	defer func() { *httpserver.WriteAnswer = orig }()
	check("failed write", 500)
}
