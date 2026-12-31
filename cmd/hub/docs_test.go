package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"learninghub/internal/services/rebuild"

	"github.com/BurntSushi/toml"
)

func tomlKeys(t *testing.T, src string) []string {
	t.Helper()
	var m map[string]any
	if _, err := toml.Decode(src, &m); err != nil {
		t.Fatal(err)
	}
	var out []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if sub, ok := v.(map[string]any); ok {
				walk(prefix+k+".", sub)
			} else {
				out = append(out, prefix+k)
			}
		}
	}
	walk("", m)
	sort.Strings(out)
	return out
}

// T22.24: the README config blocks list exactly the keys of config.example.toml. The README is the same on
// main and server, so the keys only this branch has are in a block of their own (T22.32).
func TestReadmeConfigKeysMatchExample(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)\n## [^\n]*Configuration Reference.*?```toml\n(.*?)```").
		FindSubmatch(bytes.ReplaceAll(readme, []byte("\r\n"), []byte("\n"))) // a Windows checkout has CRLF
	if m == nil {
		t.Fatal("README has no toml block under the configuration reference")
	}
	extra := regexp.MustCompile("(?s)\n### Extra Configuration Keys\n.*?```toml\n(.*?)```").FindStringSubmatch(doc(t, "README.md"))
	if extra == nil {
		t.Fatal("README has no toml block under the extra configuration keys")
	}
	keys := append(tomlKeys(t, string(m[1])), tomlKeys(t, extra[1])...)
	sort.Strings(keys)
	got, want := strings.Join(keys, "\n"), strings.Join(tomlKeys(t, string(example)), "\n")
	if got != want {
		t.Errorf("README toml keys differ from config.example.toml\nREADME:\n%s\nexample:\n%s", got, want)
	}
}

// T22.24: relative Markdown links in the user-facing docs point at files that exist.
func TestDocLinksResolve(t *testing.T) {
	re := regexp.MustCompile(`\]\(([^)#:]+)(#[^)]*)?\)`)
	for _, f := range []string{"README.md", "INSTALL.md"} {
		b, err := os.ReadFile("../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if _, err := os.Stat("../../" + m[1]); err != nil {
				t.Errorf("%s links to missing %s", f, m[1])
			}
		}
	}
}

// doc reads a file of the repository root with "\n" line ends (a Windows checkout has CRLF).
func doc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// githubAnchor is GitHub's heading id: lower case, only letters, marks, numbers, "_", "-" and spaces are
// kept, and spaces become "-". Of "<img …> Title" the space before the title is left.
func githubAnchor(heading string) string {
	heading = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(heading, "")
	drop := regexp.MustCompile(`[^\p{L}\p{M}\p{N}_\- ]`)
	return strings.ReplaceAll(drop.ReplaceAllString(strings.ToLower(heading), ""), " ", "-")
}

// CR-128: in-page links of the README match a heading.
func TestReadmeAnchorsResolve(t *testing.T) {
	src := regexp.MustCompile("(?ms)^\\s*```.*?^\\s*```").ReplaceAllString(doc(t, "README.md"), "") // no headings in code
	anchors := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(src, -1) {
		anchors[githubAnchor(m[1])] = true
	}
	links := regexp.MustCompile(`\]\(#([^)]*)\)`).FindAllStringSubmatch(src, -1)
	if len(links) == 0 {
		t.Fatal("no in-page links found")
	}
	for _, m := range links {
		if a, err := url.PathUnescape(m[1]); err != nil || !anchors[a] {
			t.Errorf("README links to #%s, which is no heading", m[1])
		}
	}
}

// CR-128: the README asks for the Go version of go.mod.
func TestReadmeGoVersion(t *testing.T) {
	want := regexp.MustCompile(`(?m)^go (\S+)$`).FindStringSubmatch(doc(t, "go.mod"))[1]
	readme := doc(t, "README.md")
	for _, s := range []string{"badge/Go-" + want + "%2B-", "Go " + want + " or higher"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
}

// cliSource returns the commands main dispatches on and every "command --flag" of the flag sets.
func cliSource(t *testing.T) (commands, flags map[string]bool) {
	t.Helper()
	commands, flags = map[string]bool{}, map[string]bool{}
	str := func(e ast.Expr) string {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
			s, _ := strconv.Unquote(l.Value)
			return s
		}
		return ""
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			set := "" // command of the flag set made in this function
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CaseClause:
					for _, e := range n.List {
						if s := str(e); s != "" && fn.Name.Name == "main" {
							commands[s] = true
						}
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || len(n.Args) == 0 {
						break
					}
					recv, _ := sel.X.(*ast.Ident)
					switch {
					case sel.Sel.Name == "NewFlagSet":
						set = str(n.Args[0])
					case set != "" && recv != nil && recv.Name == "fs" && sel.Sel.Name != "Parse":
						for _, a := range n.Args[:min(2, len(n.Args))] { // fs.String("x", …) or fs.StringVar(&v, "x", …)
							if s := str(a); s != "" {
								flags[set+" --"+s] = true
								break
							}
						}
					}
				}
				return true
			})
		}
	}
	return commands, flags
}

// CR-129: the README's CLI blocks (shared, and extra on this branch) name every command, and for every flag
// the commands that take it.
func TestReadmeCLIReference(t *testing.T) {
	m := regexp.MustCompile("(?s)```\nUsage: hub.*?\nCommands:\n(.*?)\nFlags:\n(.*?)```").FindAllStringSubmatch(doc(t, "README.md"), -1)
	if len(m) != 2 {
		t.Fatalf("README has %d CLI reference blocks, want 2", len(m))
	}
	commands, flags := map[string]bool{}, map[string]bool{}
	for _, l := range regexp.MustCompile(`(?m)^  (\w+) `).FindAllStringSubmatch(m[0][1]+"\n"+m[1][1], -1) {
		commands[l[1]] = true
	}
	// "  --flag   text (serve, doctor)" or "(serve only)"
	for _, l := range regexp.MustCompile(`(?m)^  --(\S+) .*\(([^()]+)\)$`).FindAllStringSubmatch(m[0][2]+m[1][2], -1) {
		for _, c := range strings.Split(strings.TrimSuffix(l[2], " only"), ", ") {
			flags[c+" --"+l[1]] = true
		}
	}
	wantCommands, wantFlags := cliSource(t)
	if len(wantCommands) == 0 || len(wantFlags) == 0 {
		t.Fatal("no commands or flags found in the source")
	}
	for _, c := range []struct {
		what      string
		got, want map[string]bool
	}{{"commands", commands, wantCommands}, {"flags", flags, wantFlags}} {
		got, want := slices.Sorted(maps.Keys(c.got)), slices.Sorted(maps.Keys(c.want))
		if !slices.Equal(got, want) {
			t.Errorf("README %s differ from the source\nREADME: %q\nsource: %q", c.what, got, want)
		}
	}
}

// CR-131: the README names every `hub user` subcommand and `hub mail test`, and links to the server guides
// with full addresses, because the same README is on main, which does not have them.
func TestReadmeServerMode(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "user.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CaseClause); ok {
			for _, e := range c.List {
				if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
					s, _ := strconv.Unquote(l.Value)
					want = append(want, s)
				}
			}
		}
		return true
	})
	readme := doc(t, "README.md")
	m := regexp.MustCompile(`(?m)^  user +Manage accounts: (.*) \(server mode only\)$`).FindStringSubmatch(readme)
	if m == nil {
		t.Fatal("README's CLI reference has no list of `hub user` subcommands")
	}
	got := strings.Split(m[1], ", ")
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("README `hub user` subcommands: %q, source: %q", got, want)
	}
	for _, s := range []string{"hub mail test ", masterKeyEnv} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
	for _, f := range []string{"docs/server-deploy.md", "docs/server-local.md"} {
		if !strings.Contains(readme, "/blob/server/"+f+")") {
			t.Errorf("README does not link to %s", f)
		}
		if _, err := os.Stat("../../" + f); err != nil {
			t.Error(err)
		}
	}
}

// CR-130: the README names everything `hub rebuild` cannot recover. A new entry of NotRecovered needs its
// words here and in the README.
func TestReadmeNamesNotRecovered(t *testing.T) {
	words := map[string][]string{
		"roadmap titles":        {"roadmap titles", "target dates"},
		"topics archived":       {"hand-archived topics"},
		"renames linked":        {"renames linked in a re-import"},
		"topics merged":         {"hand-merged topics"},
		"lesson keywords":       {"lesson keywords"},
		"suggestions":           {"suggestions"},
		"lesson questions":      {"lesson questions"},
		"review cards":          {"review cards", "review log"},
		"output-prediction":     {"output-prediction drills"},
		"recall results":        {"recall results"},
		"answers to the":        {"answers to the questions inside lessons"},
		"chapter projects":      {"chapter projects", "gradings"},
		"revealed":              {"revealed hints"},
		"broken-exercise marks": {"broken-exercise marks set or cleared after the last evaluation"},
		"review flags":          {"review flags other than"},
		"settings saved":        {"settings saved in the app"},
		"jobs":                  {"jobs"},
		"audit log":             {"audit log"},
	}
	m := regexp.MustCompile(`\*\*Not recovered:\*\*([^\n]*?)\. For a `).FindStringSubmatch(doc(t, "README.md"))
	if m == nil {
		t.Fatal("README has no list of what rebuild does not recover")
	}
	for _, entry := range rebuild.NotRecovered {
		known := false
		for prefix, ws := range words {
			if !strings.HasPrefix(entry, prefix) {
				continue
			}
			known = true
			for _, w := range ws {
				if !strings.Contains(m[1], w) {
					t.Errorf("README does not name %q (rebuild: %q)", w, entry)
				}
			}
		}
		if !known {
			t.Errorf("rebuild does not recover %q: name it in the README and in this test", entry)
		}
	}
}

// T22.33: the app and the documents use Lucide icons, not emoji, and every icon a document names exists.
// Arrows and the box drawings of diagrams are text, not emoji.
func TestIconsNotEmoji(t *testing.T) {
	emoji := regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{231A}-\x{23FF}\x{2600}-\x{27BF}\x{2B00}-\x{2BFF}\x{2139}\x{FE0F}]`)
	icon := regexp.MustCompile(`(?m)(?:<img src="|^\[\w+\]: )([^" \n]*icons/[\w-]+\.svg)`)
	inCode := regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")
	check := func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.Contains([]string{".md", ".go", ".html", ".css", ".js"}, filepath.Ext(p)) {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := string(b)
		if filepath.Ext(p) == ".md" {
			for _, m := range icon.FindAllStringSubmatch(s, -1) {
				if _, err := os.Stat(filepath.Join(filepath.Dir(p), m[1])); err != nil {
					t.Errorf("%s names a missing icon: %s", p, m[1])
				}
			}
			s = inCode.ReplaceAllString(s, "") // an icon cannot be shown in code
		}
		if e := emoji.FindString(s); e != "" {
			t.Errorf("%s has the emoji %q; use an icon (docs/icons, ui.Icon)", p, e)
		}
		return nil
	}
	md, err := filepath.Glob("../../*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append(md, "../../docs", "../../internal", "../../skills", "../../cmd") {
		if err := filepath.WalkDir(p, check); err != nil {
			t.Fatal(err)
		}
	}
}
