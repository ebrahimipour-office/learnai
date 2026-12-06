package evaluation

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/gosrc"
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
// gosrc.AnswerImport packages and no //go:, //line or build-constraint comment are accepted; the
// build gets an extra minute (a cold cache) and all runs share timeout.
func RunProgram(ctx context.Context, root *fsx.Root, name string, src []byte, runs int, timeout time.Duration) Run {
	reject := func(why string) Run { return Run{Kind: RunRejected, Output: why} }
	fset := token.NewFileSet()
	f, perr := parser.ParseFile(fset, "main.go", src, parser.ParseComments)
	// A syntax error is left to go build, which reports it as the compiler would and builds nothing.
	if perr == nil {
		if f.Name.Name != "main" {
			return reject("not package main")
		}
		if gosrc.HasDirective(f) {
			return reject("the program carries a compiler directive")
		}
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); !gosrc.AnswerImport(p) {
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
	if perr == nil && exitRaces(ctx, root, name, fset, f, src, timeout, first) {
		first.Kind = RunNondeterministic
	}
	return first
}

// exitDelay is how long the probe of exitRaces holds main open; a goroutine printing within it races main's exit.
const exitDelay = time.Second

// tracePC is the +0x… offset in a panic trace, which the inserted defer shifts.
var tracePC = regexp.MustCompile(`\+0x[0-9a-f]+`)

// exitRaces reports whether a program with a go statement prints something else when main's return
// is held back by exitDelay: a goroutine racing main's exit rarely shows in a few plain runs (CR-65).
// The probe is the same main.go with `defer hubExitDelay();` added after main's brace (lines kept); a
// probe that does not build or run in time proves nothing, so it reports false.
func exitRaces(ctx context.Context, root *fsx.Root, name string, fset *token.FileSet, f *ast.File, src []byte, timeout time.Duration, first Run) bool {
	hasGo, brace := false, -1
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			hasGo = true
		case *ast.FuncDecl:
			if n.Name.Name == "main" && n.Recv == nil && n.Body != nil {
				brace = fset.Position(n.Body.Lbrace).Offset
			}
		}
		return true
	})
	if !hasGo || brace < 0 {
		return false
	}
	probe := append(append(append([]byte{}, src[:brace+1]...), "defer hubExitDelay();"...), src[brace+1:]...)
	s, done, skip := openSandbox(root, name+"-exit", map[string][]byte{
		"main.go":          probe,
		"zz_exit_delay.go": fmt.Appendf(nil, "package main\n\nimport \"time\"\n\nfunc hubExitDelay() { time.Sleep(%d) }\n", exitDelay),
	})
	defer done()
	if skip != "" {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, timeout+exitDelay+time.Minute)
	defer cancel()
	bin := filepath.Join(s.dir, "prog")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if _, err := s.run(pctx, s.goBin, "mod", "init", "answer"); err != nil {
		return false
	}
	if _, err := s.run(pctx, s.goBin, "build", "-trimpath", "-o", bin, "."); err != nil {
		return false
	}
	out, err := s.run(pctx, bin)
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil || pctx.Err() != nil {
		return false
	}
	return code != first.ExitCode || tracePC.ReplaceAllString(out, "") != tracePC.ReplaceAllString(first.Output, "")
}
