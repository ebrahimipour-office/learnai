package httpserver_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/i18n"
	"learninghub/internal/jobs"
	"learninghub/internal/services/drills"
	"learninghub/internal/services/projects"
)

var persian = regexp.MustCompile(`[\x{0600}-\x{06FF}]`)

// CR-92: a bad target date says so in both languages; stored fixed job texts show translated.
func TestJobTextAndTargetDate(t *testing.T) {
	// the fa catalog is the stored text itself, so jobText finds it
	for key, fa := range map[string]string{"job.text.interrupted": jobs.InterruptedMessage, "job.text.late_cancel": jobs.LateCancelMessage,
		"job.text.run_tests_off": drills.RunTestsOffText, "job.text.none_runnable": drills.NoneRunnableText, "job.text.no_project": projects.NoProjectText} {
		if got := i18n.T("fa", key); got != fa {
			t.Errorf("fa %s = %q, want the stored text %q", key, got, fa)
		}
	}

	e := newEnv(t)
	e.exerciseSet()
	msgs := []string{jobs.InterruptedMessage, "invalid state: " + drills.RunTestsOffText,
		"invalid output: " + drills.NoneRunnableText + " (3)", "invalid state: " + projects.NoProjectText}
	for _, m := range msgs {
		if _, err := e.db.Writer().Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status, error_code, error_message) VALUES ('lesson', 'x', 1, 'failed', 'internal', ?)`, m); err != nil {
			t.Fatal(err)
		}
	}
	bad := func() string {
		rec := e.post("/roadmaps/1/target", url.Values{"target": {"2026-13-40"}}, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad date: want 400, got %d", rec.Code)
		}
		return rec.Body.String()
	}
	if b := bad(); !strings.Contains(b, "تاریخ هدف نامعتبر") {
		t.Errorf("fa bad date: %s", b)
	}
	if rec := e.post("/settings/ui-language", url.Values{"ui_language": {"en"}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("switch to en: %d", rec.Code)
	}
	if b := bad(); !strings.Contains(b, "Invalid target date") {
		t.Errorf("en bad date: %s", b)
	}
	var ids []int64
	rows, err := e.db.Writer().Query(`SELECT id FROM jobs WHERE scope_key = 'x' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for i, id := range ids {
		b := e.get("/jobs/" + itoa(id)).Body.String()
		_, alert, found := strings.Cut(b, `<p role="alert">`)
		if !found {
			t.Fatalf("/jobs/%d: no error paragraph", id)
		}
		alert, _, _ = strings.Cut(alert, "</p>")
		if persian.MatchString(alert) {
			t.Errorf("en /jobs/%d shows Persian: %s", id, alert)
		}
		if i == 2 && !strings.Contains(alert, "None of the AI programs could run") {
			t.Errorf("en /jobs/%d: %s", id, alert)
		}
	}
}
