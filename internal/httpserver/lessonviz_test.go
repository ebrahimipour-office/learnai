package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/viz"
)

// T27.2: a block written into lesson.md is drawn on the lesson page; a broken one becomes its text.
func TestLessonPageBlocks(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("## مقدمه\n\nمتن درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if strings.Contains(e.get("/topics/1").Body.String(), "<figure") {
		t.Fatal("a lesson without blocks has a figure")
	}

	spec, err := os.ReadFile("../viz/testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := viz.New(viz.KindDiagram, spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.base, "topics", "01-http", "lesson", "lesson.md")
	write := func(fence string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte("## پیش\n\n"+fence+"\n## پس\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return e.get("/topics/1").Body.String()
	}
	body := write(b.Fence())
	if !regexp.MustCompile(`(?s)پیش</h3>.*<figure class="viz viz-diagram" id="viz-d1">.*<figcaption><bdi dir="rtl">حالت‌های.*<svg .*شرح متنی شکل.*</figure>.*پس</h3>`).MatchString(body) {
		t.Errorf("no picture between the headings:\n%s", body)
	}
	if strings.Contains(body, "lh-diagram") || strings.Contains(body, `style="`) {
		t.Error("the page shows JSON or uses an inline style")
	}
	if n := strings.Count(body, "<li data-show="); n != 5 || !strings.Contains(body, `<ol class="steps"><li data-show="new e1 runnable"><bdi dir="rtl">با دستور go`) ||
		!strings.Contains(body, `<bdi dir="rtl">goroutine از یک`) || !strings.Contains(body, `<p dir="rtl">goroutine پس از`) {
		t.Errorf("%d steps in the page, want 5:\n%s", n, body)
	}
	login, err := os.ReadFile("../viz/testdata/login.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := viz.New(viz.KindSequence, login)
	if err != nil {
		t.Fatal(err)
	}
	if body := write(s.Fence()); !strings.Contains(body, `<figure class="viz viz-sequence" id="viz-s1">`) || strings.Count(body, "<li data-show=") != 9 ||
		!strings.Contains(body, `<li data-show="api 9 browser">`) || !strings.Contains(body, `<g class="edge reply" data-id="9">`) {
		t.Errorf("no sequence with a step for each message:\n%s", body)
	}
	reverse, err := os.ReadFile("../viz/testdata/reverse.json")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := viz.New(viz.KindTrace, reverse)
	if err != nil {
		t.Fatal(err)
	}
	body = write(tr.Fence())
	for _, want := range []string{
		`<figure class="viz viz-trace" id="viz-t1">`,
		`<pre dir="ltr"><code dir="ltr"><span class="line" data-id="1">a := []int{10, 200, 3000}` + "\n</span>", // no number in the text: it would be copied
		`<li data-show="1"><p class="say"><strong>خط ۱:</strong> <bdi dir="rtl">`,
		`<td><code dir="ltr">0</code></td>`,
		`<td class="changed"><code dir="ltr">1</code> <span class="sr-only">(عوض شد)</span></td>`,
		`<td class="marked changed"><code dir="ltr">3000</code>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in the trace:\n%s", want, body)
		}
	}
	if strings.Contains(body, `style="`) || strings.Count(body, "<li data-show=") != len(tr.Trace.Steps) {
		t.Error("an inline style, or not one item for each step")
	}
	const evil = `</code><script>alert(1)</script>`
	evilSpec := strings.NewReplacer(`"i"`, `"`+evil+`"`, `"200"`, `"<img src=x>"`, `"Go"`, `"<script>"`, `a[i], a[j]`, evil).Replace(string(reverse))
	if tr, err = viz.New(viz.KindTrace, []byte(evilSpec)); err != nil {
		t.Fatal(err)
	}
	if body = write(tr.Fence()); strings.Contains(body, "<script>") || strings.Contains(body, "<img src=x") || strings.Count(body, "&lt;script&gt;alert(1)") < 3 || !strings.Contains(body, "&lt;img src=x&gt;") {
		t.Errorf("AI text reached the page as HTML:\n%s", body)
	}
	growth, err := os.ReadFile("../viz/testdata/growth.json")
	if err != nil {
		t.Fatal(err)
	}
	x, err := viz.New(viz.KindExplore, growth)
	if err != nil {
		t.Fatal(err)
	}
	body = write(x.Fence())
	for _, want := range []string{
		`<figure class="viz viz-explore" id="viz-x1">`,
		`<path class="curve k3" d="M64 `,
		`<text class="y" x="58" y="12">۱۰٬۰۰۰</text>`,
		`<li data-name="c" data-min="1" data-max="20" data-n="38" data-at="8">`, `<output dir="ltr">۵</output>`,
		`<li data-name="n" data-min="1" data-max="100" data-n="99" data-at="99">`, `<output dir="ltr">۱۰۰</output>`,
		`data-expr="c*n">۵۰۰</td>`,
		`شرح متنی شکل`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in the chart:\n%s", want, body)
		}
	}
	if strings.Contains(body, `style="`) {
		t.Error("an inline style in the chart")
	}
	if x, err = viz.New(viz.KindExplore, []byte(strings.NewReplacer(`تعداد عضوها`, evil, `تعداد گام"`, evil+`"`, `ضریب ثابت"`, evil+`"`, `جست‌وجوی خطی"`, evil+`"`).Replace(string(growth)))); err != nil {
		t.Fatal(err)
	}
	if body = write(x.Fence()); strings.Contains(body, "<script>") || strings.Count(body, "&lt;script&gt;alert(1)") != 5 {
		t.Errorf("AI text reached the page as HTML:\n%s", body)
	}
	body = write(strings.Replace(b.Fence(), `"show":["new"`, `"show":["nowhere"`, 1))
	if !strings.Contains(body, "<svg") || strings.Contains(body, `class="steps"`) {
		t.Errorf("a bad step must leave the picture without steps:\n%s", body)
	}
	body = write(strings.Replace(b.Fence(), `"to":"dead"`, `"to":"nowhere"`, 1))
	if strings.Contains(body, "<figure") || !strings.Contains(body, b.Text) || !strings.Contains(body, "پس</h3>") {
		t.Errorf("a broken block must become its text:\n%s", body)
	}
}

// T27.5: app.js turns the list of steps into previous, play, next. Playing never starts by itself, and ends on the
// last step, on any other button and when the page is hidden.
func TestStepPlayer(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available on host; skipping node DOM test")
	}
	e := newEnv(t)
	appJS := e.do(httptest.NewRequest(http.MethodGet, "/static/app.js", nil)).Body.String()
	script := `
const assert = require("assert");
function el(props = {}) {
  const cls = new Set(), on = {};
  return { dataset: {}, attrs: {}, children: [], textContent: "", tag: "", scrollLeft: 0, on,
    classList: { contains: (c) => cls.has(c), add: (c) => cls.add(c), toggle: (c, v) => (v ? cls.add(c) : cls.delete(c), v) },
    addEventListener(k, f) { on[k] = f; }, setAttribute(k, v) { this.attrs[k] = String(v); },
    append(...x) { this.children.push(...x); }, before(x) { this.prev = x; },
    querySelector: () => null, querySelectorAll: () => [],
    getBoundingClientRect: () => ({ left: 0, right: 100 }), ...props };
}
function run(shows, marked = -1) {
  const steps = shows.map((s, i) => el({ dataset: { show: s }, textContent: "x".repeat(10), querySelector: (q) => (q === "mark" && i === marked ? {} : null) }));
  const parts = ["a", "e1", "b"].map((id, i) => el({ dataset: { id }, getBoundingClientRect: () => ({ left: 200 * i, right: 200 * i + 100 }) }));
  const stage = el();
  const fig = el({ querySelector: (q) => (q === ".stage" ? stage : null), querySelectorAll: (q) => (q === "[data-id]" ? parts : []) });
  const list = el({ children: steps, closest: () => fig });
  const on = {}, timers = [];
  const article = el();
  const document = { hidden: false, documentElement: { lang: "fa" }, getElementById: (id) => (id === "i18n" ? { textContent: process.argv[2] } : null),
    addEventListener(k, f) { (on[k] ??= []).push(f); }, querySelector: () => null, createElement: () => el(), body: el(),
    querySelectorAll: (q) => (q === "article.md" ? [article] : q === ".viz .steps" ? [list] : []), createTreeWalker: () => ({ nextNode: () => null }) };
  new Function("document", "location", "localStorage", "setTimeout", "clearTimeout", process.argv[1])(
    document, { search: "" }, { getItem: () => null }, (f, ms) => timers.push({ f, ms }), (n) => { if (n) timers[n - 1] = null; });
  const [prev, play, next, count] = list.prev.children;
  const lit = () => parts.filter((p) => p.classList.contains("on")).map((p) => p.dataset.id).join(" ");
  const now = () => steps.map((s, i) => (s.classList.contains("now") ? i : "")).join("");
  const live = () => timers.filter(Boolean);
  const tick = () => { const i = timers.findIndex(Boolean), x = timers[i]; timers[i] = null; x.f(); return x.ms; };
  return { list, stage, prev, play, next, count, lit, now, live, tick, document, hide() { document.hidden = true; for (const f of on.visibilitychange) f(); } };
}
let p = run(["a e1", "b", "e1 b"]);
assert.deepStrictEqual([p.now(), p.lit(), p.count.textContent, p.live().length], ["0", "a e1", "گام ۱ از ۳", 0]);
assert.strictEqual(p.list.attrs["aria-live"], "polite");
assert.strictEqual(p.stage.scrollLeft, 100); // a and e1 span 0-300, the frame 0-100
assert.deepStrictEqual([p.prev.type, p.prev.attrs["aria-disabled"], p.next.attrs["aria-disabled"]], ["button", "true", "false"]);
p.prev.on.click();
assert.strictEqual(p.now(), "0");
p.next.on.click(); p.next.on.click(); p.next.on.click();
assert.deepStrictEqual([p.now(), p.lit(), p.next.attrs["aria-disabled"]], ["2", "e1 b", "true"]);
p.play.on.click(); // from the last step: again from the first
assert.deepStrictEqual([p.now(), p.play.textContent, p.live().length], ["0", "توقف", 1]);
assert.strictEqual(p.tick(), 2100);
p.tick();
assert.deepStrictEqual([p.now(), p.play.textContent, p.live().length], ["2", "پخش", 0]);
for (const end of ["play", "prev", "next"]) {
  p = run(["a", "b", "e1"]);
  p.play.on.click();
  p[end].on.click();
  assert.deepStrictEqual([p.play.textContent, p.live().length], ["پخش", 0], end);
}
p = run(["a", "b", "e1"]);
p.play.on.click();
p.hide();
assert.deepStrictEqual([p.now(), p.play.textContent, p.live().length], ["0", "پخش", 0]);
assert.strictEqual(run(["a", "b", "e1"], 1).now(), "1"); // a search opens its own step
assert.strictEqual(run(["a"]).play.hidden, true);
`
	if out, err := exec.Command(nodePath, "-e", script, appJS, faCatalogJSON(t)).CombinedOutput(); err != nil {
		t.Fatalf("node step player test failed (%v): %s", err, out)
	}
}
