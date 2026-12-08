package i18n

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"learninghub/internal/ui"
)

// TestCatalogs: every language has exactly Persian's keys and the same %-verbs per message, so
// a Sprintf never gets a missing or extra argument.
func TestCatalogs(t *testing.T) {
	verbs := regexp.MustCompile(`%[a-z]`)
	for lang, c := range catalogs {
		for k, v := range fa {
			got, ok := c[k]
			if !ok {
				t.Errorf("%s: missing key %q", lang, k)
				continue
			}
			if a, b := verbs.FindAllString(v, -1), verbs.FindAllString(got, -1); strings.Join(a, "") != strings.Join(b, "") {
				t.Errorf("%s: %q verbs %v, fa has %v", lang, k, b, a)
			}
		}
		for k := range c {
			if _, ok := fa[k]; !ok {
				t.Errorf("%s: key %q not in fa", lang, k)
			}
		}
	}
}

func TestT(t *testing.T) {
	if got := T("en", "settings.usage.today", "3", "5"); got != "Today 3 of 5 tokens" {
		t.Errorf("en = %q", got)
	}
	if got := T("de", "layout.close"); got != fa["layout.close"] {
		t.Errorf("unknown language must fall back to fa, got %q", got)
	}
	if got := T("en", "no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key = %q", got)
	}
	if got := HTML("en", "settings.privacy.acked", "<b>"); got != "Accepted on <bdi>&lt;b&gt;</bdi>" {
		t.Errorf("HTML must escape args, got %q", got)
	}
	if Dir("fa") != "rtl" || Dir("en") != "ltr" {
		t.Error("Dir")
	}
}

// translated lists the templates already moved to the catalog (T19.5a); T19.5b adds the rest.
var translated = []string{"layout.html", "settings.html", "new.html", "review.html", "batch.html", "sync.html", "items.html", "topics.html", "draft.html", "topic.html"}

// TestTemplates: every {{t "k"}}/{{th "k"}} key exists, and translated templates have no Persian
// text left outside the catalog (the language picker's own name «فارسی» is meant to stay).
var mdAuto = regexp.MustCompile(`class="md"[^>]*dir="auto"|dir="auto"[^>]*class="md"`)

func TestTemplates(t *testing.T) {
	key := regexp.MustCompile(`(?:\{\{-?|\()\s*th?\s+"([^"]+)"`)
	persian := regexp.MustCompile(`[\x{0600}-\x{06FF}]+`)
	files, err := fs.Glob(ui.FS, "templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		b, err := fs.ReadFile(ui.FS, f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if mdAuto.MatchString(s) { // CR-71: dir=auto on a container falls back to LTR; use contentDir
			t.Errorf("%s: class=\"md\" element with dir=\"auto\"", f)
		}
		for _, m := range key.FindAllStringSubmatch(s, -1) {
			if _, ok := fa[m[1]]; !ok {
				t.Errorf("%s: key %q not in catalog", f, m[1])
			}
		}
		for _, name := range translated {
			if strings.HasSuffix(f, "/"+name) {
				for _, w := range persian.FindAllString(strings.ReplaceAll(s, ">فارسی<", ""), -1) {
					t.Errorf("%s: Persian text outside the catalog: %q", f, w)
				}
			}
		}
	}
}

// TestGoKeys (T19.5c): every literal key the Go code passes to the catalog exists, every label
// prefix has entries, and httpserver keeps no Persian outside comments, the digit table and the
// bilingual stale-CSRF page.
func TestGoKeys(t *testing.T) {
	key := regexp.MustCompile(`(?:\ba\.t|i18n\.T|i18n\.HTML|fileError)\([^"()]*?"([a-z_.]+)"`)
	prefix := regexp.MustCompile(`a\.label\("([a-z_.]+)"`)
	persian := regexp.MustCompile(`[\x{0600}-\x{06FF}]+`)
	files, _ := filepath.Glob("../*/*.go")
	more, _ := filepath.Glob("../*/*/*.go")
	n := 0
	for _, f := range append(files, more...) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if mdAuto.MatchString(s) { // CR-71: dir=auto on a container falls back to LTR; use contentDir
			t.Errorf("%s: class=\"md\" element with dir=\"auto\"", f)
		}
		for _, m := range key.FindAllStringSubmatch(s, -1) {
			n++
			if !Has(m[1]) {
				t.Errorf("%s: key %q not in catalog", f, m[1])
			}
		}
		for _, m := range prefix.FindAllStringSubmatch(s, -1) {
			if !slices.ContainsFunc(slices.Collect(maps.Keys(fa)), func(k string) bool { return strings.HasPrefix(k, m[1]+".") }) {
				t.Errorf("%s: label prefix %q has no entries", f, m[1])
			}
		}
		if !strings.Contains(f, "/httpserver/") {
			continue
		}
		for i, line := range strings.Split(s, "\n") {
			code, _, _ := strings.Cut(line, "//")
			if persian.MatchString(code) && !strings.Contains(line, "faDigits = ") && !strings.HasSuffix(f, "middleware.go") {
				t.Errorf("%s:%d: Persian text outside the catalog: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
	if n < 150 {
		t.Errorf("only %d catalog calls found; the scan regexp is broken", n)
	}
}

// TestScripts (T19.5d): every t("js.…") key app.js uses is in the catalog, theme.js has a label for
// each mode, and neither script keeps Persian outside comments and the search-folding regexps.
func TestScripts(t *testing.T) {
	key := regexp.MustCompile(`\bt\("([^"]+)"\)`)
	n := 0
	for _, f := range []string{"static/app.js", "static/theme.js"} {
		b, err := fs.ReadFile(ui.FS, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range key.FindAllStringSubmatch(string(b), -1) {
			n++
			if !Has(m[1]) {
				t.Errorf("%s: key %q not in catalog", f, m[1])
			}
		}
		for i, line := range strings.Split(string(b), "\n") {
			if scriptPersian(line) {
				t.Errorf("%s:%d: Persian text outside the catalog: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
	if n < 5 {
		t.Errorf("only %d t() calls found; the scan regexp is broken", n)
	}
	for _, mode := range []string{"auto", "light", "dark"} {
		if !Has("js.theme." + mode) {
			t.Errorf("theme.js: no js.theme.%s", mode)
		}
	}
	if js := JS("en"); js["js.copied"] != "Copied" || len(js) < 8 {
		t.Errorf("JS(en) = %v", js)
	}
}

// CR-74: strip only the search-folding calls (regexp literal and its replacement string) and comments (at line start or after
// whitespace, so "http://…" stays code), then look for Persian in what is left.
var (
	foldRegexp    = regexp.MustCompile(`\.replace\(/(?:\\.|[^/\\\n])+/[a-z]*(?:,\s*"[^"]*"\))?`)
	scriptComment = regexp.MustCompile(`(^|\s)//.*$`)
	persianLetter = regexp.MustCompile(`[\x{0600}-\x{06FF}]`)
)

func scriptPersian(line string) bool {
	return persianLetter.MatchString(scriptComment.ReplaceAllString(foldRegexp.ReplaceAllString(line, ""), ""))
}

func TestScriptPersian(t *testing.T) {
	for line, want := range map[string]bool{
		`btn.textContent = "کپی"; x.replace(/ي/g, "ی")`: true,
		`"http://x/کپی"`:              true,
		`s = s.replace(/[يى]/g, "y")`: false,
		`// فارسی`:                    false,
		`a = "http://x" // فارسی`:     false,
		`x.replace(/\/ي/g, "")`:       false,
	} {
		if got := scriptPersian(line); got != want {
			t.Errorf("scriptPersian(%q) = %v, want %v", line, got, want)
		}
	}
}
