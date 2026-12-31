<!-- This file is the same on the branches `main` and `server`. Change it on both. -->

# <img src="docs/icons/rocket.svg" width="28" alt=""> Learning Hub

> **Autonomous AI Learning Assistant for Software Engineers and Developers: local for one learner, or hosted for many**  
> Transform standard Markdown roadmaps into interactive, personalized curriculum with autonomous lesson generation, starter code templates, automated evaluation, and rigorous academic scoring.

[![Go Version](https://img.shields.io/badge/Go-1.26.12%2B-00ADD8?style=flat&logo=go)](https://go.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-WAL%20(No--CGO)-003B57?style=flat&logo=sqlite)](https://modernc.org/sqlite)
[![UI](https://img.shields.io/badge/Frontend-SSR%20%2B%20HTMX-3366CC?style=flat&logo=htmx)](https://htmx.org/)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-lightgrey.svg)](#-installation-guide)

---

## <img src="docs/icons/book-open.svg" width="22" alt=""> Table of Contents
- [Overview](#-overview)
- [Which Branch Do I Need?](#-which-branch-do-i-need)
- [Key Features](#-key-features)
- [Architecture & Design Principles](#-architecture--design-principles)
- [Prerequisites: AI CLI Engines](#-prerequisites-ai-cli-engines)
  - [1. Google Antigravity (Default)](#1-google-antigravity-agy--default)
  - [2. Anthropic Claude Code](#2-anthropic-claude-code-claude)
  - [3. OpenAI Codex](#3-openai-codex-codex)
  - [4. Anthropic API](#4-anthropic-api-anthropic)
- [Installation Guide](#-installation-guide)
  - [Option A: Pre-compiled Single Binary](#option-a-pre-compiled-single-binary)
  - [Option B: Building from Source](#option-b-building-from-source)
- [Step-by-Step Workflow](#-step-by-step-workflow)
- [Command Line Interface (CLI)](#-command-line-interface-cli)
- [Configuration Reference (`config.toml`)](#-configuration-reference-configtoml)
- [Server Mode (`server` branch)](#-server-mode-server-branch)
- [Data Storage & Directory Layout](#-data-storage--directory-layout)
- [Reliability, Crash Recovery & Security](#-reliability-crash-recovery--security)
- [Development & Verification](#-development--verification)

---

## <img src="docs/icons/star.svg" width="22" alt=""> Overview

**Learning Hub** is an open-source platform that turns any programming or engineering syllabus into an end-to-end interactive learning environment.

It comes in two editions, one per branch:
- **Local edition (`main`)**: a personal app on your own computer, with no sign-in and your own AI CLI or API key.
- **Server edition (`server`)**: a web app for many invited users. Each signs in with a browser, has a separate data folder and uses their own Anthropic API key; nothing is installed on their computer.

> **Language note:** the web UI comes in **Persian** (default, right-to-left) and **English** (left-to-right). Pick it with `ui_language` in `config.toml` or on the Settings page (the page choice wins). `language` is separate and sets only the language of AI-generated content; lessons, exercises and reports lay out in its direction whatever the UI language. Files written to disk (`lesson.md`, `exercises.md`, reports) keep their Persian section headings in either UI language, and the Jalali calendar option exists only in the Persian UI.

Unlike conventional AI tools that mutate your disk files, **Learning Hub enforces strict deterministic separation**:
- **The AI acts exclusively as an inference engine** in a temporary work folder, returning strictly structured JSON. How far the tool is confined depends on the tool (see the access warning under *Prerequisites*).
- **The Go core engine deterministically controls all disk I/O, database persistence, grading calculations, and file protection.**
- **Your work is permanent and immutable:** your code answers and evaluations are protected by a strict never-overwrite guarantee (`fsx.WriteNew`).

---

## <img src="docs/icons/git-branch.svg" width="22" alt=""> Which Branch Do I Need?

| | `main` | `server` |
|---|---|---|
| **For** | One learner on their own computer | Many invited users on a shared host; also has the local mode |
| **Modes** | Local only | `mode = "local"` (default) or `mode = "server"` |
| **AI engine** | `agy`, `claude`, `codex` or the Anthropic API | Local mode: the same. Server mode: Anthropic API only, with each user's own key |
| **Writing answers** | Your own editor | Your own editor (local mode) or the browser (both modes) |
| **Extra commands** | – | `hub user`, `hub mail` |
| **Extra config keys** | – | `mode`, `[server]`, `[server.smtp]` (`main` rejects them as unknown keys) |
| **Guides** | This README, [`INSTALL.md`](INSTALL.md) | The same for local mode; for server mode [Server Mode](#-server-mode-server-branch) and the guides linked there |

Use `main` if only you will use the app. Everything in this README applies to `main` and to local mode on `server`, unless it says otherwise. What applies only to the `server` branch is marked, and most of it is in [Server Mode](#-server-mode-server-branch).

---

## <img src="docs/icons/sparkles.svg" width="22" alt=""> Key Features

- <img src="docs/icons/map.svg" width="16" alt=""> **Roadmap Ingestion & AST Parsing:** Upload any Markdown roadmap (GitHub READMEs, personal notes, syllabi). The engine parses AST with `goldmark` using selection rules (`deepest`, `level`, `items`, or `tree`); the AI can also suggest a rule or detect chapters.
- <img src="docs/icons/refresh-cw.svg" width="16" alt=""> **Intelligent Re-import Diff Engine:** Update your syllabus at any time without losing study history. Fuzzy Levenshtein diffing highlights new, changed, archived, and unchanged topics.
- <img src="docs/icons/library.svg" width="16" alt=""> **Comprehensive Lesson Publishing:** Generates deep, contextual lessons in the language set by `language` (Persian by default) with bi-directional (`<bdi>`) isolation for English code and terms, complete with automated XSS sanitization (`bluemonday`) and revision history (`lesson.NNNN.md`).
- <img src="docs/icons/pencil.svg" width="16" alt=""> **Structured Exercise Sets & Starter Code:** Decomposes lessons into structured practical exercises (`q01`..`qNN`) with language-specific comment headers (`@hub`), starter code, manifest contracts, and evaluation rubrics.
- <img src="docs/icons/target.svg" width="16" alt=""> **Automated Evaluation & Pure Deterministic Scoring:**
  - **Incremental & Full Modes:** Grade only modified/new answers while carrying forward unchanged scores.
  - **Independent grading:** Each exercise is graded on its own with persistent checkpoints.
  - **Deterministic Math:** Pure software calculations (`internal/scoring`) sum exact rubric points and calculate weighted topic averages—ignoring any AI hallucinated score totals.
- <img src="docs/icons/shield.svg" width="16" alt=""> **Anti-Cheating & Quality Guards:**
  - *Prompt Injection Guard:* Flags student answers attempting to hijack evaluation instructions.
  - *Template High Score Guard:* Detects unmodified starter code receiving unwarranted high marks.
  - *Score Mismatch Detection:* Reconciles discrepancies between criterion points and summary numbers.
  - *Confidential Rubrics:* Rubrics remain strictly locked (HTTP 403) until all exercises have been answered and evaluated.
- <img src="docs/icons/archive.svg" width="16" alt=""> **Sync & Disaster Recovery:**
  - **Sync Service (local mode only):** Scans on-disk user file moves/renames and syncs database metadata atomically via SHA-256 matching.
  - **Database Rebuild (`hub rebuild`, local mode):** Recreates roadmaps, topics, lessons, exercise sets, answers and graded attempts from the files. **Not recovered:** roadmap titles and target dates, hand-archived topics, renames linked in a re-import by an older version, hand-merged topics, lesson keywords, suggestions, lesson questions, review cards and the review log, output-prediction drills, recall results, answers to the questions inside lessons, chapter projects and their gradings (the files stay, the rows do not), revealed hints, broken-exercise marks set or cleared after the last evaluation, review flags other than `compile_failed`/`tests_failed`, settings saved in the app, jobs, and the audit log. For a full backup use **`hub backup`** (local mode) or *Settings → Full backup*, and `hub restore` to unpack it: the ZIP holds the database, topics, roadmaps, profile and your edited skills, but not `config.toml`, logs, the daily backups in `.app/backup` or temporary folders.
- <img src="docs/icons/brain.svg" width="16" alt=""> **Learning loop:** a daily **review** session (`/review`, FSRS-scheduled flashcards and, in local mode, output-prediction drills; keys Space and 1–4), **insights** (`/insights`), recall checks, chapter projects, lesson Q&A, exercise hints, and batch generation for a whole roadmap or group with an optional daily token budget.

---

## <img src="docs/icons/landmark.svg" width="22" alt=""> Architecture & Design Principles

```mermaid
flowchart TD
    Browser["Browser UI\n(127.0.0.1:8787 / HTMX + SSR)"] -->|HTTP / CSRF Token| HTTPServer["Go HTTP Layer\n(Security Middleware, Host/Origin/CSP)"]
    HTTPServer --> Services["Domain Services\n(Roadmaps, Lessons, Exercises, Evaluation, Sync)"]
    
    Services --> DB[("SQLite Database\n(modernc WAL, No-CGO)")]
    Services --> FileJail["Secure File Jail (fsx.Root)\nos.Root Sandbox / WriteNew Never-Overwrite"]
    
    Services --> JobRunner["Asynchronous Job Runner\n(Single jobs before batch jobs, CAS, Domain Mutex, Journal Recovery)"]
    JobRunner --> Switcher["Multi-Adapter Switch\n(agy | claude | codex | anthropic API)"]
    
    Switcher --> Sandbox["Temporary Sandbox\n(.app/work/<job-id>/)"]
    Sandbox --> Subprocess["Headless AI CLI\n(Windows Job Object / Unix pgid tree kill)"]
    Subprocess -->|NDJSON / JSON Schema| Parser["Schema Validator\n(internal/schema)"]
    Parser -->|Validated JSON Data| Services
```

### Core Invariants
1. **No CGO:** Uses `modernc.org/sqlite` for zero-dependency compilation across Windows, Linux, and macOS without GCC or MinGW.
2. **Never-Overwrite (`fsx.WriteNew`):** Answers, previous lesson versions, and grade reports are never replaced in-place. File writes occur via temporary files + atomic links + directory `fsync`.
3. **Directory Confinement (`os.Root`):** All filesystem operations are jailed within the user-specified base directory.
4. **Scope-Level Mutual Exclusion:** Only one job of any kind can be active per topic at any given moment (lesson, exercises, evaluation, Q&A, flashcards, drills, project, recall); an import draft has its own scope.
5. **Headless Multi-Adapter Orchestration (local mode only):** Full, seamless switching between Antigravity, Claude Code, Codex and the direct Anthropic API without restarting the server.

---

## <img src="docs/icons/bot.svg" width="22" alt=""> Prerequisites: AI CLI Engines

> In [server mode](#-server-mode-server-branch) none of these CLIs is used: each user stores an Anthropic API key at `/settings/ai`.

In local mode, Learning Hub executes AI CLI tools in **headless mode**. At least **one** of the following must be ready: a CLI installed, authenticated and in your `PATH`, or an Anthropic API key.

> <img src="docs/icons/triangle-alert.svg" width="16" alt="Warning"> **Read access differs per tool.** `agy` runs with `--dangerously-skip-permissions` (inside its `--sandbox`), and **Codex's `read-only` sandbox can still read your whole disk**: a hostile roadmap could make it read other files and echo them into its output. Claude Code is limited to read tools in the work folder. With sensitive files on the machine prefer `claude`, and see [`INSTALL.md`](INSTALL.md) for the details.

### 1. Google Antigravity (`agy` — Default)
- **Installation:** Install the Antigravity CLI and verify with `agy --version` (tested on v1.5+).
- **Authentication:** Launch `agy` in your terminal and run `/login`. Verify that `agy models` lists available models.
- **Default Model:** agy's own default (`model = ""`); set any model listed in `agy models` to override.
- **Execution Flags:**
  ```bash
  agy --dangerously-skip-permissions -p <prompt> --output-format stream-json --json-schema <work>/output.schema.json [--model <model>] [--effort <effort>] --print-timeout <t> --sandbox
  ```
  *Note:* The `--dangerously-skip-permissions` flag is mandatory in headless mode so `agy` does not block on approval prompts.

### 2. Anthropic Claude Code (`claude`)
- **Installation:** Install Claude Code via npm (`npm install -g @anthropic-ai/claude-code`) and verify with `claude --version`.
- **Authentication:** Run `claude auth login` and ensure `claude auth status` reports `loggedIn: true`.
- **Execution Flags:** Read-only tools, scoped to the work folder:
  ```bash
  claude -p <prompt> --tools Read,Glob,Grep --allowedTools "Read(./**),Glob(./**),Grep(./**)" --no-session-persistence --strict-mcp-config --setting-sources ""
  ```
- *Environment:* Claude processes inherit environment variables (e.g., `ANTHROPIC_API_KEY`).

### 3. OpenAI Codex (`codex`)
- **Installation:** Install Codex CLI and ensure `codex --version` works.
- **Authentication:** Run `codex login` and verify status.
- **Execution Flags:**
  ```bash
  codex exec --json --skip-git-repo-check --sandbox read-only ...
  ```
- **Warning:** the read-only sandbox does not restrict *reading*; see the access warning above.

### 4. Anthropic API (`anthropic`)
- **No CLI needed.** Set `kind = "anthropic"` (or pick it in Settings). In local mode the key comes from the environment only (`ANTHROPIC_API_KEY`, an `ant auth login` profile, or the variable named in `api_key_env`), never from `config.toml`.
- Model, effort and `max_tokens` are set in `[adapter.anthropic]`. Everything you study is sent to the API.

---

## <img src="docs/icons/package.svg" width="22" alt=""> Installation Guide

### Option A: Pre-compiled Single Binary

1. The repository publishes no release tag, so build the binaries yourself (Option B, or `make release`, which writes them to `dist/` together with `INSTALL.md`):
   - **Windows:** `hub.exe`
   - **Linux:** `hub`
   - macOS builds are cross-compiled but not tested on a Mac.
2. Create a dedicated directory for your learning hub (e.g., `C:\LearningHub` or `~/learninghub`).
   > <img src="docs/icons/triangle-alert.svg" width="16" alt="Warning"> **Important:** Do NOT place this directory inside a cloud-synced folder (such as OneDrive, Dropbox, or Google Drive) to prevent file-locking conflicts with SQLite WAL.
3. Place `hub.exe` or `hub` inside your learning directory (or add it to your system `PATH`).
4. Run the health check:
   ```bash
   hub doctor
   ```
   If all components pass, you will see `[OK] ready`.

---

### Option B: Building from Source

**Requirements:** Go 1.26.12 or higher and Make (optional; it needs a POSIX shell such as Git Bash).

```bash
# 1. Clone the repository
git clone https://github.com/ebrahimipour-office/learnai.git
cd learnai
git switch server   # only for the server edition; skip this line to stay on main

# 2. Run the automated test suite
go test ./cmd/... ./internal/... ./skills/...

# 3. Build single binary (Linux, macOS; in Git Bash on Windows use -o hub.exe)
CGO_ENABLED=0 go build -o hub ./cmd/hub

# Or build release binaries for Windows, Linux and macOS into dist/ (needs a clean git tree)
make release
```

In PowerShell on Windows, step 3 is:

```powershell
$env:CGO_ENABLED = "0"; go build -o hub.exe ./cmd/hub
```

---

## <img src="docs/icons/rocket.svg" width="22" alt=""> Step-by-Step Workflow

These steps are for local mode, on either branch. To host the hub for several people, start with [Server Mode](#-server-mode-server-branch).

### 1. Run Environment Diagnostics
Verify that your base directory is writable and that your configured AI CLI is authenticated:
```bash
hub doctor
```

### 2. Start the Local Hub Server
```bash
hub serve
```
By default, the server binds exclusively to the local loopback interface: **[http://127.0.0.1:8787](http://127.0.0.1:8787)**.

### 3. Import a Roadmap
1. Open [http://127.0.0.1:8787](http://127.0.0.1:8787) (or run `hub serve --open`). The home page is the topic list at `/topics`; it is empty until you import.
2. On initial startup, review and accept the Privacy Notice in **Settings**.
3. Click **"ورود نقشه راه" (Import Roadmap)**.
4. Upload any Markdown file containing syllabus headings.
5. If the Privacy Notice is accepted, AI chapter detection starts by itself after the upload, and its result is applied unless you have changed the selection meanwhile. You can also select a rule yourself; `deepest` is only the starting rule before the AI result:
   - `deepest`: Leaf headings (headings with no sub-heading) become topics.
   - `level`: Headings at one chosen level become topics.
   - `items`: Top-level list items under headings become topics.
   - `tree`: Every selected heading at any depth becomes a topic (optionally limited to chosen chapters).
6. Review the interactive preview and click **Confirm**. It waits for the AI result; **"ادامه بدون AI" (Continue without AI)** stops the analysis and imports every heading as a topic.

### 4. Study Lessons
1. Navigate to any topic in your library.
2. Click **"تولید درس" (Generate Lesson)**. The Job Runner will enqueue and execute the task in the background.
3. The lesson is rendered as sanitized Markdown with fenced code blocks (no syntax highlighting) and automatic RTL/LTR isolation.
4. Regenerating a lesson (**"بازتولید درس"**) archives the previous version safely in `lesson/history/lesson.0001.md`.

### 5. Practice with Exercises
1. Open the **"تمرین‌ها" (Exercises)** tab.
2. Click **"تولید تمرین" (Generate Exercises)**. The AI produces 3–12 modular tasks (6 by default) (`q01`, `q02`, ...) with starter code templates and a grading rubric.
3. Switch to the **"فایل‌های پاسخ" (Answer Files)** tab.
4. Click **"کپی مسیر" (Copy Path)** next to any exercise.
5. Open the file in your preferred code editor (VS Code, GoLand, PyCharm, Neovim) and implement your solution below the line `--- WRITE YOUR ANSWER BELOW THIS LINE ---`, which follows the `@hub` comment header. On the `server` branch you can also write it in the browser with the edit button.

### 6. Evaluate and Review Reports
1. In the topic panel, open the **"گزارش‌ها" (Reports)** tab.
2. Select **"افزایشی" (Incremental)** (recommended) or **"کامل" (Full)**, and click **"ارزیابی" (Evaluate)**.
3. Review your grade breakdown:
   - Detailed feedback per question (`q01-report.md`) with criteria breakdown, strengths, and actionable educational tips.
   - Overall topic summary score (`summary.md`).
   - Machine-readable progress card (`result.json`).

### 7. Background jobs
Every AI operation is a job (`/jobs`); one job is active per topic, and single jobs run before batch jobs. The kinds are:

| Kind | What it does |
|---|---|
| `lesson` | Writes or regenerates a topic's lesson |
| `exercises` | Writes a new exercise set with starter code and rubric |
| `evaluate` | Grades the answer files (incremental or full) |
| `roadmap_analyze` | AI suggestion of a selection rule for an import draft |
| `chapter_detect` | AI detection of chapters in an import draft |
| `qa` | Answers a question about a lesson |
| `flashcards` | Builds review cards from a lesson |
| `drills` | Output-prediction drills (needs `[evaluation] run_tests = true`; local mode only) |
| `project` / `project_evaluate` | Builds and grades a chapter project |
| `recall` | Builds a recall check |

---

## <img src="docs/icons/terminal.svg" width="22" alt=""> Command Line Interface (CLI)

These commands are on both branches. `hub user` and `hub mail` exist only on `server`; see [Extra Commands](#extra-commands).

```
Usage: hub <command> [flags]        ("hub <command> -h" lists the flags of one command)

Commands:
  serve       Start the local web application server (default when no command is given)
  doctor      Probe AI CLI readiness, model availability, and disk permissions
  migrate     Apply database schema migrations (the server must be stopped)
  backup      Write a full ZIP backup of the base folder (the server must be stopped)
  restore     Unpack a backup ZIP into a new or empty folder 
  rebuild     Reconstruct the SQLite database from on-disk markdown and JSON files (lossy, see Key Features)
  version     Display application version, VCS git revision, and build date

Flags:
  --config    Path to a custom config.toml (serve, doctor, migrate, backup, rebuild)
  --open      Open the default browser once listening (serve only)
  --json      Print doctor diagnostics as JSON (doctor only)
  --live      Also send one real {"answer":"pong"} request to the selected AI tool; spends tokens (doctor only)
  --out       ZIP file to create; must not exist; default learninghub-<date>.zip in the current folder (backup only)
  --from      Backup ZIP to unpack; required (restore only)
  --to        New or empty folder to unpack into; required (restore only)
  --db        Database file to create; must be new or empty (rebuild only)
```

### Examples:
```bash
# Start server with explicit configuration
hub serve --config /etc/learninghub/config.toml

# Automated health check in CI/scripts
hub doctor --json

# Rebuild corrupted database into a clean new file
hub rebuild --db app-recovered.db

# Full backup, then unpack it into a new folder (set base_dir to that folder afterwards)
hub backup --out learninghub-backup.zip
hub restore --from learninghub-backup.zip --to ./learninghub-restored
```

---

## <img src="docs/icons/settings.svg" width="22" alt=""> Configuration Reference (`config.toml`)

Learning Hub uses the first config file it finds:
1. The `--config <path>` command-line flag.
2. `config.toml` in the current working directory.
3. `config.toml` in the OS data folder: **Windows:** `%LOCALAPPDATA%\LearningHub` — **Linux:** `$XDG_DATA_HOME/learninghub` or `~/.local/share/learninghub` — **macOS:** `~/Library/Application Support/LearningHub`. This step is skipped when the current directory holds `app.db`.
4. **Windows:** `%APPDATA%\LearningHub\config.toml` — **Linux/macOS:** `$XDG_CONFIG_HOME/learninghub/config.toml` or `~/.config/learninghub/config.toml`.

With no file, built-in defaults apply. The base folder is the current directory only if it already holds `app.db` or `config.toml`; otherwise it is the OS data folder. Unknown keys are rejected and durations need units (`"10m"`). The full commented example is [`config.example.toml`](config.example.toml); the block below lists every key that both branches have, with its default. The keys that only the `server` branch has are under [Extra Configuration Keys](#extra-configuration-keys). A test keeps the lists in step with the example file.

```toml
# base_dir = "/abs/path"           # Base directory (absolute); default: OS data folder (~/.local/share/learninghub, %LOCALAPPDATA%\LearningHub)
listen = "127.0.0.1:8787"          # Must be a loopback address (127.0.0.1, ::1 or localhost)
language = "fa"                    # language of AI output only
ui_language = "fa"                 # web UI language: fa (RTL) or en (LTR); the Settings page choice wins
log_retention_days = 30            # Days to keep job logs
backup_keep = 7                    # Daily database backups kept in .app/backup
draft_ttl = "24h"                  # Unconfirmed roadmap import preview lifetime

[adapter]
kind             = "antigravity"   # Active AI engine: "antigravity" | "claude" | "codex" | "anthropic" (switchable in Settings)
binary           = "agy"
model            = ""              # Empty uses agy's own default; or any id from `agy models`
effort           = ""              # Empty, or "low" | "medium" | "high" | "xhigh" | "max"
sandbox          = true
skip_permissions = true            # Passes --dangerously-skip-permissions to agy; requires sandbox = true
extra_args       = []              # Any argument containing "dangerously" is rejected

[adapter.claude]
binary = "claude"
model  = ""                        # Empty uses the tool's own default
effort = ""
extra_args = []

[adapter.codex]
binary = "codex"
model  = ""
effort = ""
extra_args = []

[adapter.anthropic]
model       = "claude-opus-5-5"
effort      = "high"
max_tokens  = 64000                # 1..128000
api_key_env = ""                   # Empty: ANTHROPIC_API_KEY; the key is never read from this file

[jobs]
max_concurrent         = 1         # Maximum concurrent background jobs
evaluate_parallelism   = 1         # Parallel exercise evaluations within one job (1..3; higher values are lowered to 3)
timeout_lesson         = "10m"
timeout_exercises      = "10m"
timeout_evaluate_item  = "5m"      # Per exercise evaluation
timeout_evaluate       = "30m"     # Whole evaluation job
timeout_analyze        = "10m"     # Roadmap rule/chapter detection
stall_timeout          = "6m"      # Kills the CLI if it sends no output for this long
auto_retry             = 2         # Re-queue rate_limited/interrupted jobs this many times (0 = off)
retry_delay            = "2m"      # Wait before each automatic retry
daily_token_budget     = 0         # Soft daily token cap for all jobs (0 = off)
batch_max              = 20        # Most jobs one batch request queues

[exercises]
count_default = 6
count_min     = 3
count_max     = 12
allowed_answer_exts = [".go", ".py", ".js", ".ts", ".java", ".c", ".cpp",
                       ".rs", ".sql", ".sh", ".md", ".txt", ".json", ".yaml", ".yml"]

[limits]
max_roadmap_bytes = 1048576        # 1 MB uploaded roadmap
max_answer_bytes  = 204800         # 200 KB answer file
max_lesson_bytes  = 204800         # 200 KB generated lesson
max_source_bytes  = 204800         # 200 KB topic source sent to the AI
max_tree_topics   = 200            # Topics one "tree" import may create

[editor]
command = ""                       # Optional editor template for "Open", e.g. "code -g {{file}}:{{line}}"

[evaluation]
compile_check   = false            # go vet Go answers before the AI grades them (never runs the code)
compile_timeout = "30s"
run_tests       = false            # RUNS your Go answer against the hidden tests on this machine; also enables drills
test_timeout    = "60s"

[review]
score_below  = 70                  # "To review": last score below this...
stale_days   = 14                  # ...or last evaluation older than this
mastery_at   = 85                  # Mastered: full attempt, no failure flags, score at least this
retention    = 0.9                 # FSRS target retention (0.7..0.99)
session_size = 20                  # Items per /review session
```

---

## <img src="docs/icons/users.svg" width="22" alt=""> Server Mode (`server` branch)

> Everything in this section needs the **`server` branch** (`git switch server`, then build). `main` has no server mode.

With `mode = "server"` one hub serves several people, each with an account, a separate data folder and their own Anthropic API key. Sign-up is by invite only.

- **On a real host:** the **[deployment guide](https://github.com/ebrahimipour-office/learnai/blob/server/docs/server-deploy.md)** covers set-up, TLS proxy, systemd, email, users, backups, upgrades, capacity and troubleshooting.
- **Without a server or a domain:** **[Server edition on your own computer](https://github.com/ebrahimipour-office/learnai/blob/server/docs/server-local.md)**. So far the edition has been tested only this way, not yet on a real host.

A minimal `config.toml`:

```toml
mode     = "server"
base_dir = "/var/lib/learninghub"

[server]
public_origin   = "https://learn.example.com"    # what browsers see
master_key_file = "/etc/learninghub/master.key"  # outside base_dir; made with: openssl rand -base64 32
```

The master key encrypts the users' API keys. `LEARNINGHUB_MASTER_KEY` overrides the file; without a key `hub serve` stops at start. In server mode `hub doctor` checks the key, the databases and the email settings instead of an AI tool.

### Local Mode and Server Mode Compared

| | Local mode (both branches) | Server mode (`server` branch) |
|---|---|---|
| **AI engine** | `agy`, `claude`, `codex` or the Anthropic API, picked in Settings | Anthropic API only; each user stores a key at `/settings/ai`. `adapter.kind` and the host's own logins and keys are not used |
| **Access** | This machine only, no sign-in | Still listens on loopback, published by your TLS proxy. Apart from public pages such as sign-in, invite, password reset and `/healthz`, every page needs a session; `Host` and `Origin` must match `public_origin`; HSTS is sent |
| **Accounts** | None | Invite links, password change and reset, session list and closing the account at `/account`; emails if `[server.smtp]` is set |
| **Admins** | None | `/admin` manages users. **Admins can read every user's courses, answers, results and notes** (read-only, recorded in `/admin/audit`), but never API keys |
| **Shared courses** | None | Admins can publish one of their own courses; every user can add a copy at `/library`, without a key or tokens |
| **Answers** | Your own editor; on `server` also the browser | The browser; each save moves the old version to `history/` |
| **Data** | `<base_dir>/app.db`, `topics/`, … | `<base_dir>/accounts.db`, and the same layout per user in `<base_dir>/users/<id>/` |
| **Limits** | Optional daily token budget in `config.toml` | Each user sets their own daily token budget and time zone in Settings; storage limit per user; AI job slots shared by all users |
| **Off** | | Sync, output-prediction drills, `compile_check`, `run_tests`, the editor command, changing the AI tool and upgrading skills in Settings |
| **Backup and repair** | `hub backup`, `migrate` and `rebuild` | These three and `hub doctor --live` refuse to run: the server makes daily database backups, and each user can download a ZIP in Settings. A ZIP from a local hub can be imported into an empty account |

### Extra Commands

```
Usage: hub user <subcommand> [<email>] [flags]  |  hub mail test <address> [flags]

Commands:
  user        Manage accounts: add, list, disable, enable, reset-password, delete, admin, quota, rotate-master-key (server mode only)
  mail        "hub mail test <address>" sends one test email (server mode only)

Flags:
  --config    Path to a custom config.toml (user, mail)
  --yes       Delete the account without asking (user only)
  --remove    With "hub user admin": take the admin flag away (user only)
```

```bash
hub user add alice@example.com            # emails or prints a one-time invite link
hub user list
hub user disable alice@example.com        # also: enable, reset-password, delete
hub user admin alice@example.com          # may use /admin and read all users' work; --remove takes it away
hub user quota alice@example.com 2000     # storage limit in MB; 0 = disk_quota_mb again
hub user rotate-master-key new.key        # the server must be stopped
hub mail test you@example.com
```

### Extra Configuration Keys

These come on top of the [shared keys](#-configuration-reference-configtoml), with their defaults:

```toml
mode = "local"                     # "local" or "server"; must stand above the first [section]

[server]                           # Only for mode = "server"
public_origin       = ""           # https://host[:port] as browsers see it; required in server mode
max_concurrent_jobs = 4            # AI jobs at once across all users
disk_quota_mb       = 500          # Storage limit per user (soft; 0 = none)
master_key_file     = ""           # Key file that encrypts users' API keys; outside base_dir

[server.smtp]                      # Account emails; host = "" = none, `hub user` prints the links
host          = ""
port          = 587                # 465 = TLS from the start; others must offer STARTTLS
user          = ""                 # Empty: no authentication
sender        = ""                 # "Learning Hub <hub@example.com>"
password_file = ""                 # Outside base_dir; LEARNINGHUB_SMTP_PASSWORD wins
```

---

## <img src="docs/icons/folder-open.svg" width="22" alt=""> Data Storage & Directory Layout

The base learning directory maintains an intuitive, human-readable structure (in [server mode](#-server-mode-server-branch) each `<base_dir>/users/<id>/` has it, beside one `<base_dir>/accounts.db`):

```
<base_dir>/
├── app.db                         # Primary SQLite database (WAL mode)
├── config.toml                    # Local configuration file (optional)
├── AGENTS.md                      # General instructions sent to the AI
├── profile.md                     # Your learner profile (edit it in Settings)
├── .agent/<skill>/SKILL.md        # AI skills, yours to edit; upgrades keep a .bak.md copy
│
├── .app/                          # Internal system storage (hidden)
│   ├── hub.lock                   # Single-instance file lock
│   ├── backup/                    # Daily backups (app-YYYY-MM-DD.db)
│   ├── profile-history/           # Previous versions of profile.md
│   ├── staging/<job-id>/          # Checkpoints during multi-step evaluations
│   ├── work/<job-id>/             # Isolated AI execution sandboxes
│   └── logs/jobs/<job-id>/        # Execution logs (prompt, stderr, response)
│
├── roadmaps/                      # Archived roadmap markdown revisions
│   └── <roadmap-slug>/
│       ├── rev-001.md             # Immutable snapshot of the imported roadmap
│       └── rev-001.choice.json    # Recorded selection rules and exclusions
│
└── topics/                        # Educational curriculum topics
    └── 01-data-structures/
        ├── source.md              # Excerpt from the roadmap for this topic
        ├── source-history/        # Previous sources after a re-import (source.0001.md)
        ├── lesson/
        │   ├── lesson.md          # Current lesson
        │   └── history/           # Previous versions (lesson.0001.md)
        ├── exercises/v1/
        │   ├── exercises.md       # Rendered exercise set
        │   └── manifest.json      # Machine-readable exercise specifications
        ├── .internal/
        │   └── rubric-v1.json     # Rubric criteria (confidential until graded)
        ├── answers/v1/            # Student answer files
        │   ├── q01-memory-layout.md  # q<NN>-<slug>.<ext>
        │   ├── q02-simple-calculator.go
        │   └── project/           # Chapter project files
        ├── notes/                 # Your notes (notes-0001.md, one file per saved version)
        ├── recall/                # Your recall texts (recall-001.md)
        └── reports/
            ├── v1/                # Official grading reports
            │   ├── attempt-1/
            │   │   ├── q01-report.md  # Detailed feedback for exercise 1
            │   │   ├── summary.md     # Markdown score summary
            │   │   └── result.json    # Machine-readable evaluation result
            │   └── attempt-2/
            └── project-v1/        # Chapter project gradings (attempt-1.json)
```

---

## <img src="docs/icons/lock.svg" width="22" alt=""> Reliability, Crash Recovery & Security

### Crash Recovery via Two-Phase Journal
If the server or machine experiences a sudden power loss, terminal closure, or crash during an AI generation commit:
1. Operations write a staged journal (`commit_journal`) before persisting changes to the database.
2. Upon restart, `hub serve` detects incomplete jobs in `running` status.
3. The journal undoes the unfinished commit: it removes new files whose hashes match the uncommitted transaction, puts an overwritten `lesson.md` back from its copy, leaves files changed since then alone, and marks the job as `interrupted`.
4. `interrupted` and `rate_limited` jobs are queued again by themselves, up to `jobs.auto_retry` times (2 by default). After that, or with `auto_retry = 0`, click **Retry**.

### Subprocess Tree Lifecycle Protection
When cancelling an ongoing AI job or shutting down the server:
- **Windows:** Child and grandchild processes are bounded within an OS **Job Object** with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`.
- **Linux/macOS:** Subprocesses run in dedicated process groups (`setpgid`) receiving polite `SIGTERM` followed by authoritative `SIGKILL` timers.
- No zombie or orphan AI processes are ever left lingering in the background.

### Web Security Architecture
- **Loopback Enforcement:** Listens on `127.0.0.1:8787` by default; `listen` may only be a loopback address, so the server is inaccessible from external network adapters. In [server mode](#-server-mode-server-branch) your TLS proxy publishes it, and every user signs in.
- **CSRF Protection with Auto-Reload:** All mutating requests require valid CSRF tokens. If the server restarts, stale tokens automatically refresh the frontend cleanly.
- **Strict Headers:** Includes `Cross-Origin-Resource-Policy: same-origin`, restrictive `Content-Security-Policy`, and strict `Host` and `Origin` port validation.

---

## <img src="docs/icons/flask-conical.svg" width="22" alt=""> Development & Verification

Learning Hub features an extensive multi-platform automated test harness covering unit, integration, and concurrency scenarios:

```bash
# Run all automated tests
go test ./cmd/... ./internal/... ./skills/...

# Format check, vet and tests (what CI runs)
make test

# Race detection (needs cgo for the test binary only; shipped builds stay CGO_ENABLED=0)
CGO_ENABLED=1 go test -race ./cmd/... ./internal/... ./skills/...

# Run formatting and static code analysis
make lint

# Check for security vulnerabilities in dependencies
make vuln
```

### GitHub Actions CI
Pushes to `main` or `server` and pull requests to any branch run on **Ubuntu Latest** (`gofmt`, `go vet`, `go test`, `go test -race`, `staticcheck`, `govulncheck`, and a build of the two macOS binaries) and **Windows Latest** (`gofmt`, `go vet`, `go test`).

---

## <img src="docs/icons/file-text.svg" width="22" alt=""> License

Released under the [MIT License](LICENSE).
