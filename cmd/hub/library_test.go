package main

import (
	"database/sql"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
)

func writeAt(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// libraryServer is an admin with a course of two topics, the first with a lesson, and a user without a key.
func libraryServer(t *testing.T) (m *manager, acc *accounts.Store, boss, user client, userID int64) {
	t.Helper()
	m, acc = serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	bossID := addUser(t, acc, "boss@x.org")
	userID = addUser(t, acc, "u@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss, user = signIn(t, h, acc, "boss@x.org"), signIn(t, h, acc, "u@x.org")
	for _, c := range []client{boss, user} {
		c.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	}
	w := boss.do("POST", "/roadmaps/drafts", url.Values{"text": {"# Go\n\n## Types\n\ntypes\n\n## Loops\n\nloops\n"}})
	draft := w.Header().Get("Location")
	if w.Code != 303 {
		t.Fatalf("draft: %d %s", w.Code, w.Body)
	}
	if w := boss.do("POST", draft+"/confirm", url.Values{"rule": {"deepest"}, "title": {"Go <course>"}, "confirm": {"1"}, "no_ai": {"1"}}); w.Code != 303 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	for _, c := range []client{boss, user} { // after the import, so that no chapter detection starts
		c.do("POST", "/settings/privacy", url.Values{"ack": {"1"}})
	}
	tn, err := m.get(bossID, false)
	if err != nil {
		t.Fatal(err)
	}
	var dir string
	if err := tn.db.Reader().QueryRow(`SELECT dir_name FROM topics WHERE id = 1`).Scan(&dir); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(m.dir(bossID), "topics", dir, "lesson", "lesson.md"), "# Types\n\nSHARED LESSON")
	mustExec(t, tn.db.Writer(),
		`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (900, 1, 'lesson', 'topics/`+dir+`/lesson/lesson.md', 'x', 1)`,
		`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current, created_at) VALUES (1, 1, 900, '[]', 1, '2026-02-01T10:00:00.000Z')`)
	return m, acc, boss, user, userID
}

var shaRe = regexp.MustCompile(`name="sha" value="([0-9a-f]{64})"`)

// shareForm opens the preview of course 1 and returns the form as the admin would send it.
func shareForm(t *testing.T, boss client) url.Values {
	t.Helper()
	sha := shaRe.FindStringSubmatch(boss.page("/library/share?course=1"))
	if sha == nil {
		t.Fatal("no form in the preview")
	}
	return url.Values{"course": {"1"}, "sha": {sha[1]}, "read": {"1"}, "title": {"Go <shared>"}, "description": {"For all"}}
}

func share(t *testing.T, boss client) {
	t.Helper()
	if w := boss.do("POST", "/library", shareForm(t, boss)); w.Code != 303 || w.Header().Get("Location") != "/library" {
		t.Fatalf("share: %d %s", w.Code, w.Body)
	}
}

func text(key string, args ...any) string { return html.EscapeString(i18n.T("en", key, args...)) }

func TestLibraryPages(t *testing.T) {
	m, acc, boss, user, userID := libraryServer(t)
	tn, err := m.get(userID, false)
	if err != nil {
		t.Fatal(err)
	}
	count := func(q string) (n int) {
		t.Helper()
		if err := tn.db.Reader().QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const courses, link = `SELECT COUNT(*) FROM roadmaps`, `href="/library"`

	// Nothing shared yet: no link, an empty page.
	lacks(t, "/topics", user.page("/topics"), link)
	has(t, "/library", user.page("/library"), text("library.none"))

	// The admin's way in, and what the preview says.
	has(t, "the admin's topics", boss.page("/topics"), `href="/library/share?course=1"`)
	p := boss.page("/library/share?course=1")
	has(t, "preview", p, `href="/topics/1"`, `value="Go &lt;course&gt;"`, text("share.gap.lesson"), "Loops")
	lacks(t, "preview", p, text("share.gap.set"), text("share.gap.broken"), text("share.gap.suggested"))
	for _, q := range []string{"", "?course=x", "?course=99"} {
		if w := boss.do("GET", "/library/share"+q, nil); w.Code != 404 {
			t.Errorf("share%s: %d", q, w.Code)
		}
	}

	// Refused forms publish nothing and keep the typed text.
	for name, c := range map[string]struct {
		field, value, msg string
		code              int
	}{
		"unread":  {"read", "", text("share.err.read"), 422},
		"title":   {"title", " ", text("share.err.text", "200", "500"), 422},
		"long":    {"description", strings.Repeat("x", 501), text("share.err.text", "200", "500"), 422},
		"changed": {"sha", "old", text("share.err.changed"), 409},
	} {
		f := shareForm(t, boss)
		f.Set(c.field, c.value)
		w := boss.do("POST", "/library", f)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.msg) || c.field != "description" && !strings.Contains(w.Body.String(), "For all") {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if a, _ := acc.Audit(false); len(a) != 0 {
		t.Fatalf("a refused form was audited: %+v", a)
	}
	share(t, boss)

	// A user without a key adds it and reads the lesson: no job.
	has(t, "/topics in the first run", user.page("/topics"), text("library.first"), link)
	p = user.page("/library")
	has(t, "/library", p, "Go &lt;shared&gt;", "For all", text("library.counts", "2", "1", "0"), `action="/library/1/add"`)
	lacks(t, "/library", p, "/remove", text("library.hint.admin"))
	if w := user.do("POST", "/library/1/add", nil); w.Code != 303 || w.Header().Get("Location") != "/topics" {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	p = user.page("/topics")
	has(t, "/topics", p, "Go &lt;shared&gt;", link)
	lacks(t, "/topics", p, "/library/share")
	has(t, "the lesson", user.page("/topics/1"), "SHARED LESSON")
	if n := count(`SELECT COUNT(*) FROM jobs`); n != 0 {
		t.Errorf("%d jobs", n)
	}

	// The same outline again: asked first.
	w := user.do("POST", "/library/1/add", nil)
	if w.Code != 409 || !strings.Contains(w.Body.String(), text("library.again")) || !strings.Contains(w.Body.String(), `name="again"`) || count(courses) != 1 {
		t.Errorf("second add: %d, %d courses", w.Code, count(courses))
	}
	if w := user.do("POST", "/library/1/add", url.Values{"again": {"1"}}); w.Code != 303 || count(courses) != 2 {
		t.Errorf("confirmed add: %d, %d courses", w.Code, count(courses))
	}

	// A full quota and a damaged course create nothing.
	fresh := addUser(t, acc, "full@x.org")
	writeAt(t, filepath.Join(m.dir(fresh), "big"), strings.Repeat("x", 2<<20))
	if err := acc.SetQuota("full@x.org", 1); err != nil {
		t.Fatal(err)
	}
	full := signIn(t, user.h, acc, "full@x.org")
	full.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	if w := full.do("POST", "/library/1/add", nil); w.Code != 422 || !strings.Contains(w.Body.String(), text("editor.err.quota")) {
		t.Errorf("full quota: %d", w.Code)
	}
	if es, _ := os.ReadDir(filepath.Join(m.dir(fresh), "topics")); len(es) != 0 {
		t.Errorf("topics after a refused add: %v", es)
	}
	writeAt(t, filepath.Join(m.cfg.BaseDir, "shared", "1", "content.json"), "{}")
	if w := user.do("POST", "/library/1/add", url.Values{"again": {"1"}}); w.Code != 409 || !strings.Contains(w.Body.String(), text("library.err.damaged")) || count(courses) != 2 {
		t.Errorf("damaged: %d, %d courses", w.Code, count(courses))
	}

	// Removing leaves the copies.
	for range 2 { // the second is a second tab
		if w := boss.do("POST", "/library/1/remove", nil); w.Code != 303 {
			t.Errorf("remove: %d", w.Code)
		}
	}
	if w := user.do("POST", "/library/1/add", nil); w.Code != 404 || !strings.Contains(w.Body.String(), text("library.err.gone")) {
		t.Errorf("add after removal: %d", w.Code)
	}
	if count(courses) != 2 || !strings.Contains(user.page("/topics/1"), "SHARED LESSON") {
		t.Error("a copy is gone")
	}
	lacks(t, "/topics", user.page("/topics"), link)
}

func TestLibraryNeedsAdmin(t *testing.T) {
	_, acc, boss, user, _ := libraryServer(t)
	form := shareForm(t, boss)
	share(t, boss)
	refused := func(when string) {
		t.Helper()
		for _, x := range [][2]string{{"GET", "/library/share?course=1"}, {"POST", "/library"}, {"POST", "/library/1/remove"}} {
			if w := user.do(x[0], x[1], form); w.Code != 404 {
				t.Errorf("%s: %s %s: %d", when, x[0], x[1], w.Code)
			}
		}
	}
	refused("never an admin")
	acc.SetAdmin("u@x.org", true)
	has(t, "a new admin's list", user.page("/library"), "/library/1/remove")
	acc.SetAdmin("u@x.org", false)
	refused("former admin")
	has(t, "the list", user.page("/library"), "Go &lt;shared&gt;")
}

func TestLibraryAudit(t *testing.T) {
	m, acc, boss, _, _ := libraryServer(t)
	share(t, boss)
	if w := boss.do("POST", "/library/1/remove", nil); w.Code != 303 {
		t.Fatal(w.Code)
	}
	boss.do("POST", "/library/1/remove", nil) // already gone: no row
	a, err := acc.Audit(false)
	if err != nil || len(a) != 2 || a[0].Action != "unshare" || a[1].Action != "share" || a[1].Actor != a[1].Target || a[1].Course != 0 || a[1].ActorMail != "boss@x.org" {
		t.Fatalf("audit: %+v %v", a, err)
	}
	has(t, "/admin/audit", boss.page("/admin/audit"), text("admin.do.share"), text("admin.do.unshare"))

	// No row, no course.
	form := shareForm(t, boss)
	raw, err := sql.Open("sqlite", filepath.Join(m.cfg.BaseDir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	mustExec(t, raw, `DROP TABLE audit`)
	if w := boss.do("POST", "/library", form); w.Code != 500 {
		t.Errorf("share without an audit log: %d", w.Code)
	}
	has(t, "/library", boss.page("/library"), text("library.none"))
}

// AC-10: local mode has no trace of it.
func TestLibraryLocalMode(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
	tn, err := openTenant(t.Context(), cfg, sm, false, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	seedTopic(t, tn, "x")
	mustExec(t, tn.db.Writer(), `INSERT INTO meta (key, value) VALUES ('privacy_ack', '2026-01-01T00:00:00Z')`)
	c := client{t: t, h: tn.h}
	for _, x := range [][2]string{{"GET", "/library"}, {"POST", "/library"}, {"GET", "/library/share?course=1"}, {"POST", "/library/1/add"}, {"POST", "/library/1/remove"}} {
		if w := c.do(x[0], x[1], nil); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", x[0], x[1], w.Code)
		}
	}
	lacks(t, "/topics", c.page("/topics"), "/library")
	if _, err := os.Stat(filepath.Join(cfg.BaseDir, "shared")); !os.IsNotExist(err) {
		t.Errorf("shared folder in local mode: %v", err)
	}
}
