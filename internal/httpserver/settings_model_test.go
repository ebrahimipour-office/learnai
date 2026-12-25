package httpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/fake"
	"learninghub/internal/httpserver"
)

// modelAd is a fake whose model can be picked on the settings page; it records each run's req.Model.
type modelAd struct {
	*fake.Adapter
	cfg string // config.toml's model

	mu     sync.Mutex
	picked string
	seen   []string
}

func (a *modelAd) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.picked != "" {
		return a.picked
	}
	return a.cfg
}

func (a *modelAd) SetModel(m string) { a.mu.Lock(); a.picked = m; a.mu.Unlock() }

func (a *modelAd) Run(ctx context.Context, req ai.Request, ev chan<- ai.Event) (*ai.Response, error) {
	a.mu.Lock()
	a.seen = append(a.seen, req.Model)
	a.mu.Unlock()
	return a.Adapter.Run(ctx, req, ev)
}

// T18.2: the model is picked from the last doctor's list of the current tool and wins over config.toml.
func TestSettingsSelectModel(t *testing.T) {
	var md *modelAd
	e := newEnv(t, func(s *httpserver.Settings) {
		md = &modelAd{Adapter: s.Adapter.(*fake.Adapter), cfg: "cfg-m"}
		s.Adapter = md
	})
	e.ad.Caps = &ai.Capabilities{Version: "fake", Authenticated: true, Models: []string{"m-a", "m-b"}}

	if b := e.settingsPage(false); !strings.Contains(b, "برای دیدن و انتخاب مدل‌ها") || strings.Contains(b, `name="model"`) {
		t.Fatalf("before doctor: want the hint and no picker\n%s", b)
	}
	// Before any doctor nothing is trusted, so a model id is refused.
	if rec := e.post("/settings/model", url.Values{"model": {"m-a"}}, false); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pick before doctor: %d", rec.Code)
	}
	b := e.settingsPage(true)
	if !strings.Contains(b, `<option value="m-a">`) || !strings.Contains(b, `<option value="" selected>`) || !strings.Contains(b, "از config.toml") {
		t.Fatalf("picker not shown after doctor\n%s", b)
	}

	req := httptest.NewRequest(http.MethodPost, "/settings/model", strings.NewReader("model=m-a"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := e.do(req); rec.Code != http.StatusForbidden || md.Model() != "cfg-m" {
		t.Fatalf("no CSRF: %d model=%s", rec.Code, md.Model())
	}
	if rec := e.post("/settings/model", url.Values{"model": {"nope"}}, false); rec.Code != http.StatusUnprocessableEntity || md.Model() != "cfg-m" {
		t.Fatalf("unlisted model: %d model=%s", rec.Code, md.Model())
	}

	if _, err := e.db.Writer().Exec(`INSERT INTO jobs (kind, scope_key, status, params) VALUES ('lesson', 'x', 'queued', '{}')`); err != nil {
		t.Fatal(err)
	}
	if rec := e.post("/settings/model", url.Values{"model": {"m-a"}}, false); rec.Code != http.StatusConflict || md.Model() != "cfg-m" {
		t.Fatalf("pick while busy: %d model=%s", rec.Code, md.Model())
	}
	if _, err := e.db.Writer().Exec(`DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}

	if rec := e.post("/settings/model", url.Values{"model": {"m-a"}}, false); rec.Code != http.StatusSeeOther || md.Model() != "m-a" {
		t.Fatalf("pick: %d model=%s %s", rec.Code, md.Model(), rec.Body.String())
	}
	if b := e.settingsPage(false); !strings.Contains(b, `<option value="m-a" selected>`) || !strings.Contains(b, "از تنظیمات") {
		t.Fatalf("picked model not shown\n%s", b)
	}

	// The next job sends and records the picked model.
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	var col string
	if err := e.db.Writer().QueryRow(`SELECT model FROM jobs WHERE id = ?`, id).Scan(&col); err != nil {
		t.Fatal(err)
	}
	md.mu.Lock()
	seen := append([]string(nil), md.seen...)
	md.mu.Unlock()
	if col != "m-a" || len(seen) == 0 || seen[len(seen)-1] != "m-a" {
		t.Fatalf("job: jobs.model=%q req.Model=%q, want m-a", col, seen)
	}

	// A restart (hub serve / hub doctor) applies the saved pick to a fresh adapter.
	fresh := &modelAd{Adapter: &fake.Adapter{}, cfg: "cfg-m"}
	sw := ai.NewSwitch("fake", fresh)
	httpserver.ApplyModels(sw, httpserver.SavedModels(context.Background(), e.db))
	if sw.Model() != "m-a" {
		t.Fatalf("after restart: %q, want m-a", sw.Model())
	}

	// «Tool default» deletes the meta key, so config.toml's model applies again.
	if rec := e.post("/settings/model", url.Values{"model": {""}}, false); rec.Code != http.StatusSeeOther || md.Model() != "cfg-m" {
		t.Fatalf("reset: %d model=%s", rec.Code, md.Model())
	}
	if m := httpserver.SavedModels(context.Background(), e.db); len(m) != 0 {
		t.Fatalf("meta key not deleted: %v", m)
	}
}

// An adapter without SetModel (the API adapter) gets no picker and refuses a pick.
func TestSettingsSelectModelUnsupported(t *testing.T) {
	e := newEnv(t)
	e.ad.Caps = &ai.Capabilities{Authenticated: true, Models: []string{"m-a"}}
	if b := e.settingsPage(true); strings.Contains(b, `name="model"`) {
		t.Fatalf("picker shown for an adapter without SetModel\n%s", b)
	}
	if rec := e.post("/settings/model", url.Values{"model": {""}}, false); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pick: %d", rec.Code)
	}
}

// T18.2: «آزمون زنده» sends one pong request from the page and shows the result.
func TestSettingsLiveCheck(t *testing.T) {
	e := newEnv(t)
	e.ad.Output = json.RawMessage(`{"answer":"pong"}`)
	if rec := e.post("/settings/doctor/live", nil, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("live: %d %s", rec.Code, rec.Body.String())
	}
	if b := e.settingsPage(false); !strings.Contains(b, "</svg> پاسخ در") || !strings.Contains(b, "توکن") {
		t.Fatalf("OK result not shown\n%s", b)
	}

	e.ad.Scenario = fake.RateLimited
	e.post("/settings/doctor/live", nil, false)
	if b := e.settingsPage(false); !strings.Contains(b, ai.Message("fa", "rate_limited")) {
		t.Fatalf("rate_limited not shown\n%s", b)
	}

	// Two at once: the second gets 409 while the first runs.
	e.ad.Scenario, e.ad.Delay = fake.Slow, 300*time.Millisecond
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- e.post("/settings/doctor/live", nil, false).Code }()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[http.StatusSeeOther] != 1 || got[http.StatusConflict] != 1 {
		t.Fatalf("concurrent live checks: %v, want one 303 and one 409", got)
	}

	// It spends tokens, so not before the privacy notice is acknowledged.
	e.unack()
	n := len(e.ad.Calls())
	if rec := e.post("/settings/doctor/live", nil, false); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "need_ack") || len(e.ad.Calls()) != n {
		t.Fatalf("without ack: %d %s calls=%d→%d", rec.Code, rec.Header().Get("Location"), n, len(e.ad.Calls()))
	}
}
