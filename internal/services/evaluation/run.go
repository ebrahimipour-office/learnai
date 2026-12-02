package evaluation

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/fsx"
)

// Kinds of Run (T16.1).
const (
	RunOutput           = "output"           // every run printed the same thing and exited the same way
	RunNondeterministic = "nondeterministic" // at least two runs differed
	RunCompileError     = "compile_error"    // go build failed; Output is the compiler's message
	RunRejected         = "rejected"         // not run: a refused import or directive, or no toolchain
	RunTimeout          = "timeout"          // the build or the runs did not finish in time
)

// Run is what a whole program did when the app built and ran it.
type Run struct {
	Kind     string
	Output   string // the first run's stdout+stderr, the compiler error, or why it was rejected or timed out
	ExitCode int    // of the first run (a panic exits 2)
}

// RunProgram builds a package main once and runs the binary `runs` times in the closed sandbox of
// runGo, so the answer key of a drill comes from a real run, not from the AI (T16.1). Only
// allowedAnswerImport packages and no //go:, //line or build-constraint comment are accepted; the
// build gets an extra minute (a cold cache) and all runs share timeout.
func RunProgram(ctx context.Context, root *fsx.Root, name string, src []byte, runs int, timeout time.Duration) Run {
	reject := func(why string) Run { return Run{Kind: RunRejected, Output: why} }
	f, perr := parser.ParseFile(token.NewFileSet(), "main.go", src, parser.ParseComments)
	// A syntax error is left to go build, which reports it as the compiler would and builds nothing.
	if perr == nil {
		if f.Name.Name != "main" {
			return reject("not package main")
		}
		if hasDirective(f) {
			return reject("the program carries a compiler directive")
		}
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); !allowedAnswerImport(p) {
				return reject(fmt.Sprintf("the program imports %q, which is not allowed", p))
			}
		}
	}
	s, done, skip := openSandbox(root, name, map[string][]byte{"main.go": src})
	defer done()
	if skip != "" {
		return reject(skip)
	}
	bctx, cancel := context.WithTimeout(ctx, timeout+time.Minute)
	defer cancel()
	bin := filepath.Join(s.dir, "prog")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if _, err := s.run(bctx, s.goBin, "mod", "init", "answer"); err != nil {
		return reject("go mod init: " + err.Error())
	}
	// -trimpath: a panic's stack shows answer/main.go, not the sandbox path.
	text, err := s.run(bctx, s.goBin, "build", "-trimpath", "-o", bin, ".")
	var exit *exec.ExitError
	switch {
	case bctx.Err() != nil:
		return Run{Kind: RunTimeout, Output: fmt.Sprintf("go build did not finish within %s", timeout+time.Minute)}
	case errors.As(err, &exit):
		return Run{Kind: RunCompileError, Output: strings.TrimSpace(strings.TrimPrefix(text, "# answer\n"))}
	case err != nil:
		return reject(err.Error())
	case perr != nil:
		return reject("the program does not parse, yet it built") // the checks above never ran
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var first Run
	for i := range max(runs, 1) {
		out, err := s.run(rctx, bin)
		if rctx.Err() != nil {
			return Run{Kind: RunTimeout, Output: fmt.Sprintf("the program did not finish within %s", timeout)}
		}
		// shortcut: output is compared as capped (4 KiB), so runs differing only past that count as equal; fine for drills a learner can predict.
		r := Run{Kind: RunOutput, Output: out}
		if errors.As(err, &exit) {
			r.ExitCode = exit.ExitCode()
		} else if err != nil {
			return reject(err.Error())
		}
		if i == 0 {
			first = r
		} else if r != first {
			first.Kind = RunNondeterministic
			return first
		}
	}
	return first
}
