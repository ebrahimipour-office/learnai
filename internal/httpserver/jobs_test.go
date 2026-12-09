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
