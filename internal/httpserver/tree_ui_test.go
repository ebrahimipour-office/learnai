package httpserver_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// TestTreeUI is T8.7 (§13.6): the tree preview lists every record indented with a tick and an
// editable title; the topic list nests children under their parent; the panel shows the ancestor
// breadcrumb and the sub-records.
func TestTreeUI(t *testing.T) {
	e := newEnv(t)
	draft := e.upload("go.md", []byte("# Go\n## Basics\nintro\n### Types\n### Loops\n## Tools\n")).Header().Get("Location")
	e.selection(draft, url.Values{"rule": {"tree"}}, true)

	page := e.do(httptest.NewRequest(http.MethodGet, draft, nil)).Body.String()
	for _, want := range []string{`class="chapters tree-rows"`, `class="topic depth-0"`, `class="topic depth-1"`,
		`name="ch_title" value="Types"`, "خط 2 تا 3"} {
		if !strings.Contains(page, want) {
			t.Errorf("tree preview lacks %q", want)
		}
	}
	if strings.Contains(page, "ادغام") {
		t.Error("tree preview offers merge")
	}

	// Rename Types and untick Tools; the rows keep the heading lines.
	keys := regexp.MustCompile(`name="include" value="([^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(keys) != 4 {
		t.Fatalf("rows: %d, want 4", len(keys))
	}
	e.selection(draft, url.Values{"rule": {"tree"}, "shown_rule": {"tree"},
		"ch_line": {"2", "4", "5", "6"}, "ch_title": {"Basics", "Data types", "Loops", "Tools"},
		"include": {keys[0][1], keys[1][1], keys[2][1]}}, true)
	if rec := e.confirm(draft, url.Values{"csrf_token": {e.sm.CSRFToken()}, "confirm": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}

	var basics, types int64
	if err := e.db.Writer().QueryRow(`SELECT id FROM topics WHERE title = 'Basics'`).Scan(&basics); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Writer().QueryRow(`SELECT id FROM topics WHERE title = 'Data types' AND parent_id = ?`, basics).Scan(&types); err != nil {
		t.Fatalf("renamed child: %v", err)
	}

	list := e.do(httptest.NewRequest(http.MethodGet, "/topics", nil)).Body.String()
	nested := regexp.MustCompile(`(?s)<a href="/topics/` + fmt.Sprint(basics) + `"><bdi>Basics</bdi></a>.*?<ul>\s*<li class="topic">\s*<a href="/topics/` + fmt.Sprint(types) + `">`)
	if !nested.MatchString(list) {
		t.Errorf("list does not nest Data types under Basics:\n%s", list)
	}
	if strings.Contains(list, "Tools") {
		t.Error("unticked Tools is listed")
	}

	child := e.do(httptest.NewRequest(http.MethodGet, fmt.Sprintf("/topics/%d", types), nil)).Body.String()
	if !strings.Contains(child, fmt.Sprintf(`› <a href="/topics/%d"><bdi>Basics</bdi></a>`, basics)) {
		t.Error("child panel has no breadcrumb link to its parent")
	}
	parent := e.do(httptest.NewRequest(http.MethodGet, fmt.Sprintf("/topics/%d", basics), nil)).Body.String()
	if !strings.Contains(parent, "زیررکوردها (۲)") || !strings.Contains(parent, fmt.Sprintf(`<a href="/topics/%d"><bdi>Data types</bdi></a>`, types)) {
		t.Error("parent panel does not list its sub-records")
	}
}

func TestTopicSearchEmptyAndGroupMatching(t *testing.T) {
	e := newEnv(t)
	draft := e.upload("book.md", []byte("# Go Book\n## Phase 1 - Advanced Concepts\n### Concurrency\n### Channels\n")).Header().Get("Location")
	e.selection(draft, url.Values{"rule": {"deepest"}}, true)
	if rec := e.confirm(draft, url.Values{"csrf_token": {e.sm.CSRFToken()}, "confirm": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}

	// 1. Searching by group name matches its topics
	resGroup := e.do(httptest.NewRequest(http.MethodGet, "/topics?q=Advanced", nil)).Body.String()
	if !strings.Contains(resGroup, "Concurrency") || !strings.Contains(resGroup, "Channels") {
		t.Errorf("expected search by group name 'Advanced' to return topics, got: %s", resGroup)
	}

	// 2. Searching with 0 matches displays distinct empty search message
	resEmpty := e.do(httptest.NewRequest(http.MethodGet, "/topics?q=NonExistentQuery", nil)).Body.String()
	if !strings.Contains(resEmpty, "هیچ موضوعی با این مشخصات یافت نشد.") {
		t.Errorf("expected empty search note, got: %s", resEmpty)
	}
	if !strings.Contains(resEmpty, "<strong>۰</strong> موضوع یافت شد") {
		t.Errorf("expected 0 matches count, got: %s", resEmpty)
	}
}

// TestConfirmSavesUnsavedTitles is CR-81: both confirm buttons send #draft-form, so titles and ticks
// edited without «ذخیره عنوان‌ها» are recorded; an invalid edit is 422, imports nothing and stays in the fields.
func TestConfirmSavesUnsavedTitles(t *testing.T) {
	const md = "# Go\n## Basics\nintro\n### Types\n## Tools\n"
	include := regexp.MustCompile(`name="include" value="([^"]+)"`)
	titles := func(e *env) (s string) {
		t.Helper()
		if err := e.db.Writer().QueryRow(`SELECT COALESCE(group_concat(title, '|'), '') FROM (SELECT title FROM topics ORDER BY id)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	// setup returns a draft showing the given rule, and the form its page would send.
	setup := func(t *testing.T, rule string) (*env, string, url.Values) {
		e := newEnv(t)
		draft := e.upload("go.md", []byte(md)).Header().Get("Location")
		form := url.Values{"rule": {rule}}
		if rule == "chapters" {
			form = url.Values{"rule": {rule}, "ch_line": {"2", "5"}, "ch_end": {"4", "5"}, "ch_title": {"Basics", "Tools"}}
		}
		if rec := e.selection(draft, form, false); rec.Code != http.StatusSeeOther {
			t.Fatalf("selection: %d", rec.Code)
		}
		form.Set("shown_rule", rule)
		for _, m := range include.FindAllStringSubmatch(e.get(draft).Body.String(), -1) {
			form.Add("include", m[1])
		}
		if rule == "tree" {
			form["ch_line"], form["ch_title"] = []string{"2", "4", "5"}, []string{"Basics", "Types", "Tools"}
		}
		form.Set("csrf_token", e.sm.CSRFToken())
		form.Set("confirm", "1")
		return e, draft, form
	}
	withAI := func(t *testing.T, e *env) {
		if _, err := e.db.Writer().Exec(`UPDATE import_drafts SET ai_suggestion = '{"rule":{"kind":"deepest"},"reason":"r","job_id":1}'`); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		name, rule, query string
		ai                bool
		want              string
	}{
		{"main button, tree", "tree", "", true, "مبانی|Types"},
		{"main button, chapters", "chapters", "", true, "مبانی"},
		{"without AI, tree", "tree", "?no_ai=1&rule=tree", false, "مبانی|Types"},
		{"without AI, chapters", "chapters", "?no_ai=1&rule=tree", false, "مبانی|Types|Tools"}, // every heading (I10)
	} {
		t.Run(c.name, func(t *testing.T) {
			e, draft, form := setup(t, c.rule)
			if c.ai {
				withAI(t, e)
			}
			form["ch_title"][0] = " مبانی "
			form["include"] = form["include"][:len(form["include"])-1] // Tools unticked, not saved either
			if rec := e.post(draft+"/confirm"+c.query, form, false); rec.Code != http.StatusSeeOther {
				t.Fatalf("confirm: %d\n%s", rec.Code, rec.Body.String())
			}
			if got := titles(e); got != c.want {
				t.Errorf("topics = %q, want %q", got, c.want)
			}
		})
	}

	for _, query := range []string{"", "?no_ai=1&rule=tree"} {
		t.Run("invalid edit"+query, func(t *testing.T) {
			e, draft, form := setup(t, "tree")
			if query == "" {
				withAI(t, e)
			}
			form["ch_title"] = []string{"مبانی", "  ", "Tools"}
			form["include"] = form["include"][:2]
			form.Set("title", "کتاب من")
			rec := e.post(draft+"/confirm"+query, form, false)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || titles(e) != "" {
				t.Fatalf("want 422 and no topics, got %d %q", rec.Code, titles(e))
			}
			for _, want := range []string{"فصل 2: عنوان خالی است", `name="ch_title" value="مبانی"`, `name="title" value="کتاب من"`} {
				if !strings.Contains(body, want) {
					t.Errorf("refused page lacks %q", want)
				}
			}
			if n := strings.Count(body, " checked"); n != 2 {
				t.Errorf("%d boxes ticked, want 2", n)
			}
		})
	}

	// A rule picked but not applied (no JavaScript) was never previewed: the shown one is imported.
	t.Run("unapplied rule", func(t *testing.T) {
		e, draft, form := setup(t, "deepest")
		withAI(t, e)
		form.Set("rule", "tree")
		if rec := e.post(draft+"/confirm", form, false); rec.Code != http.StatusSeeOther || titles(e) != "Types|Tools" {
			t.Errorf("confirm: %d %q", rec.Code, titles(e))
		}
	})

	// Headings that a listed row may not have (over 200 characters) still import while nothing is edited.
	t.Run("long heading", func(t *testing.T) {
		e := newEnv(t)
		long := strings.Repeat("x", 250)
		draft := e.upload("go.md", []byte("# Go\n## "+long+"\n")).Header().Get("Location")
		e.selection(draft, url.Values{"rule": {"tree"}}, false)
		key := include.FindStringSubmatch(e.get(draft).Body.String())[1]
		rec := e.confirm(draft, url.Values{"csrf_token": {e.sm.CSRFToken()}, "confirm": {"1"}, "rule": {"tree"}, "shown_rule": {"tree"},
			"ch_line": {"2"}, "ch_title": {long}, "include": {key}})
		if rec.Code != http.StatusSeeOther || titles(e) != long {
			t.Errorf("confirm: %d", rec.Code)
		}
	})
}
