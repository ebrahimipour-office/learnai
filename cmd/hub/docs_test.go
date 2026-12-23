package main

import (
	"bytes"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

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

// T22.24: the README config block lists exactly the keys of config.example.toml.
func TestReadmeConfigKeysMatchExample(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)## ⚙️ Configuration Reference.*?```toml\n(.*?)```").
		FindSubmatch(bytes.ReplaceAll(readme, []byte("\r\n"), []byte("\n"))) // a Windows checkout has CRLF
	if m == nil {
		t.Fatal("README has no toml block under the configuration reference")
	}
	got, want := strings.Join(tomlKeys(t, string(m[1])), "\n"), strings.Join(tomlKeys(t, string(example)), "\n")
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
