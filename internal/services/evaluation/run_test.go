package evaluation_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/services/evaluation"
)

// T16.1: a drill's answer key comes from really building and running the program.
func TestRunProgram(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const timeout = 3 * time.Second
	cases := []struct {
		name, src, kind, out string
		exit                 int
	}{
		{"output", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n\tfmt.Println(1 + 2)\n}\n", evaluation.RunOutput, "hello\n3\n", 0},
		{"panic", "package main\n\nfunc main() {\n\tpanic(\"boom\")\n}\n", evaluation.RunOutput, "panic: boom", 2},
		{"type error", "package main\n\nfunc main() {\n\tvar x int = \"s\"\n\t_ = x\n}\n", evaluation.RunCompileError, "main.go:4", 0},
		{"syntax error", "package main\n\nfunc main() {\n", evaluation.RunCompileError, "main.go", 0},
		{"imports os", "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.Exit(3)\n}\n", evaluation.RunRejected, `"os"`, 0},
		// CR-89: text/template can read files (ParseFiles); text/tabwriter is still allowed.
		{"imports template", "package main\n\nimport \"text/template\"\n\nfunc main() { _, _ = template.ParseFiles(\"/etc/hostname\") }\n", evaluation.RunRejected, `"text/template"`, 0},
		{"tabwriter", "package main\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n\t\"text/tabwriter\"\n)\n\nfunc main() {\n\tvar b strings.Builder\n\tw := tabwriter.NewWriter(&b, 0, 4, 1, ' ', 0)\n\tfmt.Fprintln(w, \"a\\tb\")\n\tw.Flush()\n\tfmt.Print(b.String())\n}\n", evaluation.RunOutput, "a b\n", 0},
		{"directive", "package main\n\n//go:noinline\nfunc f() {}\n\nfunc main() { f() }\n", evaluation.RunRejected, "directive", 0},
		{"build constraint", "//go:build ignore\n\npackage main\n\nfunc main() {}\n", evaluation.RunRejected, "directive", 0},
		{"not main", "package lib\n\nfunc F() {}\n", evaluation.RunRejected, "package main", 0},
		{"endless loop", "package main\n\nfunc main() {\n\tfor {\n\t}\n}\n", evaluation.RunTimeout, "did not finish", 0},
		// A program that prints a flood and exits is capped in memory and in the result.
		{"flood", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfor i := 0; i < 200000; i++ {\n\t\tfmt.Println(\"spam spam spam spam\")\n\t}\n}\n", evaluation.RunOutput, "spam", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			got := evaluation.RunProgram(context.Background(), root, "drill-"+strings.ReplaceAll(c.name, " ", "_"), []byte(c.src), 5, timeout)
			if got.Kind != c.kind || !strings.Contains(got.Output, c.out) || got.ExitCode != c.exit {
				t.Fatalf("got %+v, want %s exit %d containing %q", got, c.kind, c.exit, c.out)
			}
			if strings.Contains(got.Output, root.BaseDir()) {
				t.Errorf("output leaks the temp dir: %q", got.Output)
			}
			if len(got.Output) > 4<<10+8 {
				t.Errorf("output not capped: %d bytes", len(got.Output))
			}
			// The endless loop is killed at the deadline, not left running (WaitDelay is 5s at worst).
			if took := time.Since(start); took > timeout+time.Minute+10*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
	// Unsynchronised goroutines: retried, since any single round of runs could happen to agree.
	racy := "package main\n\nimport (\n\t\"fmt\"\n\t\"sync\"\n)\n\nfunc main() {\n\tvar wg sync.WaitGroup\n\tfor i := range 50 {\n\t\twg.Add(1)\n\t\tgo func() {\n\t\t\tdefer wg.Done()\n\t\t\tfmt.Print(i, \" \")\n\t\t}()\n\t}\n\twg.Wait()\n}\n"
	kind := ""
	for range 3 {
		if kind = evaluation.RunProgram(context.Background(), root, "drill-racy", []byte(racy), 10, timeout).Kind; kind == evaluation.RunNondeterministic {
			break
		}
	}
	if kind != evaluation.RunNondeterministic {
		t.Errorf("racy program: got %s, want %s", kind, evaluation.RunNondeterministic)
	}
	// CR-65: goroutines nobody waits for race main's exit; plain runs nearly always agree, the probe does not.
	noWait := "package main\n\nimport \"fmt\"\n\nfunc send(u string) { fmt.Println(\"sent to\", u) }\n\nfunc main() {\n\tfor _, u := range []string{\"a\", \"b\"} {\n\t\tgo send(u)\n\t}\n\tfmt.Println(\"handler returned\")\n}\n"
	for i := range 3 {
		if got := evaluation.RunProgram(context.Background(), root, "drill-nowait", []byte(noWait), 5, timeout); got.Kind == evaluation.RunOutput {
			t.Fatalf("round %d: unawaited goroutines keyed as fixed output: %+v", i, got)
		}
	}
	// A go statement whose goroutines are all awaited keeps a fixed output: the probe changes nothing.
	joined := "package main\n\nimport (\n\t\"fmt\"\n\t\"sync\"\n)\n\nfunc main() {\n\tvar wg sync.WaitGroup\n\twg.Add(1)\n\tgo func() { defer wg.Done(); fmt.Println(\"done\") }()\n\twg.Wait()\n\tfmt.Println(\"end\")\n}\n"
	if got := evaluation.RunProgram(context.Background(), root, "drill-joined", []byte(joined), 5, timeout); got.Kind != evaluation.RunOutput || got.Output != "done\nend\n" {
		t.Errorf("joined goroutine: got %+v, want output", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(root.BaseDir(), ".app", "work", "compile")); len(entries) != 0 {
		t.Errorf("temp modules left behind: %v", entries)
	}
}

// CR-124: base_dir may sit inside a git repository (a versioned home folder). go build must not ask git
// about it: a git failure there was reported as a compile error of a correct program.
func TestRunProgramInsideBrokenRepo(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, ".git"), 0o755); err != nil { // no HEAD: every git command exits 128
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	src := "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"ok\") }\n"
	got := evaluation.RunProgram(context.Background(), root, "drill-vcs", []byte(src), 1, 3*time.Second)
	if got.Kind != evaluation.RunOutput || got.Output != "ok\n" {
		t.Fatalf("got %+v, want output ok", got)
	}
}
