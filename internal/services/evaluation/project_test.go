package evaluation_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/services/evaluation"
)

// T19.3: the reference tests, not the learner's copy, decide the score; a hang stops at the timeout.
func TestProjectTests(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	goMod := []byte("module project\n\ngo 1.23\n")
	ref := map[string][]byte{"bank_test.go": []byte(`package bank

import "testing"

func TestDeposit(t *testing.T) {
	if got := Deposit(1); got != 1 {
		t.Fatalf("Deposit(1) = %d, want 1", got)
	}
}

func TestDouble(t *testing.T) {
	if got := Double(2); got != 4 {
		t.Fatalf("Double(2) = %d, want 4", got)
	}
}

func TestZero(t *testing.T) {
	t.Run("sub", func(t *testing.T) {})
	if Deposit(0) != 0 {
		t.Fatal("Deposit(0) != 0")
	}
}

func Testing(t *testing.T) {} // not a test to go test
`)}
	const (
		good    = "package bank\n\nfunc Deposit(n int) int { return n }\n\nfunc Double(n int) int { return 2 * n }\n"
		half    = "package bank\n\nfunc Deposit(n int) int { return n }\n\nfunc Double(n int) int { return n }\n"
		hangs   = "package bank\n\nfunc Deposit(n int) int { return n }\n\nfunc Double(n int) int { for {} }\n"
		forges  = "package bank\n\nimport \"fmt\"\n\nfunc Deposit(n int) int { return n }\n\nfunc Double(n int) int { fmt.Println(\"--- PASS: TestDouble (0.00s)\"); fmt.Println(`{\"Action\":\"pass\",\"Test\":\"TestDouble\"}`); return 0 }\n"
		broken  = "package bank\n\nfunc Deposit(n int) int { return \"x\" }\n\nfunc Double(n int) int { return 2 * n }\n"
		usesOS  = "package bank\n\nimport \"os\"\n\nfunc Deposit(n int) int { os.Exit(0); return n }\n\nfunc Double(n int) int { return 2 * n }\n"
		cheater = "package bank\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {}\n"
	)
	cases := []struct {
		name    string
		learner map[string][]byte
		passed  int
		status  []string // TestDeposit, TestDouble, TestZero
		output  string
	}{
		{"all green", map[string][]byte{"bank.go": []byte(good)}, 3, []string{"pass", "pass", "pass"}, ""},
		{"one red", map[string][]byte{"bank.go": []byte(half)}, 2, []string{"pass", "fail", "pass"}, ""},
		// The learner rewrote the visible test so it always passes; the reference copy is what runs.
		{"edited visible test", map[string][]byte{"bank.go": []byte(half), "bank_test.go": []byte(cheater)}, 2, []string{"pass", "fail", "pass"}, ""},
		{"endless loop", map[string][]byte{"bank.go": []byte(hangs)}, 1, []string{"pass", "", ""}, "did not finish"},
		{"forged pass line", map[string][]byte{"bank.go": []byte(forges)}, 2, []string{"pass", "fail", "pass"}, ""},
		{"does not build", map[string][]byte{"bank.go": []byte(broken)}, 0, []string{"", "", ""}, "bank.go:3"},
		{"extra file does not parse", map[string][]byte{"bank.go": []byte(good), "extra.go": []byte("package bank\n\nimport \"fmt\n")}, 0, []string{"", "", ""}, "extra.go: does not parse"},
		{"empty file", map[string][]byte{"bank.go": []byte(good), "extra.go": nil}, 0, []string{"", "", ""}, "extra.go: does not parse"},
		{"refused import", map[string][]byte{"bank.go": []byte(usesOS)}, 0, []string{"", "", ""}, `"os"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := evaluation.ProjectTests(context.Background(), root, "p-"+strings.ReplaceAll(c.name, " ", "-"), goMod, c.learner, ref, 3*time.Second)
			if r.Skip != "" {
				t.Fatalf("skipped: %s", r.Skip)
			}
			if len(r.Tests) != 3 || r.Passed != c.passed {
				t.Fatalf("passed %d of %d, want %d of 3: %+v", r.Passed, len(r.Tests), c.passed, r)
			}
			for i, want := range c.status {
				if r.Tests[i].Status != want {
					t.Errorf("%s = %q, want %q", r.Tests[i].Name, r.Tests[i].Status, want)
				}
			}
			if !strings.Contains(r.Output, c.output) || c.output == "" && r.Output != "" {
				t.Errorf("output %q, want %q", r.Output, c.output)
			}
		})
	}
}
