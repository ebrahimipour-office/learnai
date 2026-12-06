// Package antigravity runs an AI CLI headless with JSON-lines output (TDD §6.2): agy, and
// with Kind set, Claude Code or Codex (dialects.go). Logging, kill and error mapping are shared.
package antigravity

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/procgroup"
	"learninghub/internal/fsx"
)

type Config struct {
	Kind    string // KindAgy (default), KindClaude or KindCodex
	Binary  string
	Model   string
	Effort  string
	Sandbox bool
	// SkipPermissions adds --dangerously-skip-permissions (agy only; needs Sandbox).
	SkipPermissions bool
	ExtraArgs       []string
	// Logs is the base-dir root; job logs go to .app/logs/jobs/<id>/. nil disables logging.
	Logs *fsx.Root
	// KillGrace is how long past Request.Timeout we wait for agy's own --print-timeout
	// before killing it. 0 means 30s.
	KillGrace time.Duration
	Patterns  []Pattern // nil means DefaultPatterns
}

type Adapter struct {
	cfg     Config
	version atomic.Pointer[string] // last version seen by Probe, for meta.json
	model   atomic.Pointer[string] // model picked on the settings page; nil = cfg.Model (T18.2)
}

var _ ai.Adapter = (*Adapter)(nil)

func New(cfg Config) *Adapter {
	cfg.Kind = cmp.Or(cfg.Kind, KindAgy)
	cfg.Binary = cmp.Or(cfg.Binary, defaultBinary[cfg.Kind])
	cfg.KillGrace = cmp.Or(cfg.KillGrace, 30*time.Second)
	if cfg.Patterns == nil {
		cfg.Patterns = DefaultPatterns
	}
	return &Adapter{cfg: cfg}
}

func (a *Adapter) Name() string { return a.cfg.Kind }

// Model is the picked or configured model ("" = the tool's default); jobs record it (ai.Modeler).
func (a *Adapter) Model() string {
	if m := a.model.Load(); m != nil {
		return *m
	}
	return a.cfg.Model
}

// SetModel overrides config.toml's model for later runs; "" restores it (ai.ModelSetter).
func (a *Adapter) SetModel(m string) {
	if m == "" {
		a.model.Store(nil)
		return
	}
	a.model.Store(&m)
}

func (a *Adapter) lookPath() (string, error) {
	bin, err := exec.LookPath(a.cfg.Binary)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ai.ErrBinaryNotFound, a.cfg.Binary)
	}
	if fsx.IsBatchShim(bin) {
		return "", fmt.Errorf("%w: %s (Windows batch shims .cmd/.bat are not supported due to cmd.exe argument parsing limitations; use the native .exe or point binary to 'node <entry>.js')", ai.ErrBatchShimUnsupported, bin)
	}
	return bin, nil
}

// Probe reports version, structured-output support and whether the account can run models.
// A sub-command that outlives its deadline fails the whole probe with ErrTimeout (or ErrCanceled),
// so a slow tool is never reported as "not authenticated".
func (a *Adapter) Probe(ctx context.Context) (ai.Capabilities, error) {
	bin, err := a.lookPath()
	if err != nil {
		return ai.Capabilities{}, err
	}
	var stop error // first deadline/cancel hit by any sub-command
	out := func(args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var b bytes.Buffer
		cmd := exec.CommandContext(c, bin, args...)
		cmd.Stdout, cmd.Stderr = &b, &b
		cmd.WaitDelay = probeWaitDelay // a helper holding the pipe cannot stretch Wait past the deadline
		g, err := procgroup.Start(cmd) // the deadline kills the whole tree
		if err == nil {
			err = cmd.Wait()
			g.Close()
		}
		if cerr := c.Err(); cerr != nil {
			kind := ai.ErrTimeout
			if errors.Is(cerr, context.Canceled) {
				kind = ai.ErrCanceled
			}
			err = fmt.Errorf("%w: probe %s: %v", kind, args[0], cerr)
			stop = cmp.Or(stop, err)
		}
		return b.String(), err
	}
	caps, err := a.probe(out)
	return caps, cmp.Or(stop, err)
}

// probeWaitDelay bounds how long a probe sub-command's Wait lingers after its deadline or exit.
var probeWaitDelay = 2 * time.Second

func (a *Adapter) probe(out func(...string) (string, error)) (ai.Capabilities, error) {
	var caps ai.Capabilities
	v, err := out("--version")
	if err != nil {
		return caps, fmt.Errorf("%w: --version: %v", ai.ErrToolFailed, err)
	}
	caps.Version = strings.TrimSpace(v)
	a.version.Store(&caps.Version)
	switch a.cfg.Kind {
	case KindClaude:
		return probeClaude(caps, out), nil
	case KindCodex:
		return probeCodex(caps, out), nil
	}

	help, _ := out("--help") // flag usage may exit non-zero; only the text matters
	caps.HeadlessJSON = strings.Contains(help, "stream-json")
	caps.StructuredOutput = strings.Contains(help, "--json-schema")

	m, err := out("models")
	if perr := classify(a.cfg.Patterns, m); err != nil || !errors.Is(perr, ai.ErrToolFailed) {
		caps.Notes = append(caps.Notes, firstLine(lastLine(m)))
		return caps, nil
	}
	caps.Authenticated = true
	// `agy models` (1.4.12) prints "<id>\t<label>" per line; the id is what --model takes.
	for _, l := range strings.Split(m, "\n") {
		if id, _, _ := strings.Cut(strings.TrimSpace(l), "\t"); id != "" && !strings.HasSuffix(id, "...") {
			caps.Models = append(caps.Models, id)
		}
	}
	return caps, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndexByte(s, '\n')+1:]
}

// Run executes one prompt. The returned Response may be non-nil alongside an error
// (it then carries Duration/RawLogDir/Text for diagnostics).
func (a *Adapter) Run(ctx context.Context, req ai.Request, events chan<- ai.Event) (*ai.Response, error) {
	if err := ai.CtxErr(ctx); err != nil { // CR-26: no process and no log dir once cancelled
		return nil, err
	}
	if !filepath.IsAbs(req.WorkDir) {
		return nil, fmt.Errorf("antigravity: WorkDir must be absolute: %q", req.WorkDir)
	}
	spec := argSpec{
		Prompt:          req.Prompt,
		WorkDir:         req.WorkDir,
		HasSchema:       len(req.OutputSchema) > 0,
		Model:           cmp.Or(req.Model, a.Model()),
		Effort:          cmp.Or(req.Effort, a.cfg.Effort),
		Timeout:         req.Timeout,
		Sandbox:         a.cfg.Sandbox,
		SkipPermissions: a.cfg.SkipPermissions,
		Extra:           a.cfg.ExtraArgs,
	}
	var args []string
	var err error
	dec := decoder(&agyDecoder{})
	switch a.cfg.Kind {
	case KindClaude:
		args, err = buildClaudeArgs(spec, req.OutputSchema)
		dec = &claudeDecoder{}
	case KindCodex:
		args, err = buildCodexArgs(spec)
		dec = &codexDecoder{}
	default:
		args, err = buildArgs(spec)
	}
	if err != nil {
		return nil, err
	}
	bin, err := a.lookPath()
	if err != nil {
		return nil, err
	}
	if len(req.OutputSchema) > 0 {
		if err := writeSchema(req.WorkDir, req.OutputSchema); err != nil {
			return nil, err
		}
	}
	log, err := a.openLog(req)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout+a.cfg.KillGrace)
	}
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = req.WorkDir
	cmd.WaitDelay = waitDelay
	stderr := &tailBuffer{max: maxStderr}
	cmd.Stderr = stderr
	// Own pipe, not StdoutPipe: Wait must return when the leader exits even if a helper still holds stdout.
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ai.ErrToolFailed, err)
	}
	defer stdout.Close()
	cmd.Stdout = stdoutW

	start := time.Now()
	group, err := procgroup.Start(cmd) // cancel/timeout kills agy's whole process tree
	stdoutW.Close()
	if err != nil {
		log.finish(args, nil, stderr.String(), -1, 0, err)
		return nil, fmt.Errorf("%w: start: %v", ai.ErrToolFailed, err)
	}
	var res *result
	var rawRes []byte
	var tooLong bool
	read := make(chan struct{})
	go func() {
		defer close(read)
		res, rawRes, tooLong = readStream(runCtx, stdout, events, log, dec)
	}()
	waitErr := cmd.Wait()
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		waitErr = nil // the leader exited 0; only a helper still held stderr open
	}
	group.Close() // kills helpers left in the group, so the reader normally sees EOF at once
	select {
	case <-read:
	case <-time.After(waitDelay):
		// A helper that left the group (setsid) still holds stdout: stop reading, keep what arrived.
		// shortcut: on windows Close does not interrupt a blocked pipe read; the Job Object kill above covers it.
		stdout.Close()
		<-read
	}
	dur := time.Since(start)

	resp := &ai.Response{Duration: dur, RawLogDir: log.absDir()}
	if res != nil {
		resp.Text, resp.ConversationID, resp.Usage = res.Response, res.ConversationID, res.Usage
	}
	err = a.outcome(ctx, runCtx, req, res, waitErr, stderr.String(), dur)
	if tooLong && (err == nil || errors.Is(err, ai.ErrToolFailed)) {
		err = fmt.Errorf("%w: stdout line over %d bytes", ai.ErrInvalidOutput, maxLine)
	}
	if err == nil {
		resp.Structured, err = res.structured()
	}
	log.finish(args, rawRes, stderr.String(), cmd.ProcessState.ExitCode(), dur, err)
	return resp, err
}

// NoteInvalid writes validation_error.txt into the run's log dir (best-effort, ai.InvalidNoter).
func (a *Adapter) NoteInvalid(resp *ai.Response, err error) {
	if a.cfg.Logs == nil || resp.RawLogDir == "" {
		return
	}
	rel, rerr := filepath.Rel(a.cfg.Logs.BaseDir(), resp.RawLogDir)
	if rerr != nil {
		return
	}
	_ = a.cfg.Logs.WriteNew(filepath.ToSlash(rel)+"/validation_error.txt", []byte(mask(err.Error())+"\n"), 0o644)
}

func writeSchema(workDir string, schema []byte) error {
	r, err := fsx.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer r.Close()
	return r.WriteAtomic(schemaFile, schema, 0o644)
}

// decoder turns the CLI's JSON-lines stdout into progress events and one final result.
type decoder interface {
	// line returns the event name to report ("" for none) for one non-empty stdout line.
	line(b []byte) string
	final() (*result, []byte)
}

// agyDecoder: the key is "event" (not "type") and the final payload sits under "result" (agy 1.4.x).
type agyDecoder struct {
	res *result
	raw []byte
}

func (d *agyDecoder) line(b []byte) string {
	var env envelope
	if json.Unmarshal(b, &env) != nil || env.Event == "" {
		return ""
	}
	if env.Event == "result" {
		var rr result
		if json.Unmarshal(env.Result, &rr) == nil {
			d.res, d.raw = &rr, env.Result
		}
		return ""
	}
	return env.Event
}

func (d *agyDecoder) final() (*result, []byte) { return d.res, d.raw }

// waitDelay bounds how long Run keeps reading stdout after the CLI itself has exited.
var waitDelay = 5 * time.Second

// Memory caps for CLI output (CR-27): stderr keeps only its tail; a longer stdout line is invalid output.
var (
	maxStderr = 64 << 10
	maxLine   = 16 << 20
)

// tailBuffer is an io.Writer that keeps only the last max bytes written.
type tailBuffer struct {
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > t.max {
		p = p[len(p)-t.max:]
	}
	t.b = append(t.b, p...)
	if len(t.b) > 2*t.max { // trim in batches so each byte is copied O(1) times
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return n, nil
}

func (t *tailBuffer) String() string { return string(t.b[max(0, len(t.b)-t.max):]) }

// readStream consumes the CLI's stdout, forwarding progress and keeping the final result.
// Lines over maxLine are skipped (still drained so the CLI never blocks) and reported via tooLong.
func readStream(ctx context.Context, r io.Reader, events chan<- ai.Event, log *jobLog, dec decoder) (res *result, raw []byte, tooLong bool) {
	br := bufio.NewReader(r)
	for {
		line, over, err := readLine(br)
		tooLong = tooLong || over
		if t := bytes.TrimSpace(line); len(t) > 0 {
			log.event(t)
			if ev := dec.line(t); ev != "" && events != nil {
				select {
				case events <- ai.Event{Kind: eventKind(ev), Info: ev}:
				case <-ctx.Done():
				}
			}
		}
		if err != nil {
			res, raw = dec.final()
			return res, raw, tooLong
		}
	}
}

// readLine reads up to and including '\n'; a line over maxLine is discarded and returned as nil, true.
func readLine(br *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	over := false
	for {
		frag, err := br.ReadSlice('\n')
		if !over && len(line)+len(frag) > maxLine {
			over, line = true, nil
		}
		if !over {
			line = append(line, frag...)
		}
		if err != bufio.ErrBufferFull {
			return line, over, err
		}
	}
}

func (a *Adapter) outcome(ctx, runCtx context.Context, req ai.Request, res *result, waitErr error, stderr string, dur time.Duration) error {
	// A result that already arrived from a leader that exited 0 wins over a late cancel/timeout.
	if waitErr == nil && res != nil && res.Status == "SUCCESS" {
		return nil
	}
	if err := ai.CtxErr(ctx); err != nil {
		return err
	}
	if runCtx.Err() != nil {
		return fmt.Errorf("%w: killed after %s", ai.ErrTimeout, req.Timeout+a.cfg.KillGrace)
	}
	if req.Timeout > 0 && dur >= req.Timeout {
		return fmt.Errorf("%w: %s stopped after %s", ai.ErrTimeout, a.Name(), dur.Round(time.Second))
	}
	// R8-1: agy may report ERROR ("unexpected EOF") yet carry a complete structured_output;
	// keep it, the caller's schema validation decides (invalid ⇒ invalid_output retry).
	if res != nil {
		if s := bytes.TrimSpace(res.StructuredOutput); len(s) > 0 && !bytes.Equal(s, []byte("null")) {
			return nil
		}
	}
	text := stderr
	if res != nil && res.Error != "" {
		text = res.Error + "\n" + stderr
	}
	if strings.TrimSpace(text) == "" {
		text = "no result event"
		if waitErr != nil {
			text = waitErr.Error()
		} else if res != nil {
			text = "status " + res.Status
		}
	}
	// CR-29: res.Error decides first; stderr only through its last lines, so an early
	// debug line mentioning "quota" or "unauthorized" cannot mislabel a crash.
	if res != nil && res.Error != "" {
		if err := classify(a.cfg.Patterns, res.Error); !errors.Is(err, ai.ErrToolFailed) {
			return err
		}
	}
	if err := classify(a.cfg.Patterns, lastLines(stderr, 20)); !errors.Is(err, ai.ErrToolFailed) {
		return err
	}
	return fmt.Errorf("%w: %s", ai.ErrToolFailed, firstLine(text))
}

// lastLines returns at most the final n lines of s.
func lastLines(s string, n int) string {
	s = strings.TrimSpace(s)
	end := len(s)
	for ; n > 0; n-- {
		i := strings.LastIndexByte(s[:end], '\n')
		if i < 0 {
			return s
		}
		end = i
	}
	return s[end+1:]
}

// jobLog writes prompt/events/response/stderr/meta under .app/logs/jobs/<id>/<run>/.
// All methods are no-ops on a nil receiver (logging disabled).
type jobLog struct {
	root   *fsx.Root
	dir    string
	req    ai.Request
	ver    string
	adName string
	events *os.File
	logged int64 // bytes written to events.ndjson
}

// Per-run bounds on events.ndjson (T13.12); the decoder still gets every full line.
const (
	maxEventsLog  = 32 << 20
	maxEventLine  = 64 << 10
	maskOverlap   = 256 // a secret straddling the cut is masked whole before the final cut
	eventsLogFull = `{"log":"events.ndjson cap reached; later events not logged"}` + "\n"
)

func (a *Adapter) openLog(req ai.Request) (*jobLog, error) {
	if a.cfg.Logs == nil {
		return nil, nil
	}
	stepSuffix := ""
	if req.Step != "" {
		if err := fsx.ValidateSegment(req.Step); err == nil {
			stepSuffix = "-" + req.Step
		}
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	// One dir per Run: a job may call Run more than once (invalid_output retry, parallel evaluate).
	dir := path.Join(".app/logs/jobs", strconv.FormatInt(req.JobID, 10),
		fmt.Sprintf("%s-%s%s-%x", time.Now().UTC().Format("20060102T150405.000000000"), req.Task, stepSuffix, rnd))
	l := &jobLog{root: a.cfg.Logs, dir: dir, req: req, adName: a.Name()}
	if v := a.version.Load(); v != nil {
		l.ver = *v
	}
	if err := l.root.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("antigravity: log dir: %w", err)
	}
	if err := l.root.WriteNew(dir+"/prompt.txt", []byte(mask(req.Prompt)), 0o644); err != nil {
		return nil, fmt.Errorf("antigravity: log prompt: %w", err)
	}
	f, err := l.root.OpenFile(dir+"/events.ndjson", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fmt.Errorf("antigravity: log events: %w", err)
	}
	l.events = f
	return l, nil
}

func (l *jobLog) absDir() string {
	if l == nil {
		return ""
	}
	return filepath.Join(l.root.BaseDir(), filepath.FromSlash(l.dir))
}

func (l *jobLog) event(line []byte) {
	if l == nil {
		return
	}
	if l.logged >= maxEventsLog {
		return
	}
	s := string(line[:min(len(line), maxEventLine+maskOverlap)])
	s = mask(s)
	s = s[:min(len(s), maxEventLine)] + "\n"
	if l.logged+int64(len(s)) > maxEventsLog {
		s = eventsLogFull
		l.logged = maxEventsLog
	} else {
		l.logged += int64(len(s))
	}
	_, _ = l.events.WriteString(s)
}

// finish is best-effort: a log write failure must not hide the run's real outcome.
func (l *jobLog) finish(args []string, rawRes []byte, stderr string, exit int, dur time.Duration, runErr error) {
	if l == nil {
		return
	}
	_ = l.events.Close()
	_ = l.root.WriteNew(l.dir+"/stderr.txt", []byte(mask(stderr)), 0o644)
	if rawRes != nil {
		_ = l.root.WriteNew(l.dir+"/response.json", []byte(mask(string(rawRes))), 0o644)
	}
	masked := make([]string, len(args))
	for i, s := range args {
		masked[i] = mask(s)
	}
	meta := map[string]any{
		"adapter":     l.adName,
		"cli_version": l.ver,
		"job_id":      l.req.JobID,
		"task":        l.req.Task,
		"skill":       l.req.Skill.Name + "@" + l.req.Skill.Version,
		"input_files": l.req.InputFiles,
		"args":        masked,
		"exit_code":   exit,
		"duration_ms": dur.Milliseconds(),
		"error_code":  ai.Code(runErr),
	}
	if runErr != nil {
		meta["error"] = mask(runErr.Error())
	}
	b, _ := json.MarshalIndent(meta, "", "  ")
	_ = l.root.WriteNew(l.dir+"/meta.json", b, 0o644)
}
