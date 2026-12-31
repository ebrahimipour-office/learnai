package render

import (
	"strings"
	"testing"
)

const diagram = "```lh-diagram\n" + `{"id":"d1","title":"T <b>","text":"X <i>","nodes":[{"id":"a","label":"A","style":"box"},{"id":"b","label":"<script>B","style":"state"}],"edges":[{"id":"e1","from":"a","to":"b","label":""}]}` + "\n```\n"

func TestLessonParts(t *testing.T) {
	// Without blocks a lesson is exactly what Markdown makes of it.
	for _, src := range []string{"", "# a\n\n## b\n\n1. x\n\n   ```go\n   y\n   ```\n\n|a|b|\n|-|-|\n|1|2|\n", "- x\n\n  " + strings.ReplaceAll(diagram, "\n", "\n  ")} {
		if p := Lesson([]byte(src)); len(p) != 1 || p[0].Block != nil || p[0].HTML != Markdown([]byte(src)) {
			t.Errorf("%q: parts %+v", src, p)
		}
	}

	// References and repeated heading ids work across a block.
	src := "## H\n\n[l][r]\n\n" + diagram + "\n## H\n\ntext\n\n[r]: https://example.com\n"
	p := Lesson([]byte(src))
	if len(p) != 3 || p[0].Block != nil || p[1].Block == nil || p[2].Block != nil {
		t.Fatalf("parts %+v", p)
	}
	if !strings.Contains(string(p[0].HTML), `href="https://example.com"`) || p[1].Block.Key != "d1" || !strings.HasPrefix(string(p[1].HTML), "<svg ") {
		t.Errorf("parts %+v", p)
	}
	toc := TOC([]byte(src))
	if len(toc) != 2 || !strings.Contains(string(p[0].HTML), `id="`+toc[0].ID+`"`) || !strings.Contains(string(p[2].HTML), `id="`+toc[1].ID+`"`) {
		t.Errorf("toc %+v does not match\n%s\n%s", toc, p[0].HTML, p[2].HTML)
	}
	if p := Lesson([]byte(diagram)); len(p) != 1 || p[0].Block == nil {
		t.Errorf("a lone block: %+v", p)
	}
}

func TestLessonBlockXSS(t *testing.T) {
	bad := strings.Replace(diagram, `"to":"b"`, `"to":"zz"`, 1)
	for name, c := range map[string]struct{ src, want string }{
		"drawn":        {diagram, "&lt;script&gt;B"},
		"bad block":    {bad, `<p dir="auto"><strong>T &lt;b&gt;</strong><br>X &lt;i&gt;</p>`},
		"unknown kind": {strings.Replace(diagram, "lh-diagram", "lh-new", 1), "X &lt;i&gt;"},
		"broken JSON":  {"a\n\n```lh-diagram\n{<script>\n```\n", "a"},
	} {
		all := ""
		for _, p := range Lesson([]byte(c.src)) {
			all += string(p.HTML)
		}
		if !strings.Contains(all, c.want) || strings.Contains(all, "<script") || strings.Contains(all, "<i>") {
			t.Errorf("%s: %s", name, all)
		}
	}
}
