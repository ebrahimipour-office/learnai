package httpserver_test

import (
	"net/http"
	"strings"
	"testing"
)

// T20.6: /jobs lists history with filters; /jobs/{id} shows the failed steps with their codes.
func TestJobHistory(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	if _, err := e.db.Writer().Exec(`
		INSERT INTO jobs (id, kind, scope_key, topic_id, status, error_code, error_message, params, adapter, model)
			VALUES (901, 'evaluate', 'x:901', 1, 'failed', 'ai_timeout', 'boom', '{"set":1}', 'claude', 'm1');
		INSERT INTO jobs (id, kind, scope_key, topic_id, status, params, retry_of) VALUES (902, 'evaluate', 'x:902', 1, 'succeeded', '{}', 901);
		INSERT INTO jobs (id, kind, scope_key, topic_id, status, params) VALUES (903, 'qa', 'x:903', NULL, 'succeeded', '{}');
		INSERT INTO job_steps (job_id, step_key, status, error_code) VALUES (901, 'exercise:q01', 'failed', 'ai_timeout'), (901, 'exercise:q02', 'failed', 'ai_invalid_output')`); err != nil {
		t.Fatal(err)
	}
	body := func(path string, code int) string {
		t.Helper()
		rec := e.get(path)
		if rec.Code != code {
			t.Fatalf("%s: %d, want %d", path, rec.Code, code)
		}
		return rec.Body.String()
	}
	if b := body("/jobs?status=failed", http.StatusOK); !strings.Contains(b, `href="/jobs/901"`) || strings.Contains(b, `href="/jobs/902"`) {
		t.Errorf("?status=failed: only failures\n%s", b)
	}
	if b := body("/jobs?topic=1", http.StatusOK); !strings.Contains(b, `href="/jobs/902"`) || strings.Contains(b, `href="/jobs/903"`) {
		t.Errorf("?topic=1: only that topic's jobs")
	}
	b := body("/jobs/901", http.StatusOK)
	for _, want := range []string{"exercise:q01", "exercise:q02", "ai_timeout", "ai_invalid_output", `href="/jobs/902"`, `{&#34;set&#34;:1}`} {
		if !strings.Contains(b, want) {
			t.Errorf("/jobs/901: missing %q", want)
		}
	}
	body("/jobs/999", http.StatusNotFound)
}

// T22.21: each row names its topic or import, phases and step states are translated (unknown ones
// shown as stored), phone cells carry labels, and an import job has cancel and retry.
func TestJobPagesReadable(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	if _, err := e.db.Writer().Exec(`
		INSERT INTO import_drafts (id, source_name, content, content_sha, parsed_tree, selection, expires_at)
			VALUES ('dr1', 'go-roadmap.md', '# x', 's', '{}', '{}', '2999-01-01T00:00:00Z');
		INSERT INTO jobs (id, kind, scope_key, topic_id, status, phase, params) VALUES
			(911, 'lesson', 'x:911', 1, 'running', 'ai', '{}'),
			(912, 'qa', 'x:912', 2, 'succeeded', 'warp', '{}'),
			(913, 'roadmap_analyze', 'draft:dr1', NULL, 'running', 'ai', '{}'),
			(914, 'chapter_detect', 'draft:dr1', NULL, 'failed', NULL, '{}'),
			(915, 'roadmap_analyze', 'draft:gone', NULL, 'failed', NULL, '{}');
		INSERT INTO job_steps (job_id, step_key, status) VALUES (911, 'exercise:q01', 'pending')`); err != nil {
		t.Fatal(err)
	}
	list := e.get("/jobs").Body.String()
	for _, want := range []string{`<a id="job-subject-911" href="/topics/1"><bdi>پروتکل HTTP</bdi></a>`, `<a id="job-subject-912" href="/topics/2"><bdi>مسیریابی</bdi></a>`,
		`<a id="job-subject-913" href="/roadmaps/drafts/dr1"><bdi>go-roadmap.md</bdi></a>`, `data-label="موضوع"`, `data-label="وضعیت"`} {
		if !strings.Contains(list, want) {
			t.Errorf("/jobs: missing %q", want)
		}
	}
	for _, c := range []struct{ path, want, not string }{
		{"/jobs/911", "تولید با هوش مصنوعی", ""},
		{"/jobs/911", "در انتظار", "<td data-label=\"وضعیت\">pending"},
		{"/jobs/912", " · warp</p>", ""},
		{"/jobs/911", "<details><summary>جزئیات فنی</summary>", ""},
		{"/jobs/913", `action="/roadmaps/drafts/dr1/cancel"`, `action="/roadmaps/drafts/dr1/ai-assist"`},
		{"/jobs/914", `action="/roadmaps/drafts/dr1/chapters"`, `/cancel"`},
		{"/jobs/915", "موضوع: —", "/roadmaps/drafts/gone"},
	} {
		b := e.get(c.path).Body.String()
		if !strings.Contains(b, c.want) || (c.not != "" && strings.Contains(b, c.not)) {
			t.Errorf("%s: want %q, not %q\n%s", c.path, c.want, c.not, b)
		}
	}
}
