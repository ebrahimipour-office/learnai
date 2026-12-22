package httpserver_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/ai"
	"learninghub/internal/httpserver"
)

type fakeKeys struct {
	info    accounts.APIKey
	ok      bool
	saveErr error
	deleted bool
}

func (f *fakeKeys) Info() (accounts.APIKey, bool) { return f.info, f.ok }
func (f *fakeKeys) Save(_ context.Context, k string) error {
	if f.saveErr == nil {
		f.info, f.ok = accounts.APIKey{Provider: "anthropic", Last4: k[len(k)-4:]}, true
	}
	return f.saveErr
}
func (f *fakeKeys) Delete(context.Context) error { f.deleted, f.ok = true, false; return nil }

// T23.4 FR-11: without a valid key AI actions go to the key page; reading still works. The key is never echoed.
func TestAIKeyGateAndPage(t *testing.T) {
	k := &fakeKeys{}
	e := newEnv(t, func(s *httpserver.Settings) { s.Keys = k })
	rec := e.post("/topics/1/jobs/lesson", url.Values{}, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings/ai" {
		t.Errorf("no key: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := e.post("/topics/1/jobs/lesson", url.Values{}, true); rec.Header().Get("HX-Redirect") != "/settings/ai" {
		t.Errorf("htmx no key: %d", rec.Code)
	}
	if rec := e.get("/topics"); rec.Code != 200 {
		t.Errorf("reading without a key: %d", rec.Code)
	}

	if rec := e.post("/settings/ai", url.Values{"key": {"   "}}, false); rec.Code != http.StatusUnprocessableEntity || k.ok {
		t.Errorf("key of spaces: %d, stored=%v", rec.Code, k.ok) // CR-96: rejected before Save
	}
	k.saveErr = ai.ErrAuthRequired
	rec = e.post("/settings/ai", url.Values{"key": {"sk-ant-REJECTED9999"}}, false)
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "REJECTED9999") || k.ok {
		t.Errorf("rejected key: %d, stored=%v", rec.Code, k.ok)
	}
	k.saveErr = nil
	if rec = e.post("/settings/ai", url.Values{"key": {"sk-ant-GOOD1234"}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", rec.Code)
	}
	body := e.get("/settings/ai").Body.String()
	if !strings.Contains(body, "1234") || strings.Contains(body, "sk-ant-GOOD") {
		t.Error("page must show the last 4 only")
	}
	if rec := e.post("/topics/1/jobs/lesson", url.Values{}, false); rec.Header().Get("Location") == "/settings/ai" {
		t.Error("a valid key still redirects")
	}
	k.info.Invalid = true // FR-12
	if rec := e.post("/topics/1/jobs/lesson", url.Values{}, false); rec.Header().Get("Location") != "/settings/ai" {
		t.Error("an invalid key must block AI actions")
	}
	e.post("/settings/ai/delete", url.Values{}, false)
	if !k.deleted {
		t.Error("delete not called")
	}
}

func TestAIKeyRoutesOnlyWithKeys(t *testing.T) {
	e := newEnv(t)
	if rec := e.get("/settings/ai"); rec.Code != 404 {
		t.Errorf("local mode: %d", rec.Code)
	}
}

// FR-31: without a valid key the AI buttons are disabled and link to the key page; with one they work.
func TestAIButtonsNeedKey(t *testing.T) {
	k := &fakeKeys{}
	e := newEnv(t, func(s *httpserver.Settings) { s.Keys, s.Server = k, true })
	e.seedTopics()
	if _, err := e.db.Writer().Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status, params, error_code) VALUES ('lesson', 'topic:1', 1, 'failed', '{}', 'internal')`); err != nil {
		t.Fatal(err)
	}
	// every form that starts an AI job
	re := regexp.MustCompile(`(?s)<form[^>]*action="(/topics/\d+/jobs/|/jobs/\d+/retry|/roadmaps/\d+/jobs/batch"|/settings/doctor/live).*?</form>`)
	for _, p := range []string{"/topics", "/topics/1", "/jobs/1", "/settings"} {
		k.ok = false
		forms := re.FindAllString(e.get(p).Body.String(), -1)
		if len(forms) == 0 {
			t.Errorf("%s: no AI form found", p)
		}
		for _, f := range forms {
			if strings.Count(f, "<button") != strings.Count(f, " disabled") || !strings.Contains(f, `href="/settings/ai"`) {
				t.Errorf("%s without a key: %s", p, f)
			}
		}
		k.ok = true
		for _, f := range re.FindAllString(e.get(p).Body.String(), -1) {
			if strings.Contains(f, " disabled") || strings.Contains(f, `href="/settings/ai"`) {
				t.Errorf("%s with a key: %s", p, f)
			}
		}
	}
}
