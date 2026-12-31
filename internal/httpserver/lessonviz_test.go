package httpserver_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/viz"
)

// T27.2: a block written into lesson.md is drawn on the lesson page; a broken one becomes its text.
func TestLessonPageBlocks(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("## مقدمه\n\nمتن درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if strings.Contains(e.get("/topics/1").Body.String(), "<figure") {
		t.Fatal("a lesson without blocks has a figure")
	}

	spec, err := os.ReadFile("../viz/testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := viz.New(viz.KindDiagram, spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.base, "topics", "01-http", "lesson", "lesson.md")
	write := func(fence string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte("## پیش\n\n"+fence+"\n## پس\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return e.get("/topics/1").Body.String()
	}
	body := write(b.Fence())
	if !regexp.MustCompile(`(?s)پیش</h3>.*<figure class="viz viz-diagram" id="viz-d1">.*<figcaption><bdi>حالت‌های.*<svg .*شرح متنی شکل.*</figure>.*پس</h3>`).MatchString(body) {
		t.Errorf("no picture between the headings:\n%s", body)
	}
	if strings.Contains(body, "lh-diagram") || strings.Contains(body, `style="`) {
		t.Error("the page shows JSON or uses an inline style")
	}
	body = write(strings.Replace(b.Fence(), `"to":"dead"`, `"to":"nowhere"`, 1))
	if strings.Contains(body, "<figure") || !strings.Contains(body, b.Text) || !strings.Contains(body, "پس</h3>") {
		t.Errorf("a broken block must become its text:\n%s", body)
	}
}
