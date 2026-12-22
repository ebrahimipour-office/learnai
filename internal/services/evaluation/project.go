package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/gosrc"
)

// Test statuses in ProjectRun; "" is a test that never reported (the run stopped first).
const (
	TestPass = "pass"
	TestFail = "fail"
	TestSkip = "skip"
)

// TestResult is one top-level TestXxx of the reference tests.
type TestResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Output string `json:"output,omitempty"` // what the test printed, capped
}

// ProjectRun is what go test said about a chapter project (T19.3, TDD §16.7).
type ProjectRun struct {
	Tests  []TestResult // every reference test, in file order; len is the total
	Passed int
	Skip   string // the tests could not run at all (no toolchain): the score is the AI's alone
	Output string // why tests did not pass: a refused file, the build error or a timeout
}

// ProjectTests runs the reference tests against the learner's code in a closed sandbox (the env,
// deadline and process-tree kill of runGo). learner holds the learner's .go files by project path:
// their own *_test.go files are never run, the reference tests take their place, so editing the
// visible tests changes nothing. Each learner file may only import gosrc.AnswerImport (or the
// project's own packages) and carry no directive; a refused file fails every test, it is not skipped.
// The test binary stops at timeout; tests that never reported count as not passed.
func ProjectTests(ctx context.Context, root *fsx.Root, name string, goMod []byte, learner, tests map[string][]byte, timeout time.Duration) ProjectRun {
	var r ProjectRun
	fset := token.NewFileSet()
	for _, p := range slices.Sorted(maps.Keys(tests)) {
		f, err := parser.ParseFile(fset, p, tests[p], 0)
		if err != nil {
			return ProjectRun{Skip: "a reference test does not parse"}
		}
		for _, n := range gosrc.TestNames(f) {
			r.Tests = append(r.Tests, TestResult{Name: n})
		}
	}
	files := map[string][]byte{"go.mod": goMod}
	for _, p := range slices.Sorted(maps.Keys(learner)) {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, learner[p], parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			// Its imports could not be checked, so go test must not see it; leaving it out would hide the broken build (CR-119).
			r.Output = fmt.Sprintf("%s: does not parse: %v", p, err)
			return r
		}
		if gosrc.HasDirective(f) {
			r.Output = p + ": carries a compiler directive or build constraint; the tests are not run"
			return r
		}
		for _, im := range f.Imports {
			if s, _ := strconv.Unquote(im.Path.Value); !gosrc.AnswerImport(s) && !strings.HasPrefix(s, "project/") {
				r.Output = fmt.Sprintf("%s: imports %q, which is not allowed; the tests are not run", p, s)
				return r
			}
		}
		files[p] = learner[p]
	}
	for p, b := range tests {
		files[p] = b
	}

	s, done, skip := openSandbox(root, name, files)
	defer done()
	if skip != "" {
		return ProjectRun{Tests: r.Tests, Skip: skip}
	}
	// The tool gets an extra minute to build; the test binary itself stops at -timeout.
	tctx, cancel := context.WithTimeout(ctx, timeout+time.Minute)
	defer cancel()
	ev := testEvents{want: map[string]*TestResult{}}
	for i := range r.Tests {
		ev.want[r.Tests[i].Name] = &r.Tests[i]
	}
	err := s.exec(tctx, &ev, s.goBin, "test", "-json", "-count=1", "-vet=off", "-timeout="+timeout.String(), "./...")
	ev.Write([]byte("\n")) // flush a last line without a newline
	for _, t := range r.Tests {
		if t.Status == TestPass {
			r.Passed++
		}
	}
	switch {
	case tctx.Err() != nil:
		r.Output = fmt.Sprintf("go test did not finish within %s", timeout+time.Minute)
	case ev.panicked:
		r.Output = fmt.Sprintf("the tests did not finish within %s", timeout)
	case ev.build.Len() > 0:
		r.Output = s.strip(ev.build.String(), maxVetOutput)
	case err != nil && r.Passed == 0 && ev.events == 0:
		r.Output = s.strip(ev.other.String(), maxVetOutput) // go itself failed: a broken go.mod, say
	}
	for i := range r.Tests {
		r.Tests[i].Output = s.strip(r.Tests[i].Output, maxTestOutput)
	}
	return r
}

const (
	maxTestOutput = 2 << 10
	maxEventLine  = 1 << 20 // longer is the learner's own output, never an event worth reading
)

// testEvents reads go test -json line by line and keeps each wanted test's final action and the
// start of its output. test2json frames the binary's output, so a learner printing "--- PASS" cannot forge one.
type testEvents struct {
	want         map[string]*TestResult
	line         []byte
	build, other capWriter
	events       int
	panicked     bool
}

func (w *testEvents) Write(p []byte) (int, error) {
	w.line = append(w.line, p...)
	for {
		i := bytes.IndexByte(w.line, '\n')
		if i < 0 {
			break
		}
		w.event(w.line[:i])
		w.line = w.line[i+1:]
	}
	if len(w.line) > maxEventLine {
		w.line = w.line[:0]
	}
	return len(p), nil
}

func (w *testEvents) event(line []byte) {
	var e struct{ Action, Test, Output string }
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	if json.Unmarshal(line, &e) != nil {
		w.other.Write(append(line, '\n')) // go's own messages, outside test2json
		return
	}
	w.events++
	if e.Action == "build-output" {
		w.build.WriteString(e.Output)
		return
	}
	if e.Action == "output" && strings.HasPrefix(e.Output, "panic: test timed out") {
		w.panicked = true
	}
	t := w.want[e.Test]
	if t == nil { // a subtest, another package's test or a package line
		return
	}
	switch e.Action {
	case TestPass, TestFail, TestSkip:
		t.Status = e.Action
	case "output":
		if len(t.Output) < maxTestOutput {
			t.Output += e.Output
		}
	}
}
