package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"learninghub/internal/schema"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/anthropicapi"
	"learninghub/internal/ai/antigravity"
	"learninghub/internal/ai/procgroup"
	"learninghub/internal/config"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/services/archive"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/rebuild"
	"learninghub/internal/signals"
	"learninghub/internal/store"

	"github.com/gofrs/flock"
)

// Set at release time: make release (-ldflags -X).
var (
	Version   = "1.0.0"
	BuildDate = "2026-10-31"
)

// shutdownSignals contains OS signals that trigger graceful process shutdown (CR-23).
var shutdownSignals = signals.Shutdown

func main() {
	if len(os.Args) < 2 {
		serve(os.Args[1:])
		return
	}

	subcommand := os.Args[1]
	args := os.Args[2:]

	switch subcommand {
	case "serve":
		serve(args)
	case "doctor":
		runDoctor(args)
	case "migrate":
		runMigrate(args)
	case "backup":
		runBackup(os.Args[2:])
	case "rebuild":
		runRebuild(args)
	case "restore":
		runRestore(args)
	case "user":
		runUser(args)
	case "mail":
		runMail(args)
	case "version":
		runVersion()
	default:
		// If first argument is a flag like --config, default to serve
		if strings.HasPrefix(subcommand, "-") {
			serve(os.Args[1:])
			return
		}
		fmt.Fprintf(os.Stderr, "Unknown command: %s\nUsage: hub [serve | doctor | migrate | backup | restore | rebuild | user | mail | version]\n", subcommand)
		os.Exit(1)
	}
}

func vcsInfo() (revision string, modified bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	return revision, modified
}

func formatVersion(version, buildDate, goos, goarch, revision string, modified bool) string {
	if revision != "" {
		suffix := ""
		if modified {
			suffix = "+dirty"
		}
		return fmt.Sprintf("LearningHub CLI version %s (rev %s%s, %s, %s/%s)", version, revision, suffix, buildDate, goos, goarch)
	}
	return fmt.Sprintf("LearningHub CLI version %s (%s, %s/%s)", version, buildDate, goos, goarch)
}

func versionString() string {
	rev, mod := vcsInfo()
	return formatVersion(Version, BuildDate, runtime.GOOS, runtime.GOARCH, rev, mod)
}

func runVersion() {
	fmt.Println(versionString())
}

// probeWrite creates and removes a file with a random name under dir ("" or "x/") of root; with WriteNew
// it can never overwrite a user file (CR-43).
func probeWrite(root *fsx.Root, dir string) error {
	f := dir + ".doctor_test-" + rand.Text()
	if err := root.WriteNew(f, []byte("ok"), 0o600); err != nil {
		return err
	}
	_ = root.Remove(f)
	return nil
}

// runDoctor checks the environment and the AI tool (R7.3); --json prints the same as one object. In server
// mode it checks what serve needs instead of the host's AI tool, which users' jobs never use (CR-132).
func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml (default: %APPDATA%\\LearningHub\\config.toml or ~/.config/learninghub/config.toml)")
	asJSON := fs.Bool("json", false, "Print JSON")
	live := fs.Bool("live", false, "Also send one real {\"answer\":\"pong\"} request to the selected AI tool (spends tokens; local mode only)")
	_ = fs.Parse(args)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Configuration error: %v\n", err)
		os.Exit(1)
	}
	server := cfg.Mode == "server"
	if server && *live {
		fmt.Fprintln(os.Stderr, "Error: --live works only in local mode. In server mode each user's own API key is tested when it is saved at /settings/ai.")
		os.Exit(1)
	}
	writeErr := ""
	if root, err := fsx.OpenRoot(cfg.BaseDir); err != nil {
		writeErr = err.Error()
	} else {
		if err := probeWrite(root, ""); err != nil {
			writeErr = err.Error()
		}
		root.Close()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer cancel()

	kind := cfg.Adapter.Kind
	var models map[string]string // picked on the settings page; wins over config.toml (T18.2)
	dbPath := dbFile(cfg)
	var checks []check // server mode only
	var d httpserver.Doctor
	ok := writeErr == ""
	if server {
		dbPath = accountsFile(cfg)
		checks = serverChecks(cfg)
		for _, c := range checks {
			ok = ok && c.OK
		}
	} else if db, err := store.OpenReadOnly(dbPath); err == nil {
		kind = httpserver.SavedAdapter(ctx, db, cfg.Adapter.Kind)
		models = httpserver.SavedModels(ctx, db)
		db.Close()
	}

	if !server {
		adapter := newAdapter(cfg, nil, kind)
		httpserver.ApplyModels(adapter, models)
		d = httpserver.ProbeAdapter(ctx, httpserver.Settings{Adapter: adapter, Model: adapter.Model(), CompileCheck: cfg.Evaluation.CompileCheck || cfg.Evaluation.RunTests, UILanguage: cfg.UILanguage})
		ok = ok && d.Ready()
	}

	if *asJSON {
		res := map[string]any{
			"ok": ok, "version": Version, "os": runtime.GOOS + "/" + runtime.GOARCH, "base_dir": cfg.BaseDir, "db": dbPath,
			"base_dir_writable": writeErr == "", "base_dir_error": writeErr, "adapter": d,
		}
		if server {
			res["mode"], res["adapter"], res["checks"] = cfg.Mode, nil, checks
		}
		if rev, mod := vcsInfo(); rev != "" {
			if mod {
				rev += "+dirty"
			}
			res["revision"] = rev
		}
		_ = json.NewEncoder(os.Stdout).Encode(res)
	} else {
		rev, mod := vcsInfo()
		revStr := ""
		if rev != "" {
			if mod {
				rev += "+dirty"
			}
			revStr = " (rev " + rev + ")"
		}
		fmt.Printf("LearningHub %s%s (%s/%s)\n", Version, revStr, runtime.GOOS, runtime.GOARCH)
		fmt.Printf("Base directory: %s\n", cfg.BaseDir)
		fmt.Printf("Database: %s\n", dbPath)
		if writeErr != "" {
			fmt.Printf("[FAIL] base directory not writable: %s\n", writeErr)
		}
		for _, c := range checks {
			if c.OK {
				fmt.Printf("[OK] %s\n", c.Name)
			} else {
				fmt.Printf("[FAIL] %s: %s\n", c.Name, c.Err)
			}
		}
		if server {
			fmt.Println("AI tool: not checked; in server mode each user stores an Anthropic API key at /settings/ai")
		} else {
			c := d.Caps
			fmt.Printf("AI tool: version=%q authenticated=%t stream-json=%t json-schema=%t models=%v\n",
				c.Version, c.Authenticated, c.HeadlessJSON, c.StructuredOutput, c.Models)
			for _, s := range append([]string{d.Err, d.Hint, d.ModelWarn}, c.Notes...) {
				if s != "" {
					fmt.Println("  " + s)
				}
			}
		}
		fmt.Println(map[bool]string{true: "[OK] ready", false: "[FAIL] not ready"}[ok])
	}
	if *live && ok {
		// Logs under <base_dir>/.app/logs/jobs/0/ so the run can refresh a decoder fixture (TDD §15.5).
		root, err := fsx.OpenRoot(cfg.BaseDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[FAIL] live: %v\n", err)
			os.Exit(1)
		}
		live := newAdapter(cfg, root, kind)
		httpserver.ApplyModels(live, models)
		ok = doctorLive(ctx, live, root, os.Stderr)
		root.Close()
	}
	if !ok {
		os.Exit(1)
	}
}

// localOnly ends migrate, backup and rebuild in server mode, before they create an app.db that nobody uses (CR-108).
func localOnly(cfg config.Config) {
	if cfg.Mode == "server" {
		fmt.Fprintf(os.Stderr, "Error: this command works only in local mode. In server mode each user's data is under %s (migrated when it is opened); for backups see docs/server-deploy.md, section 7.\n",
			filepath.Join(cfg.BaseDir, "users", "<id>"))
		os.Exit(1)
	}
}

func runMigrate(args []string) {
	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml (default: %APPDATA%\\LearningHub\\config.toml or ~/.config/learninghub/config.toml)")
	_ = fs.Parse(args)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	localOnly(cfg)

	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening base directory: %v\n", err)
		os.Exit(1)
	}
	defer root.Close()

	if err := root.MkdirAll(".app", 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	lock := flock.New(filepath.Join(cfg.BaseDir, ".app", "hub.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		fmt.Fprintln(os.Stderr, "Error: LearningHub is running; stop it before migrating.")
		os.Exit(1)
	}
	defer lock.Unlock()

	dbPath := dbFile(cfg)
	fmt.Printf("Opening database and applying migrations at: %s\n", dbPath)

	db, err := store.Open(dbPath)
	if err != nil {
		_ = lock.Unlock()
		root.Close()
		fmt.Fprintf(os.Stderr, "Migration failed: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	version, err := db.UserVersion()
	if err != nil {
		db.Close()
		_ = lock.Unlock()
		root.Close()
		fmt.Fprintf(os.Stderr, "Failed to read user_version: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Database schema is up to date (user_version = %d).\n", version)
}

// runBackup writes a full ZIP backup (T22.7). Like rebuild it needs the app stopped, so no job writes meanwhile.
func runBackup(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml (default: %APPDATA%\\LearningHub\\config.toml or ~/.config/learninghub/config.toml)")
	out := fs.String("out", "", "ZIP file to create (default learninghub-<date>.zip in the current folder; must not exist)")
	_ = fs.Parse(args)
	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Configuration error: %v\n", err)
		os.Exit(1)
	}
	localOnly(cfg)
	if *out == "" {
		*out = "learninghub-" + time.Now().Format("20060102-150405") + ".zip"
	}
	if _, err := os.Lstat(*out); err == nil {
		fmt.Fprintf(os.Stderr, "Error: %s already exists.\n", *out)
		os.Exit(1)
	}
	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening base directory: %v\n", err)
		os.Exit(1)
	}
	defer root.Close()
	if err := root.MkdirAll(".app", 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	lock := flock.New(filepath.Join(cfg.BaseDir, ".app", "hub.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		fmt.Fprintln(os.Stderr, "Error: LearningHub is running; stop it first, or use Settings > Full backup.")
		os.Exit(1)
	}
	defer lock.Unlock()
	db, err := store.Open(dbFile(cfg))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening %s: %v\n", dbFile(cfg), err)
		os.Exit(1)
	}
	defer db.Close()
	if err := archive.WriteFile(context.Background(), *out, db, root, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "Backup failed, no file was created: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Backup written to " + *out)
}

// runRestore unpacks a backup ZIP into a new or empty folder, verifying every file against the manifest (T22.8).
// It never touches an existing base dir; point base_dir at the result afterwards.
func runRestore(args []string) {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	from := fs.String("from", "", "Backup ZIP to restore (required)")
	to := fs.String("to", "", "New or empty folder to restore into (required)")
	_ = fs.Parse(args)
	if *from == "" || *to == "" {
		fmt.Fprintln(os.Stderr, "Usage: hub restore --from backup.zip --to <new or empty folder>")
		os.Exit(1)
	}
	if err := archive.Restore(*from, *to); err != nil {
		fmt.Fprintf(os.Stderr, "Restore failed, nothing was kept: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Restored into %s. Set base_dir to it in config.toml and start the hub; an older database is migrated then.\n", *to)
}

// runRebuild recreates the tables from the files (T6.8) into an empty database; files are only read.
func runRebuild(args []string) {
	fs := flag.NewFlagSet("rebuild", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml (default: %APPDATA%\\LearningHub\\config.toml or ~/.config/learninghub/config.toml)")
	dbPath := fs.String("db", "", "Database to create (default <base_dir>/app.db; must be new or empty)")
	_ = fs.Parse(args)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Configuration error: %v\n", err)
		os.Exit(1)
	}
	localOnly(cfg)
	if *dbPath == "" {
		*dbPath = dbFile(cfg)
	}
	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening base directory: %v\n", err)
		os.Exit(1)
	}
	// The server must not write while we rebuild (D13).
	if err := root.MkdirAll(".app", 0o755); err != nil {
		root.Close()
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	lock := flock.New(filepath.Join(cfg.BaseDir, ".app", "hub.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		root.Close()
		fmt.Fprintln(os.Stderr, "Error: LearningHub is running; stop it before rebuilding.")
		os.Exit(1)
	}
	defer lock.Unlock()

	db, err := store.Open(*dbPath)
	if err != nil {
		root.Close()
		fmt.Fprintf(os.Stderr, "Error opening %s: %v\n", *dbPath, err)
		os.Exit(1)
	}
	rep, err := rebuild.Run(context.Background(), db, root)
	root.Close()
	db.Close()
	if errors.Is(err, rebuild.ErrNotEmpty) {
		fmt.Fprintf(os.Stderr, "Error: %s already has records. Move it aside (or pass --db new.db) and run again.\n", *dbPath)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Rebuild failed, nothing was recorded: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Rebuilt %s: %d roadmaps, %d topics, %d lessons, %d exercise sets, %d attempts, %d files.\n",
		*dbPath, rep.Roadmaps, rep.Topics, rep.Lessons, rep.Sets, rep.Attempts, rep.Files)
	fmt.Println("Not recoverable from files: " + strings.Join(rebuild.NotRecovered, "; ") + ".")
	for _, w := range rep.Warnings {
		fmt.Println("  [WARN] " + w)
	}
}

// runServe returns an error on any fatal path so main exits 1 only after the defers have run.
func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml (default: %APPDATA%\\LearningHub\\config.toml or ~/.config/learninghub/config.toml)")
	openBrowser := fs.Bool("open", false, "Open the app in the default browser once it is listening")
	_ = fs.Parse(args)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Configuration error: %v\n", err)
		return err
	}

	// JSON logs go to stderr; stdout carries only the plain address line (F-29).
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	// Ensure .app internal directory exists for lock file and runtime state
	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		slog.Error("Failed to open base directory", "path", cfg.BaseDir, "error", err)
		return err
	}
	defer root.Close()
	appDir := filepath.Join(cfg.BaseDir, ".app")
	if err := root.MkdirAll(".app", 0o755); err != nil {
		slog.Error("Failed to create .app directory", "error", err)
		return err
	}

	// Single instance lock via .app/hub.lock (D13)
	lockPath := filepath.Join(appDir, "hub.lock")
	fileLock := flock.New(lockPath)
	locked, err := fileLock.TryLock()
	if err != nil {
		slog.Error("Failed to acquire single instance lock", "path", lockPath, "error", err)
		return err
	}
	if !locked {
		fmt.Fprintf(os.Stderr, "\n[FATAL] Another instance of LearningHub is already running.\nOnly a single instance is permitted on this machine (D13).\nLock file: %s\n\n", lockPath)
		return errors.New("another instance is running")
	}
	defer func() {
		_ = fileLock.Unlock()
	}()
	// Holding the lock, no other hub uses this base dir: anything still running in .app/work outlived a crash (T12.2).
	if n := procgroup.Sweep(filepath.Join(appDir, "work")); n > 0 {
		slog.Warn("Killed processes left by a previous run", "count", n)
	}
	// Graceful shutdown on SIGINT/SIGTERM (and SIGHUP on Unix); before the port opens, so no signal is missed
	ctx, cancel := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer cancel()

	// Bind before anything else starts, so a busy port fails fast with a plain sentence (F-29).
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nCannot start: could not listen on %s (%v).\nAnother program may be using this port. Stop it, or set another port with the `listen` key in config.toml.\n\n", cfg.Listen, err)
		return err
	}
	defer ln.Close()

	slog.Info("Starting LearningHub server",
		"version", Version,
		"base_dir", cfg.BaseDir,
		"listen", cfg.Listen,
	)

	sm, err := httpserver.NewSecurityManager(cfg.Listen)
	if err != nil {
		slog.Error("Failed to initialize security manager", "error", err)
		return err
	}
	sm.MaxUpload = cfg.Limits.MaxRoadmapBytes
	sm.PublicOrigin = cfg.Server.PublicOrigin
	var handler http.Handler
	if cfg.Mode == "server" {
		if err = checkOutsideBase(cfg, "server.master_key_file", cfg.Server.MasterKeyFile); err != nil {
			slog.Error("Bad master key location", "error", err)
			return err
		}
		if sm.Accounts, err = openAccounts(cfg, true); err != nil {
			slog.Error("Failed to open accounts.db", "error", err)
			return err
		}
		defer sm.Accounts.Close()
		post, err := newPostman(cfg, sm.Accounts)
		if err != nil {
			slog.Error("Bad mail settings", "error", err)
			return err
		}
		if post != nil {
			sm.Mail = post.mail
		}
		m, err := newManager(ctx, cfg, sm)
		if err != nil {
			slog.Error("Failed to open the server's data", "error", err)
			return err
		}
		defer m.close()
		m.start(sm.Accounts)
		handler = withHealth(sm.Accounts, cfg.BaseDir, m)
	} else {
		t, err := openTenant(ctx, cfg, sm, true, 0, nil)
		if err != nil {
			return err
		}
		defer t.close() // cancels running jobs, waits for the runner, then closes the database
		sm.TooLarge = t.h.TooLarge
		handler = t.h
	}
	srv := httpserver.Wrap(cfg.Listen, sm, handler)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	url := "http://" + cfg.Listen
	slog.Info("Listening", "url", url)
	fmt.Printf("LearningHub is running at %s (Ctrl+C to stop)\n", url)
	if *openBrowser {
		openURL(url)
	}

	select {
	case err := <-errCh:
		slog.Error("HTTP server failed", "error", err)
		return err
	case <-ctx.Done():
	}

	slog.Info("Shutting down LearningHub gracefully...")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("Graceful shutdown failed", "error", err)
	}
	return nil
}

// openURL starts the OS browser opener with fixed arguments, never a shell; a failure is only a note.
func openURL(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	note := func(err error) {
		fmt.Fprintf(os.Stderr, "Could not open a browser (%v); open %s yourself.\n", err, url)
	}
	if err := cmd.Start(); err != nil {
		note(err)
		return
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			note(err)
		}
	}()
}

func serve(args []string) {
	if runServe(args) != nil {
		os.Exit(1)
	}
}

// loadConfig is the one place base_dir is chosen (T13.2): config's base_dir, else the cwd only if it
// already holds app.db or config.toml, else config.DefaultDataDir(), so the data never follows the cwd.
func loadConfig(path string) (config.Config, error) {
	cwd, _ := os.Getwd()
	fallback, legacy, err := config.ResolveBaseDir(cwd)
	if err != nil {
		return config.Config{}, err
	}
	cfg, err := config.Load(path, fallback)
	if err != nil {
		return cfg, err
	}
	switch {
	case cfg.BaseDirSet:
	case legacy:
		slog.Warn("Data is in the current directory; set base_dir in config.toml to a fixed path, or the app will use a different folder when started elsewhere", "base_dir", cfg.BaseDir)
	default:
		if err := os.MkdirAll(cfg.BaseDir, 0o755); err != nil {
			return cfg, err
		}
	}
	if why := riskyBaseDir(cfg.BaseDir); why != "" {
		slog.Warn("base_dir looks unsafe: "+why, "base_dir", cfg.BaseDir)
	}
	return cfg, nil
}

// riskyBaseDir explains why dir is a bad home for user data: make clean/release delete dist/, and inside
// this source tree the developer's AGENTS.md is sent to the AI instead of the app's own.
func riskyBaseDir(dir string) string {
	if filepath.Base(dir) == "dist" {
		return "it is a build output folder (make clean/release delete it)"
	}
	for d := dir; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil && strings.HasPrefix(string(b), "module learninghub") {
			return "it is inside the Learning Hub source tree " + d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// dbFile is the one place the database location is defined; every subcommand uses it.
func dbFile(cfg config.Config) string { return filepath.Join(cfg.BaseDir, "app.db") }

// newAdapter builds every configured AI tool behind one switch, starting with kind.
func newAdapter(cfg config.Config, logs *fsx.Root, kind string) *ai.Switch {
	ad := cfg.Adapter
	tool := func(k string, t config.ToolConfig) ai.Adapter {
		return antigravity.New(antigravity.Config{Kind: k, Binary: t.Binary, Model: t.Model, Effort: t.Effort, ExtraArgs: t.ExtraArgs, Logs: logs})
	}
	api := anthropicapi.New(anthropicapi.Config{Model: ad.Anthropic.Model, Effort: ad.Anthropic.Effort, MaxTokens: ad.Anthropic.MaxTokens,
		APIKeyEnv: ad.Anthropic.APIKeyEnv, Logs: logs})
	if cfg.Mode == "server" { // the host's CLIs and logins are not for users (PRD 5.4)
		return ai.NewSwitch(api.Name(), api)
	}
	return ai.NewSwitch(kind,
		antigravity.New(antigravity.Config{Binary: ad.Binary, Model: ad.Model, Effort: ad.Effort, Sandbox: ad.Sandbox, SkipPermissions: ad.SkipPermissions, ExtraArgs: ad.ExtraArgs, Logs: logs}),
		tool(antigravity.KindClaude, ad.Claude),
		tool(antigravity.KindCodex, ad.Codex),
		api)
}

// goTestChecker is exercises.Service.CheckGoTest: nil unless evaluation.run_tests is on (T22.10).
func goTestChecker(root *fsx.Root, c config.EvalConfig) func(context.Context, string, []byte, []byte) schema.Compile {
	if !c.RunTests {
		return nil
	}
	return func(ctx context.Context, name string, answer, goTest []byte) schema.Compile {
		return evaluation.TestCheck(ctx, root, name, answer, goTest, cmp.Or(c.TestTimeout, time.Minute))
	}
}
