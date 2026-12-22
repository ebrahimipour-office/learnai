package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

var (
	ErrForbiddenListenAddr    = errors.New("listen address must strictly bind to loopback (127.0.0.1 or [::1])")
	ErrForbiddenDangerousFlag = errors.New("--dangerously-skip-permissions is not allowed in extra_args; use adapter.skip_permissions")
	ErrSkipWithoutSandbox     = errors.New("adapter.skip_permissions requires adapter.sandbox = true")
	ErrInvalidBaseDir         = errors.New("base_dir must be an absolute path")
	ErrInvalidDuration        = errors.New("duration must be at least 1s")
	ErrInvalidRetention       = errors.New("log_retention_days must be at least 1")
	ErrUnknownConfigKey       = errors.New("config file contains unknown keys")
)

type Config struct {
	BaseDir          string          `toml:"base_dir"`
	BaseDirSet       bool            `toml:"-"` // base_dir came from a config file, not the fallback
	Listen           string          `toml:"listen"`
	Mode             string          `toml:"mode"` // "" or local | server (Phase 23)
	Server           ServerConfig    `toml:"server"`
	Language         string          `toml:"language"`    // language of AI output (task.json)
	UILanguage       string          `toml:"ui_language"` // fa | en; the settings page choice (meta.ui_language) wins (T19.5)
	LogRetentionDays int             `toml:"log_retention_days"`
	BackupKeep       int             `toml:"backup_keep"` // daily DB backups kept in .app/backup
	DraftTTL         time.Duration   `toml:"draft_ttl"`   // how long an unconfirmed import preview lives
	Adapter          AdapterConfig   `toml:"adapter"`
	Jobs             JobsConfig      `toml:"jobs"`
	Exercises        ExercisesConfig `toml:"exercises"`
	Limits           LimitsConfig    `toml:"limits"`
	Editor           EditorConfig    `toml:"editor"`
	Review           ReviewConfig    `toml:"review"`
	Evaluation       EvalConfig      `toml:"evaluation"`
}

// ServerConfig applies only when mode = "server": the hub stays on loopback behind a TLS reverse proxy.
type ServerConfig struct {
	PublicOrigin      string     `toml:"public_origin"`       // https://host[:port], what browsers see; Host and Origin are checked against it
	MaxConcurrentJobs int        `toml:"max_concurrent_jobs"` // across all users (T23.6)
	DiskQuotaMB       int64      `toml:"disk_quota_mb"`       // soft per-user quota; new roadmaps and jobs are refused above it (T23.6)
	MasterKeyFile     string     `toml:"master_key_file"`     // base64 32-byte key encrypting users' API keys; LEARNINGHUB_MASTER_KEY wins; must be outside base_dir
	SMTP              SMTPConfig `toml:"smtp"`
}

// SMTPConfig is the operator's mail server for account emails (FR-34); Host "" = no email.
type SMTPConfig struct {
	Host         string `toml:"host"`
	Port         int    `toml:"port"` // 465 = TLS from the start; any other port must offer STARTTLS
	User         string `toml:"user"` // "" = no authentication
	Sender       string `toml:"sender"`
	PasswordFile string `toml:"password_file"` // LEARNINGHUB_SMTP_PASSWORD wins; must be outside base_dir
}

// EvalConfig: the optional go build check (T11.4) and go test run (T12.4) of Go answers before evaluation.
// Both are off by default; run_tests is the only setting under which the app runs code.
type EvalConfig struct {
	CompileCheck   bool          `toml:"compile_check"`
	CompileTimeout time.Duration `toml:"compile_timeout"`
	RunTests       bool          `toml:"run_tests"`
	TestTimeout    time.Duration `toml:"test_timeout"`
}

// ReviewConfig picks the topics shown under «برای مرور» on /topics (T10.17).
type ReviewConfig struct {
	ScoreBelow  float64 `toml:"score_below"`  // latest score under this is "low"
	StaleDays   int     `toml:"stale_days"`   // latest evaluation older than this is "stale"
	Retention   float64 `toml:"retention"`    // T21.1: FSRS target recall, 0.7..0.99
	MasteryAt   float64 `toml:"mastery_at"`   // T20.5: latest full, unflagged score at or above this = mastered
	SessionSize int     `toml:"session_size"` // T22.12: items per /review session, then «continue»; default 20
}

// AdapterConfig: the top-level keys configure agy; [adapter.claude] and [adapter.codex] the other
// tools. Kind is the tool used until one is picked on the settings page (saved in the database).
type AdapterConfig struct {
	Kind    string `toml:"kind"` // antigravity | claude | codex
	Binary  string `toml:"binary"`
	Model   string `toml:"model"`
	Effort  string `toml:"effort"`
	Sandbox bool   `toml:"sandbox"`
	// SkipPermissions passes --dangerously-skip-permissions to agy: headless mode denies every
	// permission prompt and the turn then ends with no output (T8.9). Requires Sandbox.
	SkipPermissions bool       `toml:"skip_permissions"`
	ExtraArgs       []string   `toml:"extra_args"`
	Claude          ToolConfig `toml:"claude"`
	Codex           ToolConfig `toml:"codex"`
	Anthropic       APIConfig  `toml:"anthropic"`
}

// APIConfig is the direct Anthropic API adapter (T12.3). The key comes only from the environment:
// APIKeyEnv names the variable, "" lets the SDK find ANTHROPIC_API_KEY or an `ant auth login` profile.
type APIConfig struct {
	Model     string `toml:"model"`
	Effort    string `toml:"effort"`
	MaxTokens int64  `toml:"max_tokens"`
	APIKeyEnv string `toml:"api_key_env"`
}

// ToolConfig is one more AI CLI; Model/Effort "" use the tool's own default.
type ToolConfig struct {
	Binary    string   `toml:"binary"`
	Model     string   `toml:"model"`
	Effort    string   `toml:"effort"`
	ExtraArgs []string `toml:"extra_args"`
}

type JobsConfig struct {
	MaxConcurrent       int           `toml:"max_concurrent"`
	EvaluateParallelism int           `toml:"evaluate_parallelism"`
	TimeoutLesson       time.Duration `toml:"timeout_lesson"`
	TimeoutExercises    time.Duration `toml:"timeout_exercises"`
	TimeoutEvaluateItem time.Duration `toml:"timeout_evaluate_item"`
	TimeoutEvaluate     time.Duration `toml:"timeout_evaluate"` // whole evaluation job (TDD §6.5)
	TimeoutAnalyze      time.Duration `toml:"timeout_analyze"`
	StallTimeout        time.Duration `toml:"stall_timeout"`
	AutoRetry           int           `toml:"auto_retry"`         // T10.8: automatic retries of rate_limited/interrupted jobs; 0 = off
	RetryDelay          time.Duration `toml:"retry_delay"`        // wait before each automatic retry
	DailyTokenBudget    int64         `toml:"daily_token_budget"` // T17.2: tokens per local day before queued jobs wait; 0 = off
	BatchMax            int           `toml:"batch_max"`          // T17.3: most jobs one batch request queues
}

type ExercisesConfig struct {
	CountDefault      int      `toml:"count_default"`
	CountMin          int      `toml:"count_min"`
	CountMax          int      `toml:"count_max"`
	AllowedAnswerExts []string `toml:"allowed_answer_exts"`
}

type LimitsConfig struct {
	MaxRoadmapBytes int64 `toml:"max_roadmap_bytes"`
	MaxAnswerBytes  int64 `toml:"max_answer_bytes"`
	MaxLessonBytes  int64 `toml:"max_lesson_bytes"`
	MaxSourceBytes  int64 `toml:"max_source_bytes"` // chapter source.md sent to the AI (TDD §12.8)
	MaxTreeTopics   int   `toml:"max_tree_topics"`  // records one "tree" import may create (R12)
}

type EditorConfig struct {
	Command string `toml:"command"`
}

// DefaultConfig returns safe, pre-configured defaults.
func DefaultConfig(defaultBaseDir string) Config {
	return Config{
		BaseDir:          defaultBaseDir,
		Listen:           "127.0.0.1:8787",
		Server:           ServerConfig{MaxConcurrentJobs: 4, DiskQuotaMB: 500, SMTP: SMTPConfig{Port: 587}},
		Language:         "fa",
		UILanguage:       "fa",
		LogRetentionDays: 30,
		BackupKeep:       7,
		DraftTTL:         24 * time.Hour,
		Adapter: AdapterConfig{
			Kind:            "antigravity",
			Binary:          "agy",
			Sandbox:         true,
			SkipPermissions: true,
			ExtraArgs:       nil,
			Claude:          ToolConfig{Binary: "claude"},
			Codex:           ToolConfig{Binary: "codex"},
			Anthropic:       APIConfig{Model: "claude-opus-5-5", Effort: "high", MaxTokens: 64000},
		},
		Jobs: JobsConfig{
			MaxConcurrent:       1,
			EvaluateParallelism: 1,
			TimeoutLesson:       10 * time.Minute,
			TimeoutExercises:    10 * time.Minute,
			TimeoutEvaluateItem: 5 * time.Minute,
			TimeoutEvaluate:     30 * time.Minute,
			TimeoutAnalyze:      10 * time.Minute,
			StallTimeout:        6 * time.Minute, // agy sends nothing while writing a long final answer (B4); keep below lesson/exercises timeouts
			AutoRetry:           2,
			RetryDelay:          2 * time.Minute,
			BatchMax:            20,
		},
		Evaluation: EvalConfig{CompileTimeout: 30 * time.Second, TestTimeout: time.Minute},
		Exercises: ExercisesConfig{
			CountDefault: 6,
			CountMin:     3,
			CountMax:     12,
			AllowedAnswerExts: []string{
				".go", ".py", ".js", ".ts", ".java", ".c", ".cpp",
				".rs", ".sql", ".sh", ".md", ".txt", ".json", ".yaml", ".yml",
			},
		},
		Limits: LimitsConfig{
			MaxRoadmapBytes: 1048576, // 1 MB
			MaxAnswerBytes:  204800,  // 200 KB
			MaxLessonBytes:  204800,  // 200 KB
			MaxSourceBytes:  204800,  // 200 KB
			MaxTreeTopics:   200,
		},
		Editor: EditorConfig{
			Command: "",
		},
		Review: ReviewConfig{ScoreBelow: 70, StaleDays: 14, MasteryAt: 85, Retention: 0.9, SessionSize: 20},
	}
}

// DefaultConfigPath returns the standard configuration file path (%APPDATA%\LearningHub\config.toml on Windows,
// or ~/.config/learninghub/config.toml on Unix/macOS).
func DefaultConfigPath() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData != "" {
		return filepath.Join(appData, "LearningHub", "config.toml"), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "learninghub", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "learninghub", "config.toml"), nil
}

// DefaultDataDir is where the data lives when no config sets base_dir (T13.2): %LOCALAPPDATA%\LearningHub,
// $XDG_DATA_HOME/learninghub, ~/Library/Application Support/LearningHub or ~/.local/share/learninghub.
// It never depends on the working directory, so running the app from another folder finds the same data.
func DefaultDataDir() (string, error) {
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return filepath.Join(v, "LearningHub"), nil
	}
	if v := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(v) {
		return filepath.Join(v, "learninghub"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "LearningHub"), nil
	}
	return filepath.Join(home, ".local", "share", "learninghub"), nil
}

// ResolveBaseDir picks the fallback base_dir passed to Load. cwd wins only when it already holds
// app.db or config.toml (older installs and a project-local config); legacy reports that case.
func ResolveBaseDir(cwd string) (dir string, legacy bool, err error) {
	for _, name := range []string{"app.db", "config.toml"} {
		if _, err := os.Stat(filepath.Join(cwd, name)); err == nil {
			return cwd, true, nil
		}
	}
	dir, err = DefaultDataDir()
	return dir, false, err
}

// Load loads and validates configuration from a file or falls back to defaults.
// When cfgPath is empty, it first checks for config.toml in fallbackBaseDir (current working directory).
// If not found, it checks DefaultConfigPath(); if that default file exists, it is loaded.
// If no config file exists, built-in defaults with fallbackBaseDir are used.
func Load(cfgPath string, fallbackBaseDir string) (Config, error) {
	cfg := DefaultConfig(fallbackBaseDir)

	actualPath := cfgPath
	if actualPath == "" {
		if fallbackBaseDir != "" {
			localPath := filepath.Join(fallbackBaseDir, "config.toml")
			if _, statErr := os.Stat(localPath); statErr == nil {
				actualPath = localPath
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return cfg, fmt.Errorf("reading local config file %s: %w", localPath, statErr)
			}
		}
		if actualPath == "" {
			if defPath, err := DefaultConfigPath(); err == nil {
				if _, statErr := os.Stat(defPath); statErr == nil {
					actualPath = defPath
				} else if !errors.Is(statErr, os.ErrNotExist) {
					return cfg, fmt.Errorf("reading default config file %s: %w", defPath, statErr)
				}
			}
		}
	}

	if actualPath != "" {
		md, err := toml.DecodeFile(actualPath, &cfg)
		if err != nil {
			return cfg, fmt.Errorf("reading config file %s: %w", actualPath, err)
		}
		cfg.BaseDirSet = md.IsDefined("base_dir")
		if undecoded := md.Undecoded(); len(undecoded) > 0 {
			keys := make([]string, len(undecoded))
			for i, k := range undecoded {
				keys[i] = k.String()
			}
			slices.Sort(keys)
			return cfg, fmt.Errorf("%w in %s: %s", ErrUnknownConfigKey, actualPath, strings.Join(keys, ", "))
		}
	}

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}

	return cfg, nil
}

// Validate applies strict security and integrity checks on the configuration (D1, Section 8.1).
func (c *Config) Validate() error {
	// 1. Strictly verify loopback listen address
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("parsing listen address %q: %w", c.Listen, err)
	}

	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		return fmt.Errorf("%w: listen is configured as %q", ErrForbiddenListenAddr, c.Listen)
	}

	// 1b. Mode: server needs the public origin; features unsafe on a shared host are forced off (PRD 5.4).
	switch c.Mode {
	case "", "local":
	case "server":
		u, err := url.Parse(c.Server.PublicOrigin)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return fmt.Errorf("server.public_origin must be https://host[:port], got %q", c.Server.PublicOrigin)
		}
		// browsers send the host lowercase and without the default port (CR-100)
		c.Server.PublicOrigin = "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
		if m := c.Server.SMTP; m.Host != "" {
			if _, err := mail.ParseAddress(m.Sender); err != nil {
				return fmt.Errorf("server.smtp.sender must be an email address, got %q", m.Sender)
			}
			if m.Port < 1 || m.Port > 65535 {
				return fmt.Errorf("server.smtp.port must be between 1 and 65535, got %d", m.Port)
			}
		}
		c.Editor.Command, c.Evaluation.CompileCheck, c.Evaluation.RunTests = "", false, false
	default:
		return fmt.Errorf("mode must be local or server, got %q", c.Mode)
	}

	// 2. Reject prohibited dangerous flags and unknown tools
	for _, arg := range slices.Concat(c.Adapter.ExtraArgs, c.Adapter.Claude.ExtraArgs, c.Adapter.Codex.ExtraArgs) {
		if strings.Contains(arg, "dangerously") {
			return ErrForbiddenDangerousFlag
		}
	}
	if c.Adapter.SkipPermissions && !c.Adapter.Sandbox {
		return ErrSkipWithoutSandbox
	}
	if !slices.Contains([]string{"antigravity", "claude", "codex", "anthropic"}, c.Adapter.Kind) {
		return fmt.Errorf("adapter.kind must be antigravity, claude, codex or anthropic, not %q", c.Adapter.Kind)
	}
	if e := c.Adapter.Anthropic.Effort; e != "" && !slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, e) {
		return fmt.Errorf("adapter.anthropic.effort must be low, medium, high, xhigh or max, not %q", e)
	}
	if n := c.Adapter.Anthropic.MaxTokens; n < 0 || n > 128000 {
		return fmt.Errorf("adapter.anthropic.max_tokens must be between 1 and 128000 (0 = default), not %d", n)
	}

	if c.UILanguage != "fa" && c.UILanguage != "en" {
		return fmt.Errorf("ui_language must be fa or en, not %q", c.UILanguage)
	}

	// 3. Ensure base directory is absolute
	if c.BaseDir == "" {
		return errors.New("base_dir must not be empty")
	}
	if !filepath.IsAbs(c.BaseDir) {
		abs, err := filepath.Abs(c.BaseDir)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidBaseDir, c.BaseDir)
		}
		c.BaseDir = abs
	}

	// 4. Validate retention and timeouts (CR-40)
	if c.LogRetentionDays < 1 {
		return fmt.Errorf("%w: got %d", ErrInvalidRetention, c.LogRetentionDays)
	}
	for _, tc := range []struct {
		name string
		d    time.Duration
	}{
		{"draft_ttl", c.DraftTTL},
		{"jobs.timeout_lesson", c.Jobs.TimeoutLesson},
		{"jobs.timeout_exercises", c.Jobs.TimeoutExercises},
		{"jobs.timeout_evaluate_item", c.Jobs.TimeoutEvaluateItem},
		{"jobs.timeout_evaluate", c.Jobs.TimeoutEvaluate},
		{"jobs.timeout_analyze", c.Jobs.TimeoutAnalyze},
		{"jobs.stall_timeout", c.Jobs.StallTimeout},
		{"jobs.retry_delay", c.Jobs.RetryDelay},
		{"evaluation.compile_timeout", c.Evaluation.CompileTimeout},
		{"evaluation.test_timeout", c.Evaluation.TestTimeout},
	} {
		if tc.d < time.Second {
			return fmt.Errorf("%w: %s must be at least 1s, got %s", ErrInvalidDuration, tc.name, tc.d)
		}
	}

	// 5. Validate limits
	if c.Limits.MaxRoadmapBytes <= 0 {
		c.Limits.MaxRoadmapBytes = 1048576
	}
	if c.Limits.MaxAnswerBytes <= 0 {
		c.Limits.MaxAnswerBytes = 204800
	}
	if c.Limits.MaxLessonBytes <= 0 {
		c.Limits.MaxLessonBytes = 204800
	}
	if c.Limits.MaxSourceBytes <= 0 {
		c.Limits.MaxSourceBytes = 204800
	}
	if c.Limits.MaxTreeTopics <= 0 {
		c.Limits.MaxTreeTopics = 200
	}
	if c.BackupKeep < 1 {
		c.BackupKeep = 7
	}
	if c.Review.ScoreBelow <= 0 || c.Review.ScoreBelow > 100 {
		c.Review.ScoreBelow = 70
	}
	if c.Review.MasteryAt <= 0 || c.Review.MasteryAt > 100 {
		c.Review.MasteryAt = 85
	}
	if c.Review.Retention < 0.7 || c.Review.Retention > 0.99 {
		c.Review.Retention = 0.9
	}
	if c.Review.SessionSize < 1 {
		c.Review.SessionSize = 20
	}
	if c.Review.StaleDays < 1 {
		c.Review.StaleDays = 14
	}

	// 6. Validate jobs concurrency
	if c.Jobs.MaxConcurrent < 1 {
		c.Jobs.MaxConcurrent = 1
	}
	c.Jobs.AutoRetry = max(c.Jobs.AutoRetry, 0)
	c.Jobs.DailyTokenBudget = max(c.Jobs.DailyTokenBudget, 0)
	if c.Jobs.BatchMax < 1 {
		c.Jobs.BatchMax = 20
	}
	if c.Jobs.EvaluateParallelism < 1 {
		c.Jobs.EvaluateParallelism = 1
	}
	c.Jobs.EvaluateParallelism = min(c.Jobs.EvaluateParallelism, 3) // TDD §6.5: at most 3 agy processes per evaluation

	return nil
}
