package httpserver_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"learninghub/internal/ai/fake"
	"learninghub/internal/services/roadmaps"
)

// TestAutoDetectAndConditionalConfirm is T8.5 (§13.3): upload queues chapter_detect, confirm is 409
// while it runs or without a suggestion, and a failure shows the reason, the log path and «ادامه بدون AI»,
// which imports every heading as a record (tree).
func TestAutoDetectAndConditionalConfirm(t *testing.T) {
	e := newEnv(t)
	csrf := e.sm.CSRFToken()
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := e.db.Writer().QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	e.ad.Scenario = fake.Missing
	draft := e.upload("go.md", []byte("# Go\n## Basics\n### Types\n### Loops\n")).Header().Get("Location")
	scope := "draft:" + strings.TrimPrefix(draft, "/roadmaps/drafts/")
	if n := count(`SELECT COUNT(*) FROM jobs WHERE kind = 'chapter_detect' AND scope_key = ?`, scope); n != 1 {
		t.Fatalf("upload queued %d chapter_detect jobs, want 1", n)
	}
	var jobID int64
	var code string
	if err := e.db.Writer().QueryRow(`SELECT id, error_code FROM jobs WHERE scope_key = ?`, scope).Scan(&jobID, &code); err != nil || code != "adapter_missing" {
		t.Fatalf("job: %q %v, want adapter_missing", code, err)
	}

	// Without a suggestion and without no_ai: refused.
	if rec := e.confirm(draft, url.Values{"csrf_token": {csrf}, "confirm": {"1"}, "no_ai": {""}}); rec.Code != http.StatusConflict {
		t.Fatalf("confirm without suggestion: %d, want 409", rec.Code)
	}

	// The failure page: message, technical details, settings link and both choices.
	page := e.do(httptest.NewRequest(http.MethodGet, draft, nil)).Body.String()
	for _, want := range []string{"فایل اجرایی ابزار انتخاب‌شده پیدا نشد", "جزئیات فنی", fmt.Sprintf(".app/logs/jobs/%d/", jobID),
		`href="/settings"`, "هوش مصنوعی در دسترس نیست", `/confirm?no_ai=1&amp;rule=tree"`, "ادامه بدون AI", "تشخیص فصل‌ها با AI"} {
		if !strings.Contains(page, want) {
			t.Errorf("failure page lacks %q", want)
		}
	}
	if strings.Contains(page, "حریم خصوصی هنوز تأیید نشده") {
		t.Error("privacy warning shown although the notice is acknowledged")
	}

	// While a detection runs: a plain confirm is refused; the page offers cancel and «ادامه بدون AI» (T22.15).
	e.ad.Scenario = fake.Hang
	if rec := e.post(draft+"/chapters", nil, true); rec.Code != http.StatusAccepted {
		t.Fatalf("retry detection: %d", rec.Code)
	}
	if rec := e.confirm(draft, url.Values{"csrf_token": {csrf}, "confirm": {"1"}, "no_ai": {""}, "rule": {"tree"}}); rec.Code != http.StatusConflict {
		t.Fatalf("confirm while detecting: %d, want 409", rec.Code)
	}
	page = e.do(httptest.NewRequest(http.MethodGet, draft, nil)).Body.String()
	for _, want := range []string{draft + `/cancel"`, `/confirm?no_ai=1&amp;rule=tree"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page during analysis lacks %q", want)
		}
	}

	// «ادامه بدون AI» stops the analysis and imports at once: every heading is a record (tree), with parent links.
	if rec := e.confirm(draft, url.Values{"csrf_token": {csrf}, "confirm": {"1"}, "no_ai": {"1"}, "rule": {"tree"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm without AI: %d %s", rec.Code, rec.Body.String())
	}
	e.waitDraftJob(draft)
	if _, status := e.lastJob(); status != "canceled" {
		t.Errorf("analysis after «ادامه بدون AI»: %s, want canceled", status)
	}
	if n := count(`SELECT COUNT(*) FROM roadmaps`); n != 1 {
		t.Errorf("roadmaps: %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM topics`); n != 3 {
		t.Errorf("topics: %d, want 3 (Basics, Types, Loops)", n)
	}
	if n := count(`SELECT COUNT(*) FROM topics c JOIN topics p ON p.id = c.parent_id WHERE p.title = 'Basics'`); n != 2 {
		t.Errorf("children of Basics: %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM roadmaps WHERE json_extract(select_rule, '$.kind') = 'tree'`); n != 1 {
		t.Errorf("roadmap rule is not tree")
	}
}

// TestTreeCap is R12: a tree selection over the cap warns in the preview and confirm is 422.
func TestTreeCap(t *testing.T) {
	e := newEnv(t)
	var b strings.Builder
	b.WriteString("# Big\n")
	for i := range roadmaps.MaxTreeTopics + 1 {
		fmt.Fprintf(&b, "## H%d\n", i)
	}
	draft := e.upload("big.md", []byte(b.String())).Header().Get("Location")
	e.selection(draft, url.Values{"rule": {"tree"}}, true)
	if page := e.do(httptest.NewRequest(http.MethodGet, draft, nil)).Body.String(); !strings.Contains(page, fmt.Sprintf("بیش از %d رکورد", roadmaps.MaxTreeTopics)) {
		t.Error("preview has no cap warning")
	}
	if rec := e.confirm(draft, url.Values{"csrf_token": {e.sm.CSRFToken()}, "confirm": {"1"}}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("confirm over cap: %d, want 422", rec.Code)
	}
	var n int
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM topics`).Scan(&n); err != nil || n != 0 {
		t.Errorf("topics after refused confirm: %d %v", n, err)
	}
}

// TestImportNeverBlocks is T22.15 (F-24): a running analysis can be canceled and asked for again,
// /roadmaps/new lists unexpired drafts, and discard needs confirm=1.
func TestImportNeverBlocks(t *testing.T) {
	e := newEnv(t)
	exists := func(draft string) bool {
		t.Helper()
		var n int
		if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM import_drafts WHERE id = ?`, strings.TrimPrefix(draft, "/roadmaps/drafts/")).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	status := func(draft string) (s string) {
		t.Helper()
		if err := e.db.Writer().QueryRow(`SELECT status FROM jobs WHERE scope_key = ? ORDER BY id DESC LIMIT 1`,
			"draft:"+strings.TrimPrefix(draft, "/roadmaps/drafts/")).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	src := []byte("# Go\n## Basics\n### Types\n")
	e.ad.Scenario = fake.Missing
	expired := e.upload("old.md", src).Header().Get("Location")
	if _, err := e.db.Writer().Exec(`UPDATE import_drafts SET expires_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`,
		strings.TrimPrefix(expired, "/roadmaps/drafts/")); err != nil {
		t.Fatal(err)
	}
	a := e.upload("a.md", src).Header().Get("Location") // upload waits for its own analysis
	b := e.upload("b.md", src).Header().Get("Location")
	e.ad.Scenario = fake.Hang
	for _, d := range []string{a, b} {
		if rec := e.post(d+"/chapters", nil, true); rec.Code != http.StatusAccepted {
			t.Fatalf("analysis of %s: %d", d, rec.Code)
		}
	}

	// Cancel: the job ends canceled and the page offers the analysis again and the no-AI import.
	if rec := e.post(a+"/cancel", nil, true); rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	e.waitDraftJob(a)
	if s := status(a); s != "canceled" {
		t.Fatalf("analysis after cancel: %s, want canceled", s)
	}
	page := e.do(httptest.NewRequest(http.MethodGet, a, nil)).Body.String()
	for _, want := range []string{a + `/chapters"`, `/confirm?no_ai=1&amp;rule=tree"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page after cancel lacks %q", want)
		}
	}
	if strings.Contains(page, a+`/cancel"`) {
		t.Error("cancel still offered without a running analysis")
	}

	// The list: both open drafts, not the expired one.
	list := e.do(httptest.NewRequest(http.MethodGet, "/roadmaps/new", nil)).Body.String()
	for _, d := range []string{a, b} {
		if !strings.Contains(list, `href="`+d+`"`) || !strings.Contains(list, d+`/discard"`) {
			t.Errorf("/roadmaps/new does not list %s", d)
		}
	}
	if strings.Contains(list, expired) {
		t.Error("/roadmaps/new lists an expired draft")
	}

	// Discard without confirm=1 does nothing; with it the draft and its analysis are gone.
	if rec := e.post(b+"/discard", nil, false); rec.Code != http.StatusConflict || !exists(b) {
		t.Fatalf("discard without confirm: %d, draft kept %v", rec.Code, exists(b))
	}
	if rec := e.post(b+"/discard", url.Values{"confirm": {"1"}}, false); rec.Code != http.StatusSeeOther || exists(b) {
		t.Fatalf("discard: %d, draft kept %v", rec.Code, exists(b))
	}
	e.waitDraftJob(b)
	if s := status(b); s != "canceled" {
		t.Errorf("analysis of a discarded draft: %s, want canceled", s)
	}
	if rec := e.post(b+"/discard", url.Values{"confirm": {"1"}}, false); rec.Code != http.StatusNotFound {
		t.Errorf("second discard: %d, want 404", rec.Code)
	}
}
