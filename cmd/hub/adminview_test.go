package main

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"html"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
	"learninghub/internal/store"
)

// openClosed opens the database in dir as nobody's tenant, so that no job starts.
func openClosed(t *testing.T, dir string) *store.DB {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// seedWork gives the user of dir two courses. In «Go web»: a mastered topic with one of two exercises
// answered, a fresh topic below it, and an archived one. «Rust» has one untouched topic.
func seedWork(t *testing.T, dir string, db *store.DB) {
	t.Helper()
	blank := []byte("// blank\n")
	ans := filepath.Join(dir, "topics", "01-vars", "exercises", "set-01")
	if err := os.MkdirAll(ans, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"q01.go": []byte("my answer"), "q02.go": blank} {
		if err := os.WriteFile(filepath.Join(ans, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := func(id int, kind, rel string) string {
		return fmt.Sprintf(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (%d, 1, '%s', 'topics/01-vars/%s', 'x', 1)`, id, kind, rel)
	}
	ex := func(n int) string {
		return fmt.Sprintf(`INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (1, 'q0%d', %d, 'q', 'coding', 'easy', 1, %d, '%s')`, n, n, 4+n, fsx.HashBytes(blank))
	}
	mustExec(t, db.Writer(),
		`INSERT INTO roadmaps (id, slug, title, select_rule, created_at, target_date) VALUES (1, 'go', 'Go <web>', '{}', '2026-01-02T10:00:00.000Z', '2027-03-04')`,
		`INSERT INTO roadmaps (id, slug, title, select_rule, created_at) VALUES (2, 'rust', 'Rust', '{}', '2026-05-06T10:00:00.000Z')`,
		`INSERT INTO groups (id, roadmap_id, stable_key, title, level, ord) VALUES (1, 1, 'g', 'Basics', 2, 1)`,
		`INSERT INTO topics (id, roadmap_id, group_id, stable_key, title, title_norm, ord, slug, dir_name, status) VALUES (1, 1, 1, 'a', 'Variables', 'x', 1, 'vars', '01-vars', 'evaluated')`,
		`INSERT INTO topics (id, roadmap_id, group_id, parent_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (2, 1, 1, 1, 'b', 'Loops', 'x', 2, 'loops', '02-loops')`,
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, state) VALUES (3, 1, 'c', 'Old topic', 'x', 3, 'old', '03-old', 'archived')`,
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (4, 2, 'd', 'Ownership', 'x', 1, 'own', '04-own')`,
		file(1, "lesson", "lesson.md"), file(2, "exercises_md", "exercises/set-01/exercises.md"), file(3, "manifest", "exercises/set-01/manifest.json"),
		file(4, "rubric", ".internal/rubric.json"), file(5, "answer", "exercises/set-01/q01.go"), file(6, "answer", "exercises/set-01/q02.go"),
		file(7, "result", "result.json"), file(8, "summary", "summary.md"),
		`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current, created_at) VALUES (1, 1, 1, '[]', 1, '2026-02-01T10:00:00.000Z')`,
		`INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current, created_at) VALUES (1, 1, 1, 2, 3, 4, 1, '2026-02-02T10:00:00.000Z')`,
		ex(1), ex(2),
		`INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial, result_file, summary_file, started_at, finished_at)
			VALUES (1, 1, 'full', 1, 91.5, 1, 2, 0, 7, 8, '2026-02-03T10:00:00.000Z', '2026-02-03T10:05:00.000Z')`)
}

var (
	trRe  = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	tdRe  = regexp.MustCompile(`(?s)</t[dh]>`)
	tagRe = regexp.MustCompile(`(?s)<[^>]+>`)
)

// tableRows is the text of each table row on the page, cells parted by "|".
func tableRows(page string) (out []string) {
	for _, tr := range trRe.FindAllStringSubmatch(page, -1) {
		s := tagRe.ReplaceAllString(tdRe.ReplaceAllString(tr[1], "|"), "")
		cells := strings.Split(s, "|")
		for i := range cells {
			cells[i] = strings.Join(strings.Fields(cells[i]), " ")
		}
		out = append(out, strings.Trim(strings.Join(cells, "|"), "|"))
	}
	return out
}

func views(t *testing.T, acc *accounts.Store) []accounts.AuditRow {
	t.Helper()
	a, err := acc.Audit(true)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func userPath(id int64) string { return fmt.Sprintf("/admin/users/%d", id) }

// AC-25 and FR-67..FR-72, FR-79: the numbers are the learner's own, and no other address opens them.
func TestAdminUserAndCourse(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	bossID, userID, otherID := addUser(t, acc, "boss@x.org"), addUser(t, acc, "u@x.org"), addUser(t, acc, "other@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss, user := signIn(t, h, acc, "boss@x.org"), signIn(t, h, acc, "u@x.org")
	for _, c := range []client{boss, user} {
		c.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	}
	tn, err := m.get(userID, false)
	if err != nil {
		t.Fatal(err)
	}
	seedWork(t, m.dir(userID), tn.db)
	other := openClosed(t, m.dir(otherID))
	mustExec(t, other.Writer(), `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'x', 'Other course', '{}')`)
	other.Close()

	if p := boss.do("GET", "/admin", nil).Body.String(); !strings.Contains(p, `<a href="`+userPath(userID)+`"><bdi>u@x.org</bdi></a>`) {
		t.Error("the user list does not link to the user")
	}
	w := boss.do("GET", userPath(userID), nil)
	page := w.Body.String()
	want := []string{
		"Course|Imported|Topics|With a lesson|Evaluated|Mastered|average score|Last activity",
		"Go &lt;web&gt;|2026-01-02|2|1|1|1|91.50|2026-02-03",
		"Rust|2026-05-06|1|0|0|0|–|–",
	}
	if got := tableRows(page); w.Code != 200 || !slices.Equal(got, want) {
		t.Errorf("user page %d:\n%s", w.Code, strings.Join(got, "\n"))
	}
	bar := i18n.T("en", "admin.view.bar", "u@x.org")
	if !strings.Contains(page, bar) || !strings.Contains(page, `href="`+userPath(userID)+`/courses/1"`) {
		t.Error("no read-only line or no link to the course")
	}

	w = boss.do("GET", userPath(userID)+"/courses/1", nil)
	page = w.Body.String()
	want = []string{
		"Topic|Status|Lesson|Answers|Attempts|Latest score|Last activity",
		"Basics",
		"Variables|Evaluated|Yes|1 of 2|1|91.50 Mastered|2026-02-03",
		"Loops|Created|–|–|0|–|–",
		"Old topic Archived|Created|–|–|0|–|–",
	}
	if got := tableRows(page); w.Code != 200 || !slices.Equal(got, want) {
		t.Errorf("course page %d:\n%s", w.Code, strings.Join(got, "\n"))
	}
	user.do("POST", "/settings/privacy", url.Values{"ack": {"1"}})
	own := user.do("GET", "/topics", nil).Body.String()
	for _, s := range []string{i18n.T("en", "topics.evaluated", "1", "2"), i18n.T("en", "topics.mastered", "1", "2"), `<span class="score">91.50</span>`} {
		if !strings.Contains(page, s) || !strings.Contains(own, s) {
			t.Errorf("%q: admin %v, learner %v", s, strings.Contains(page, s), strings.Contains(own, s))
		}
	}
	if !strings.Contains(page, bar) || !strings.Contains(page, "2027-03-04") || strings.Contains(page, `method="post" action="/admin`) {
		t.Error("course page: read-only line, target date or a form")
	}
	if n := len(views(t, acc)); n != 2 {
		t.Fatalf("%d views recorded, want 2", n)
	}

	// Wrong addresses: 404, and nothing in the log.
	for _, p := range []string{userPath(999), "/admin/users/x", userPath(otherID) + "/courses/2", userPath(userID) + "/courses/3",
		userPath(userID) + "/courses/x", userPath(bossID) + "/courses/1", userPath(999) + "/courses/1"} {
		if w := boss.do("GET", p, nil); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, p := range []string{userPath(userID), userPath(userID) + "/courses/1"} {
		if w := user.do("GET", p, nil); w.Code != 404 {
			t.Errorf("non-admin %s: %d", p, w.Code)
		}
	}
	if n := len(views(t, acc)); n != 2 {
		t.Errorf("a 404 was recorded: %d views", n)
	}

	// Someone who never signed in, and a disabled user.
	fresh := addUser(t, acc, "fresh@x.org")
	if w := boss.do("GET", userPath(fresh), nil); w.Code != 200 || !strings.Contains(w.Body.String(), i18n.T("en", "admin.courses.none")) {
		t.Errorf("user without data: %d", w.Code)
	}
	if w := boss.do("GET", userPath(fresh)+"/courses/1", nil); w.Code != 404 {
		t.Errorf("course of a user without data: %d", w.Code)
	}
	if _, err := os.Stat(m.dir(fresh)); !os.IsNotExist(err) {
		t.Errorf("looking made a folder: %v", err)
	}
	acc.SetDisabled("other@x.org", true)
	if w := boss.do("GET", userPath(otherID), nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Other course") {
		t.Errorf("disabled user: %d", w.Code)
	}

	acc.SetAdmin("boss@x.org", false)
	for _, p := range []string{userPath(userID), userPath(userID) + "/courses/1"} {
		if w := boss.do("GET", p, nil); w.Code != 404 {
			t.Errorf("former admin %s: %d", p, w.Code)
		}
	}
}

// folder maps every file below dir to its hash, without SQLite's -wal and -shm.
func folder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || strings.HasSuffix(p, "-wal") || strings.HasSuffix(p, "-shm") {
			return err
		}
		if d.IsDir() {
			out[p] = "dir"
			return nil
		}
		b, err := os.ReadFile(p)
		out[p] = fmt.Sprintf("%x", sha256.Sum256(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// AC-26: looking changes nothing and starts no job, even with one waiting.
func TestAdminViewChangesNothing(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	addUser(t, acc, "boss@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss := signIn(t, h, acc, "boss@x.org")
	id := addUser(t, acc, "u@x.org")
	db := openClosed(t, m.dir(id))
	seedTopicWork(t, m.dir(id), db, "")
	mustExec(t, db.Writer(), `INSERT INTO jobs (kind, scope_key, topic_id, status) VALUES ('lesson', 'topic:2', 2, 'queued')`)
	db.Close() // everything is in app.db now, so its bytes are the whole database
	before := folder(t, m.dir(id))

	pages := []string{"", "/courses/1", "/courses/2"}
	for _, tab := range topicTabs {
		pages = append(pages, topicURL+tab)
	}
	for _, p := range pages {
		if w := boss.do("GET", userPath(id)+p, nil); w.Code != 200 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
	m.mu.Lock()
	open := m.ts[id] != nil
	m.mu.Unlock()
	if open {
		t.Error("the learner's tenant was opened")
	}
	if after := folder(t, m.dir(id)); !maps.Equal(before, after) {
		t.Errorf("files changed:\n%v\n%v", before, after)
	}
	us, _ := acc.List()
	for _, u := range us {
		if u.ID == id && !u.Seen.IsZero() {
			t.Error("the learner counts as seen")
		}
	}

	// The view cannot write, whatever is asked of it.
	v, err := m.OpenView(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := v.DB.Writer().Exec(`UPDATE topics SET last_opened_at = 'x'`); err == nil {
		t.Error("the learner's database is writable")
	}
}

// AC-28: one row per page and hour; no row, no content.
func TestAdminViewNeedsAudit(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	bossID := addUser(t, acc, "boss@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss := signIn(t, h, acc, "boss@x.org")
	id := addUser(t, acc, "u@x.org")
	db := openClosed(t, m.dir(id))
	seedWork(t, m.dir(id), db)
	db.Close()

	pages := []string{userPath(id), userPath(id) + "/courses/1", userPath(id) + topicURL}
	for range 2 {
		for _, p := range pages {
			if w := boss.do("GET", p, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Go &lt;web&gt;") {
				t.Fatalf("%s: %d", p, w.Code)
			}
		}
	}
	vs := views(t, acc) // newest first
	if len(vs) != 3 || vs[2].Course != 0 || vs[1].Course != 1 || vs[1].Topic != 0 || vs[0].Course != 1 || vs[0].Topic != 1 || vs[0].Target != id || vs[0].Actor != bossID {
		t.Fatalf("views: %+v", vs)
	}

	raw, err := sql.Open("sqlite", filepath.Join(m.cfg.BaseDir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	mustExec(t, raw, `DROP TABLE audit`)
	for _, p := range pages {
		w := boss.do("GET", p, nil)
		if b := w.Body.String(); w.Code != 500 || strings.Contains(b, "Go") || strings.Contains(b, "u@x.org") {
			t.Errorf("%s without an audit log: %d %s", p, w.Code, b)
		}
	}
}

// TDD §19.6: a disabled user's tenant never opens, so start migrates their database.
func TestStartMigratesDisabledUsers(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	addUser(t, acc, "boss@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss := signIn(t, h, acc, "boss@x.org")
	boss.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	id := addUser(t, acc, "u@x.org")
	acc.SetDisabled("u@x.org", true)
	db := openClosed(t, m.dir(id))
	seedWork(t, m.dir(id), db)
	// Back to the schema before 0030.
	mustExec(t, db.Writer(), `ALTER TABLE flashcards DROP COLUMN relearn_at`, `ALTER TABLE card_reviews DROP COLUMN relearn`,
		fmt.Sprintf(`PRAGMA user_version = %d`, store.SchemaVersion()-1))
	db.Close()
	// Today's backup exists, so the hourly backup does not open the database and migrate it by accident.
	bk := filepath.Join(m.dir(id), ".app", "backup")
	if err := os.MkdirAll(bk, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bk, "app-"+time.Now().UTC().Format("2006-01-02")+".db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := boss.do("GET", userPath(id), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), html.EscapeString(i18n.T("en", "admin.courses.unreadable"))) {
		t.Fatalf("old database: %d", w.Code)
	}
	if w := boss.do("GET", userPath(id)+"/courses/1", nil); w.Code != 303 || w.Header().Get("Location") != userPath(id) {
		t.Errorf("course in an old database: %d", w.Code)
	}
	m.start(acc)
	if w := boss.do("GET", userPath(id), nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Go &lt;web&gt;") {
		t.Errorf("after the start: %d", w.Code)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ts[id] != nil {
		t.Error("the disabled user's tenant was opened")
	}
}
