package httpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"learninghub/internal/ai"
	"learninghub/internal/ai/fake"
	"learninghub/internal/httpserver"
)

// profileAd records the profile.md each run finds in its work dir.
type profileAd struct {
	*fake.Adapter
	mu   sync.Mutex
	seen []string
}

func (a *profileAd) Run(ctx context.Context, req ai.Request, ev chan<- ai.Event) (*ai.Response, error) {
	b, _ := os.ReadFile(filepath.Join(req.WorkDir, "profile.md"))
	a.mu.Lock()
	a.seen = append(a.seen, string(b))
	a.mu.Unlock()
	return a.Adapter.Run(ctx, req, ev)
}

var profileSHARe = regexp.MustCompile(`name="sha" value="([0-9a-f]{64})"`)

// T18.5: profile.md is edited from /settings with a stale-sha check and a backup of the old bytes.
func TestSettingsProfile(t *testing.T) {
	var pa *profileAd
	e := newEnv(t, func(s *httpserver.Settings) {
		pa = &profileAd{Adapter: s.Adapter.(*fake.Adapter)}
		s.Adapter = pa
	})
	e.seedTopics()
	file := filepath.Join(e.base, "profile.md")
	hist := filepath.Join(e.base, ".app", "profile-history")
	orig, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	page := e.settingsPage(false)
	m := profileSHARe.FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, strings.TrimSpace(string(orig))) {
		t.Fatalf("profile form not shown\n%s", page)
	}
	sha := m[1]
	unchanged := func(what string) {
		t.Helper()
		if b, _ := os.ReadFile(file); string(b) != string(orig) {
			t.Fatalf("%s: profile.md changed", what)
		}
		if _, err := os.Stat(hist); !os.IsNotExist(err) {
			t.Fatalf("%s: history written", what)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/settings/profile", strings.NewReader(url.Values{"profile": {"x"}, "sha": {sha}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := e.do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("no CSRF: %d", rec.Code)
	}
	unchanged("no CSRF")
	for name, body := range map[string]string{
		"too big":  strings.Repeat("a", 16<<10+1),
		"NUL":      "a\x00b",
		"bad utf8": "a\xffb",
	} {
		if rec := e.post("/settings/profile", url.Values{"profile": {body}, "sha": {sha}}, false); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		unchanged(name)
	}
	if rec := e.post("/settings/profile", url.Values{"profile": {"x"}, "sha": {strings.Repeat("0", 64)}}, false); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), sha) {
		t.Fatalf("stale sha: %d (want 409 with the fresh sha)", rec.Code)
	}
	unchanged("stale sha")
	if rec := e.post("/settings/profile", url.Values{"profile": {string(orig)}, "sha": {sha}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("same content: %d", rec.Code)
	}
	unchanged("same content")

	next := "# پروفایل\r\nسطح: پیشرفته در Go\r\n"
	if rec := e.post("/settings/profile", url.Values{"profile": {next}, "sha": {sha}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	want := strings.ReplaceAll(next, "\r\n", "\n")
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Fatalf("profile.md = %q", b)
	}
	if b, err := os.ReadFile(filepath.Join(hist, "profile.0001.md")); err != nil || string(b) != string(orig) {
		t.Fatalf("backup: %v %q", err, b)
	}
	// The old sha is now stale; a second save backs up to the next free number.
	if rec := e.post("/settings/profile", url.Values{"profile": {"y"}, "sha": {sha}}, false); rec.Code != http.StatusConflict {
		t.Fatalf("old sha after save: %d", rec.Code)
	}
	sha = profileSHARe.FindStringSubmatch(e.settingsPage(false))[1]
	if rec := e.post("/settings/profile", url.Values{"profile": {want + "بیشتر\n"}, "sha": {sha}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("second save: %d", rec.Code)
	}
	if b, err := os.ReadFile(filepath.Join(hist, "profile.0002.md")); err != nil || string(b) != want {
		t.Fatalf("second backup: %v %q", err, b)
	}

	// The next job sees the new profile without a restart.
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	pa.mu.Lock()
	defer pa.mu.Unlock()
	if len(pa.seen) == 0 || pa.seen[len(pa.seen)-1] != want+"بیشتر\n" {
		t.Fatalf("job profile.md = %q", pa.seen)
	}
}

// CR-126: a profile.md with CRLF (Notepad) that is saved untouched is neither rewritten nor backed up.
func TestSettingsProfileCRLFUnchanged(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.base, "profile.md")
	orig := "# Profile\r\nLevel: beginner\r\n"
	if err := os.WriteFile(file, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := profileSHARe.FindStringSubmatch(e.settingsPage(false))[1]
	if rec := e.post("/settings/profile", url.Values{"profile": {orig}, "sha": {sha}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", rec.Code)
	}
	if b, _ := os.ReadFile(file); string(b) != orig {
		t.Errorf("profile.md rewritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(e.base, ".app", "profile-history")); !os.IsNotExist(err) {
		t.Errorf("history written: %v", err)
	}
}
