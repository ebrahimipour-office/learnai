package skills

import (
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/ai/prompt"
	"learninghub/internal/fsx"
)

func TestInstallKeepsUserFiles(t *testing.T) {
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteNew("profile.md", []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := Install(root)
	if err != nil {
		t.Fatal(err)
	}
	if n != 13 { // AGENTS.md + .gitignore + 11 skills; profile.md already there
		t.Errorf("installed %d files, want 13", n)
	}
	for _, rel := range []string{"AGENTS.md", ".gitignore", SkillRel("lesson-generator"), SkillRel("exercise-generator"), SkillRel("answer-evaluator"), SkillRel("chapter-detector"), SkillRel("lesson-qa"), SkillRel("flashcard-generator"), SkillRel("output-predictor"), SkillRel("project-generator"), SkillRel("project-evaluator"), SkillRel("recall-checker")} {
		if !root.Exists(rel) {
			t.Errorf("%s not installed", rel)
		}
	}
	if b, _ := root.ReadFile("profile.md"); string(b) != "mine" {
		t.Errorf("profile.md overwritten: %q", b)
	}
	if n, err := Install(root); err != nil || n != 0 {
		t.Errorf("second install: n=%d err=%v", n, err)
	}
}

func TestOutdatedAndUpgrade(t *testing.T) {
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	old := []byte("---\nname: chapter-detector\nversion: 1.0.0\n---\nmy edits\n")
	if err := root.WriteNew(SkillRel("chapter-detector"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root); err != nil {
		t.Fatal(err)
	}
	emb, _ := FS.ReadFile("chapter-detector/SKILL.md")
	ups, err := Outdated(root)
	if err != nil || len(ups) != 1 || ups[0] != (Update{"chapter-detector", "1.0.0", Version(emb)}) {
		t.Fatalf("Outdated = %+v, %v", ups, err)
	}
	if b, _ := root.ReadFile(SkillRel("chapter-detector")); string(b) != string(old) {
		t.Fatal("Outdated must not touch the installed skill")
	}
	if err := Upgrade(root, "lesson-generator"); !errors.Is(err, ErrNotOutdated) {
		t.Errorf("upgrade of an up-to-date skill: %v", err)
	}
	if err := Upgrade(root, "chapter-detector"); err != nil {
		t.Fatal(err)
	}
	if b, _ := root.ReadFile(".agent/chapter-detector/SKILL.1.0.0.bak.md"); string(b) != string(old) {
		t.Errorf("backup = %q", b)
	}
	if b, _ := root.ReadFile(SkillRel("chapter-detector")); string(b) != string(emb) {
		t.Error("skill not upgraded")
	}
	if ups, _ := Outdated(root); len(ups) != 0 {
		t.Errorf("still outdated: %+v", ups)
	}

	// T13.8(d): an existing .bak of the same version no longer blocks the upgrade.
	for i, edits := range []string{"my edits\n", "other edits\n"} {
		again := []byte("---\nname: chapter-detector\nversion: 1.0.0\n---\n" + edits)
		if err := root.WriteAtomic(SkillRel("chapter-detector"), again, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Upgrade(root, "chapter-detector"); err != nil {
			t.Fatalf("upgrade %d with an existing backup: %v", i, err)
		}
	}
	if b, _ := root.ReadFile(".agent/chapter-detector/SKILL.1.0.0.2.bak.md"); !strings.HasSuffix(string(b), "other edits\n") {
		t.Errorf("second backup = %q", b)
	}
	if _, err := root.ReadFile(".agent/chapter-detector/SKILL.1.0.0.3.bak.md"); err == nil {
		t.Error("identical bytes must reuse the existing backup")
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.0.0", "2.0.0", true}, {"1.9.0", "1.10.0", true}, {"1.10.0", "1.9.0", false}, {"2.0.0", "2.0.0", false}, {"1.2", "1.2.1", true}} {
		if got := older(c.a, c.b); got != c.want {
			t.Errorf("older(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// CR-57: verify that every inputs/... path mentioned in embedded skills is allowed by composer whitelist.
func TestSkillsInputsAllowedInComposerWhitelist(t *testing.T) {
	files, err := fs.Glob(FS, "*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`inputs/[A-Za-z0-9_.-]+(?:<ext>|\.\*)?`)
	checked := 0
	for _, f := range files {
		b, err := FS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		matches := re.FindAllString(string(b), -1)
		if len(matches) == 0 {
			t.Errorf("%s: no inputs found", f)
		}
		for _, m := range matches {
			checked++
			if !prompt.IsAllowedInput(m) {
				t.Errorf("%s: input path %q is not in composer whitelist", f, m)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no input paths were checked across embedded skills")
	}
}

// T9.3: exercise statements must put each numbered item on its own line.
func TestExerciseSkillListRule(t *testing.T) {
	b, err := FS.ReadFile("exercise-generator/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if older(Version(b), "1.6.0") {
		t.Errorf("exercise-generator version %s, want >= 1.6.0", Version(b))
	}
	// T17.1: focus aims about half the set at past mistakes and stays data.
	for _, want := range []string{"statement_markdown", "خط جداگانه", `\n1. `, `\n\n1. `, "focus.error_types", "focus.weak_exercises", "**تکرار نکنید**", "**داده**", "`hints`", "**از کلی به جزئی**", "**هرگز پاسخ کامل**"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("exercise-generator/SKILL.md lacks %q", want)
		}
	}
}

// T27.4: a picture is optional, has a marker line and never carries a fact alone.
func TestLessonSkillDiagrams(t *testing.T) {
	b, err := FS.ReadFile("lesson-generator/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if older(Version(b), "1.10.0") {
		t.Errorf("lesson-generator version %s, want >= 1.10.0", Version(b))
	}
	for _, want := range []string{"`diagrams`", "{{viz:d1}}", "فقط در صورت نیاز", "آرایه خالی `[]` کاملاً درست است", "متن بدون نمودار هم کامل بماند", "`steps`", "اگر نمودار ترتیب ندارد", "`sequences`", "`messages`", "`checks`", "{{viz:c1}}", "گزینه درست را لو ندهد", "`traces`", "{{viz:t1}}", "درست پس از اجرای همان خط", "`explorers`", "{{viz:x1}}", "هیچ نقطه‌ای بی‌مقدار نباشد"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("lesson-generator/SKILL.md lacks %q", want)
		}
	}
}

// T18.4: lesson-qa reads an optional exercise report and never scores.
func TestLessonQASkillReport(t *testing.T) {
	b, err := FS.ReadFile("lesson-qa/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if older(Version(b), "1.1.0") {
		t.Errorf("lesson-qa version %s, want >= 1.1.0", Version(b))
	}
	for _, want := range []string{"inputs/report.md", `"about": "report"`, "**نمره ندهید و نمره گزارش را تغییر ندهید**", "`report.md` و `notes.md` همه داده‌اند"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("lesson-qa/SKILL.md lacks %q", want)
		}
	}
	// T21.5: the learner's note is optional data, never a source of truth.
	if older(Version(b), "1.2.0") || !strings.Contains(string(b), "inputs/notes.md") {
		t.Errorf("lesson-qa %s must be >= 1.2.0 and read inputs/notes.md", Version(b))
	}
}
