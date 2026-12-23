package evaluation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/ai/procgroup"
	"learninghub/internal/fsx"
	"learninghub/internal/gosrc"
	"learninghub/internal/schema"
)

const (
	compileOK      = "ok"
	compileFailed  = "failed"
	compileSkipped = "skipped"
	maxVetOutput   = 4 << 10
)

var (
	// Imports outside the standard library cannot resolve with GOPROXY=off: the environment, not the answer.
	externalRe = regexp.MustCompile(`GOPROXY=off|no required module provides package|cannot find module providing package`)
)

// goResult is one run of the go tool in a throwaway module; skip is set when nothing could be judged.
type goResult struct {
	text     string // output of the last command, temp dir stripped, capped at maxVetOutput
	err      error
	at       int // index in cmds of the last command run; -1 = go mod init
	timedOut bool
	skip     string
}

// sandbox is a fresh module under .app/work/compile/<name> with a closed, minimal environment: no proxy,
// no cgo, the local toolchain only, and none of the user's variables (an API key must never reach
// code that runs, T12.4).
type sandbox struct {
	goBin, dir string
	env        []string
}

// openSandbox writes files into a fresh module; done removes it whatever happens and is never nil.
// skip says why nothing could be set up.
func openSandbox(root *fsx.Root, name string, files map[string][]byte) (s sandbox, done func(), skip string) {
	done = func() {}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return s, done, "go not found on PATH"
	}
	rel := path.Join(".app/work/compile", name)
	_ = root.RemoveAll(rel) // a leftover from a crash
	done = func() { _ = root.RemoveAll(rel) }
	// Temp files go to .tmp inside the module: go ignores a go.mod that sits in the temp root itself.
	if err := root.MkdirAll(path.Join(rel, ".tmp"), 0o755); err != nil {
		return s, done, err.Error()
	}
	for n, b := range files {
		if err := root.MkdirAll(path.Dir(path.Join(rel, n)), 0o755); err != nil {
			return s, done, err.Error()
		}
		if err := root.WriteNew(path.Join(rel, n), b, 0o644); err != nil {
			return s, done, err.Error()
		}
	}
	dir := filepath.Join(root.BaseDir(), filepath.FromSlash(rel))
	tmp := filepath.Join(dir, ".tmp")
	// -buildvcs=false: base_dir may be inside a git repository, whose state is no business of an answer (CR-124).
	env := []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod -buildvcs=false", "CGO_ENABLED=0", "GOWORK=off", "GOENV=off", "GOTELEMETRY=off",
		"GOCACHE=" + filepath.Join(root.BaseDir(), ".app", "gocache"), "GOPATH=" + filepath.Join(dir, ".gopath"),
		"HOME=" + dir, "USERPROFILE=" + dir, "TMPDIR=" + tmp, "TMP=" + tmp, "TEMP=" + tmp}
	for _, k := range []string{"PATH", "GOROOT", "SystemRoot", "SYSTEMROOT", "WINDIR", "ComSpec", "PATHEXT"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return sandbox{goBin: goBin, dir: dir, env: env}, done, ""
}

// run starts bin in the module, in a procgroup so the deadline kills the whole tree, and returns its
// stdout+stderr with the module path stripped, capped at maxVetOutput.
func (s sandbox) run(ctx context.Context, bin string, args ...string) (string, error) {
	var out capWriter
	err := s.exec(ctx, &out, bin, args...)
	return s.strip(out.String(), maxVetOutput), err
}

// exec is run with the output going to w.
func (s sandbox) exec(ctx context.Context, w io.Writer, bin string, args ...string) error {
	c := exec.CommandContext(ctx, bin, args...)
	c.Dir, c.Env, c.Stdout, c.Stderr = s.dir, s.env, w, w
	c.WaitDelay = 5 * time.Second
	g, err := procgroup.Start(c)
	if err != nil {
		return err
	}
	defer g.Close()
	return c.Wait()
}

// strip removes the sandbox path from text and caps it at limit bytes.
func (s sandbox) strip(text string, limit int) string {
	text = strings.ReplaceAll(text, s.dir+string(filepath.Separator), "")
	text = strings.ReplaceAll(text, s.dir, ".")
	if len(text) > limit {
		text = text[:limit] + "\n…"
	}
	return text
}

// runGo runs `go mod init answer` then each of cmds in a sandbox until one fails, all within timeout.
func runGo(ctx context.Context, root *fsx.Root, name string, files map[string][]byte, timeout time.Duration, cmds ...[]string) goResult {
	s, done, skip := openSandbox(root, name, files)
	defer done()
	if skip != "" {
		return goResult{skip: skip}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// go mod init writes the local toolchain's go version, so generics and newer syntax type-check.
	text, err := s.run(ctx, s.goBin, "mod", "init", "answer")
	at := -1
	for i, cmd := range cmds {
		if err != nil {
			break
		}
		at = i
		text, err = s.run(ctx, s.goBin, cmd...)
	}
	return goResult{text: strings.TrimSpace(text), err: err, at: at, timedOut: ctx.Err() != nil}
}

// capWriter keeps the first 2*maxVetOutput bytes and drops the rest, so an answer that prints
// forever cannot fill memory before the deadline (only the start is ever shown).
type capWriter struct{ bytes.Buffer }

func (w *capWriter) Write(p []byte) (int, error) {
	if room := 2*maxVetOutput - w.Len(); room > 0 {
		w.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// packageName is the answer's package clause, parsed (a "package x" inside a comment does not count);
// "" for a snippet without one.
func packageName(answer []byte) string {
	f, err := parser.ParseFile(token.NewFileSet(), "answer.go", answer, parser.PackageClauseOnly)
	if err != nil {
		return ""
	}
	return f.Name.Name
}

// judge maps a run to ok / failed / skipped: anything that is the environment's fault (no go, a
// timeout of the tool, an external import) is skipped, so a correct answer is never penalized for it.
func (r goResult) judge(what string, timeout time.Duration) schema.Compile {
	var exit *exec.ExitError
	switch {
	case r.skip != "":
		return schema.Compile{Status: compileSkipped, Output: r.skip}
	case r.timedOut:
		return schema.Compile{Status: compileSkipped, Output: fmt.Sprintf("%s timed out after %s", what, timeout)}
	case r.err == nil:
		return schema.Compile{Status: compileOK}
	case !errors.As(r.err, &exit):
		return schema.Compile{Status: compileSkipped, Output: r.err.Error()}
	case externalRe.MatchString(r.text):
		return schema.Compile{Status: compileSkipped, Output: "imports a module outside the standard library"}
	}
	return schema.Compile{Status: compileFailed, Output: r.text}
}

// CompileCheck compiles a Go answer in a throwaway module under .app/work/compile (T11.4, A13), then
// runs `go vet`: the compile decides ok / failed, vet findings on code that compiles are only a note in
// Output (CR-88). `go list -export` compiles without linking, so a package main of helper funcs without
// func main still passes, and nothing is written outside the module or run: no go test, no go run.
func CompileCheck(ctx context.Context, root *fsx.Root, name string, answer []byte, timeout time.Duration) schema.Compile {
	if packageName(answer) == "" {
		return schema.Compile{Status: compileSkipped, Output: "no package clause (snippet)"}
	}
	r := runGo(ctx, root, name, map[string][]byte{"answer.go": answer}, timeout, []string{"list", "-export", "./..."}, []string{"vet", "./..."})
	if r.at == 1 { // it compiled; a vet finding (or a vet timeout) does not fail it
		c := schema.Compile{Status: compileOK}
		if !r.timedOut {
			c.Output = r.text
		}
		return c
	}
	return r.judge("go build", timeout) // the user-facing name of the step
}

// TestCheck runs the rubric's hidden Go test against the answer with `go test` (T12.4). This is the
// one place the app runs code, only when evaluation.run_tests is on: the generated test is limited to
// gosrc.TestImports, must hold a TestXxx and may carry no //go: or +build line, the answer may only import
// gosrc.AnswerImport and carry no build constraint, and the
// run has a closed environment (runGo), a deadline and a killed process tree. Anything refused is skipped.
func TestCheck(ctx context.Context, root *fsx.Root, name string, answer, goTest []byte, timeout time.Duration) schema.Compile {
	skip := func(why string) schema.Compile { return schema.Compile{Status: compileSkipped, Output: why} }
	pkg := packageName(answer)
	if pkg == "" {
		return skip("no package clause (snippet)")
	}
	fset := token.NewFileSet()
	test, err := parser.ParseFile(fset, "answer_test.go", goTest, parser.ParseComments)
	if err != nil {
		return skip("the generated test does not parse")
	}
	for _, im := range test.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); !slices.Contains(gosrc.TestImports, p) {
			return skip(fmt.Sprintf("the generated test imports %q, which is not allowed", p))
		}
	}
	if gosrc.HasDirective(test) {
		return skip("the generated test carries a compiler directive")
	}
	if !gosrc.HasTest(test) {
		return skip("the generated test has no func TestXxx(t *testing.T)")
	}
	// Only the header is parsed: a syntax error in a body is left to go test, which reports it as a failure.
	f, err := parser.ParseFile(fset, "answer.go", answer, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return skip("the answer's imports do not parse; it is not run")
	}
	if gosrc.BuildConstraint(f) {
		return skip("the answer carries a build constraint; it is not run")
	}
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); !gosrc.AnswerImport(p) {
			return skip(fmt.Sprintf("the answer imports %q; it is not run with that import", p))
		}
	}
	// The test is written for the answer's package, whatever the AI called it.
	from, to := fset.Position(test.Package).Offset, fset.Position(test.Name.End()).Offset
	goTest = slices.Concat(goTest[:from], []byte("package "+pkg), goTest[to:])
	// The tool gets extra time to build; the test binary itself stops at -timeout (an endless loop is the answer's fault).
	files := map[string][]byte{"answer.go": answer, "answer_test.go": goTest}
	r := runGo(ctx, root, name, files, timeout+time.Minute, []string{"test", "-count=1", "-vet=off", "-timeout=" + timeout.String(), "./..."})
	// In package-list mode a passing package prints only its ok line, so the answer cannot forge this marker.
	if r.err == nil && r.skip == "" && !r.timedOut && strings.Contains(r.text, "[no tests to run]") {
		return skip("go test ran no tests")
	}
	return r.judge("go test", timeout+time.Minute)
}
