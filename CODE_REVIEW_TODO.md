# Code Review Remediation Backlog

This backlog comes from `CODE_REVIEW_REPORT.md`, reviewed at commit `f638844` on 2026-11-08. Each task has the same ID as its report finding; the report has the full evidence.

- **Status legend:** `- [ ]` pending, `- [x]` completed. CR-01 … CR-75 are completed (CR-66 … CR-70 in T18.6, 2026-12-06; CR-71 … CR-75 in T19.6, 2026-12-08). CR-76 and CR-77 are completed (T22.1, 2026-12-15), CR-78 and CR-79 too (T22.2, 2026-12-15), CR-80 and CR-81 too (T22.3 and T22.4, 2026-12-16), CR-82 and CR-90 too (T22.5, 2026-12-16), CR-83 too (T22.6, 2026-12-16), CR-88 and CR-89 too (T22.20, 2026-12-20), CR-93 too (2026-12-20), CR-84 … CR-87, CR-91, CR-92 and CR-94 too. CR-95 … CR-102 too (server branch review, T23.9, 2026-12-22). CR-103 … CR-122 too (review of both branches, 2026-12-22; T23.10 and T22.26), CR-123 too (T22.27). CR-127 … CR-130 too (T22.29 and T22.30, 2026-12-24). CR-131 and CR-132 too (T23.11, 2026-12-24). CR-133 … CR-138 too (T22.31, T23.8 and T24.9, 2026-12-25). CR-139 … CR-144 too (T22.34 and T23.13, 2026-12-29). CR-145 … CR-147 and CR-149 too (T23.14, 2026-12-29). CR-148 and CR-151 … CR-155 too (T22.35, 2026-12-29). CR-150 too (T22.36, 2026-12-29).
- **Order:** work by priority (P1 → P3). Respect the **Depends on** lines.
- **Definition of done for every task:** the listed tests are added and pass; `go vet ./...`, `go test -race ./...` and `gofmt -l .` are clean; `PROGRESS.md` is updated per the continuity protocol.

There are **no P0 tasks**.

## Summary

| Priority | Tasks |
|---|---|
| P1 | CR-01, CR-02, CR-03, CR-04 |
| P2 | CR-05 … CR-21 |
| P3 | CR-22 … CR-58 |
| Phase 18 review (done in T18.6) | CR-66 … CR-70 |
| T19.5d review (T19.6) | CR-71 … CR-75 |
| Phase 22 audit, P1 (completed) | CR-76 |
| Phase 22 audit, P2 (CR-77 … CR-81 completed, others pending) | CR-77 … CR-83 |
| Phase 22 audit, P3 (pending) | CR-88, CR-89 (T22.20) |
| Server branch review (completed, T23.9) | CR-95 (P1), CR-96 … CR-98 (P2), CR-99 … CR-102 (P3) |
| Both-branch review, only `server` (pending, T23.10) | CR-103 … CR-105 (P1), CR-106 … CR-108 (P2), CR-109 … CR-113 (P3) |
| Both-branch review, `main` and `server` (pending, T22.26) | CR-114 (P1), CR-115 … CR-120 (P2), CR-121, CR-122 (P3) |
| README review, `main` and `server` (completed, T22.29, T22.30) | CR-127, CR-128 (P2), CR-129, CR-130 (P3) |
| README review, only `server` (completed, T23.11) | CR-131 (P2), CR-132 (P3) |
| Second both-branch review, `main` and `server` (T22.34, done) | CR-141 … CR-143 (P2) |
| Second both-branch review, only `server` (pending, T23.13) | CR-139, CR-140 (P2), CR-144 (P3) |
| UI/UX review, only `server` (T23.14, done) | CR-145, CR-146 (P1), CR-147, CR-149 (P2) |
| UI/UX review, `main` and `server` (T22.35, T22.36) | CR-148, CR-150 … CR-152 (P2), CR-153 … CR-155 (P3) |
| INFO (optional) | CR-I1 … CR-I14 |

---

## P1 — High

### - [x] CR-01 — Suggested topics can never get exercises (invalid `stable_key`)
- **Problem:** `AcceptSuggestion` stores `stable_key = "suggestion-N"`. The manifest schema requires `^[0-9a-f]{16}$`, so `exercises.Build` rejects every set for a suggested topic. The AI is called twice and the job fails with `invalid_output`.
- **Affected files:**
  - `internal/services/topics/suggestions.go:89-96`
  - `internal/services/exercises/build.go:91,136`
  - `internal/schema/manifest.schema.json:15`
  - new migration `internal/store/migrations/0004_*.sql` (if existing rows must be rewritten)
  - `internal/services/rebuild/rebuild.go` (check how it handles suggested keys)
- **Expected outcome:** every topic the app creates has a key that passes the manifest, rubric and result schemas.
- **Suggested implementation:**
  - Generate the key as `fsx.HashString("suggestion:"+strconv.FormatInt(id,10))[:16]`, or reuse `roadmap` key hashing on a synthetic path.
  - Add a migration that rewrites `topics.stable_key LIKE 'suggestion-%'` to the new format. No manifests exist for those topics, because generation always failed.
- **Required regression tests:**
  - Service test: accept suggestion → generate lesson (fake) → generate exercises (fake) → job `succeeded`, and `manifest.json` validates.
  - Unit test: the key produced by `AcceptSuggestion` matches `^[0-9a-f]{16}$`.
  - Migration test: an old `suggestion-7` row is rewritten.
- **Acceptance criteria:**
  - [x] The end-to-end flow suggestion → exercises → evaluation works with the fake adapter.
  - [x] No code path inserts a non-hex `stable_key` (grep plus test).
  - [x] Existing databases are migrated without data loss.
- **Depends on:** none.

### - [x] CR-02 — AI child holding stdout discards a valid result or hangs `Run`
- **Problem:** `adapter.go` reads `StdoutPipe` to EOF before `cmd.Wait()`, so `WaitDelay` never bounds the read. A grandchild that keeps stdout open makes a SUCCESS result end as `timeout`/`stalled`. A `setsid`'d grandchild blocks cancel and shutdown until it exits.
- **Affected files:** `internal/ai/antigravity/adapter.go:176-196,262-264,281-292`; `internal/ai/antigravity/adapter_test.go` (fake CLI scenarios).
- **Expected outcome:** `Run` returns within `Timeout + KillGrace + WaitDelay` whatever background processes the CLI leaves behind, and a received SUCCESS result is kept when the leader exits 0.
- **Suggested implementation:**
  - Replace `StdoutPipe` with `cmd.Stdout = lineWriter{…}`, a writer that splits lines and feeds the NDJSON decoder, the events channel (with a select on ctx) and the log. `exec` then owns the copy and `WaitDelay` closes it.
  - Alternatively, run `cmd.Wait()` in a goroutine; once the leader has exited and `WaitDelay` has passed, close the reader.
  - In `outcome()`, check `res.Status == "SUCCESS" && leaderExitCode == 0` before the ctx checks.
- **Required regression tests:** new fake-CLI scenarios, all with assertions on duration:
  - (a) print SUCCESS, `sleep 30 &`, exit 0 → `err == nil`, structured output set, returns in under 6 s;
  - (b) the same with `setsid sleep 30 &` → returns within the bound;
  - (c) `Timeout=0, Stall=0` with (a) → still returns.
- **Acceptance criteria:**
  - [x] All three scenarios pass under `-race`.
  - [x] Cancel during a run with a lingering grandchild completes in ≤ `KillGrace + WaitDelay`.
  - [x] Existing adapter tests stay green.
- **Depends on:** none. Coordinate with CR-22, which touches the same kill path.

### - [x] CR-03 — Implement `commit_journal` replay (crash recovery for lesson, exercises and evaluation commits)
- **Problem:** journals are written but never read. A crash between the file writes and the DB transaction leaves orphan files, and every later job of that kind for that topic or set fails with `ErrFileExists`.
- **Affected files:**
  - `internal/jobs/runner.go:204-211` (`Recover`)
  - `internal/services/lessons/lessons.go:289-332`
  - `internal/services/exercises/exercises.go:234-259`
  - `internal/services/evaluation/commit.go:141-164`
  - a new shared helper (e.g. `internal/jobs/journal.go`)
- **Expected outcome:** after a restart, every job that is not succeeded and has a journal is reconciled; the next job of the same kind succeeds with the same K or vN.
- **Suggested implementation:**
  1. Define one journal JSON format, shared by all three commits: list of `{rel_path, sha256}`, plus an optional `{restore: {path, from_history, sha}}` for lesson regeneration.
  2. In `Recover`, before the status update, `SELECT id, commit_journal FROM jobs WHERE commit_journal IS NOT NULL AND status != 'succeeded'`.
  3. For each entry: if the file exists, its SHA matches, and no `files.rel_path` row exists, remove it.
  4. For a lesson regeneration whose `lesson.md` SHA equals the new SHA while the DB still holds the old one, restore `lesson.md` from the history file, then remove the history copy.
  5. Set `commit_journal = NULL`.
  6. Never delete a file whose SHA differs; log it and report it on the job instead.
  7. Clear the journal on successful commit too.
- **Required regression tests (one per commit kind):**
  - Write the journal and its files without rows → `Recover` → files removed → the next job succeeds with the same K / vN.
  - Negative case: a modified file is kept and reported.
  - Lesson regeneration case: the previous `lesson.md` is restored byte-for-byte.
- **Acceptance criteria:**
  - [x] A crash-injection test (a hook before `WithTx`) for each of the 3 commits recovers automatically.
  - [x] No user-modified file is ever deleted by the recovery.
  - [x] TDD §6.6 and `PROGRESS.md` mark journal recovery as implemented.
- **Depends on:** none. CR-07 makes recovery more reliable, so do it next. CR-33 relies on this task.

### - [x] CR-04 — Sync scan aborts on any file name that `fsx` rejects
- **Problem:** `syncsvc.unregistered` collects every file under `topics/`; `match` hashes them through `Root.HashFile` → `ValidateRelPath`. One name such as `aux.md`, `why?.md`, `notes. ` or a long Persian file name makes Scan fail completely.
- **Affected files:** `internal/services/syncsvc/syncsvc.go:194-205,226-234`; `internal/httpserver/handlers_sync.go` and `internal/ui/templates/sync.html` (to show the new category).
- **Expected outcome:** Scan always completes. Unsupported names are reported, never hashed and never used as move candidates.
- **Suggested implementation:**
  - In `unregistered`, run `fsx.ValidateRelPath(p)`. On error, append to a new `Report.Unsupported []string` and skip the file.
  - Render the list in `sync.html` with a hint to rename.
  - Share the helper with CR-50.
- **Required regression tests:** missing `lesson.md` plus files `aux.md`, `a?.md`, `x. ` and a 230-byte name → Scan succeeds, `Missing=[lesson.md]`, all four are listed as unsupported, and none appear in the move proposals.
- **Acceptance criteria:**
  - [x] Scan never returns an error caused by a user file name.
  - [x] The UI shows unsupported files.
- **Depends on:** none.

---

## P2 — Medium

### - [x] CR-05 — Make roadmap Confirm/re-import idempotent with leftover files
- **Problem:** an orphan `rev-NNN.md`, `source.md` or `source-history/source.NNNN.md` (left by a crash or a failed undo) makes every later Confirm fail, and undo errors are ignored.
- **Affected files:** `internal/services/roadmaps/confirm.go:105,207-222,268,286,292`.
- **Expected outcome:** a retry succeeds without manual cleanup, and nothing is overwritten.
- **Suggested implementation:**
  - Add a helper `writeOrAdopt(rel, data)`: if the file exists with an identical SHA, adopt it; if it exists with a different SHA, choose the next free number for revision and history files, and use the CR-06 helper for topic folders.
  - Log every undo `Remove` error.
- **Required regression tests:** orphan `rev-002.md` with the same bytes → adopted; with different bytes → `rev-003.md`; orphan `topics/04-x/source.md` → the import uses a free folder.
- **Acceptance criteria:**
  - [x] All three scenarios succeed.
  - [x] Pre-existing files are byte-identical afterwards.
- **Depends on:** CR-06.

### - [x] CR-06 — Compute topic folder numbers from the maximum in use, not `COUNT(*)`
- **Problem:** `COUNT(*)+1` collides with on-disk or DB `NN-` numbers after a rebuild, which causes `UNIQUE dir_name` failures.
- **Affected files:** `internal/services/roadmaps/confirm.go:150-176`; `internal/services/topics/suggestions.go:89-93`; `internal/services/roadmaps` (`TopicDir`).
- **Expected outcome:** one helper produces a free `NN-slug` that is unique both in the DB and on disk.
- **Suggested implementation:** `NextTopicSeq(tx, root)` = max(NN parsed from `topics.dir_name`, NN of directories under `topics/`) + 1; skip any candidate whose folder exists. Use it from both callers and remove the stale comment.
- **Required regression tests:** the rebuild-gap scenario from the report (`03-b`, `04-a`, then import `## B`) → succeeds with `05-b` or later; a suggestion-accept variant.
- **Acceptance criteria:**
  - [x] No caller computes topic numbers from `COUNT(*)` (grep).
  - [x] Both tests pass.
- **Depends on:** none.

### - [x] CR-07 — `WriteNew` via temp file + hard link (crash-safe never-overwrite)
- **Problem:** `WriteNew` writes directly to the final name, so a crash leaves a truncated protected file that can never be rewritten.
- **Affected files:** `internal/fsx/writenew.go:20-48`; `internal/fsx/fsx_test.go`.
- **Expected outcome:** the final name appears only with complete, fsynced content (TDD §6.4).
- **Suggested implementation:** create `.<base>.tmp-<rand>` with `O_EXCL` → write → fsync → close → `rawRoot.Link(tmp, final)` (`EEXIST` → `ErrFileExists`) → remove tmp → fsync the directory (CR-34). If the platform refuses hard links, fall back to the current behaviour and leave a `shortcut:` comment.
- **Required regression tests:**
  - A failing writer after a partial write → final name absent, tmp removed.
  - Existing target → `ErrFileExists`, target unchanged.
  - Concurrent `WriteNew` calls to the same name → exactly one wins.
- **Acceptance criteria:**
  - [x] All existing `WriteNew` tests pass.
  - [x] Never-overwrite semantics are unchanged.
- **Depends on:** none. Improves CR-03.

### - [x] CR-08 — Verify the manifest and rubric at evaluation commit
- **Problem:** the evaluation commit and step use an unvalidated, user-editable `manifest.json` and `rubric-vN.json`. Removed exercises are dropped silently, edited weights change scores, and empty criteria are accepted.
- **Affected files:** `internal/services/evaluation/commit.go:54-123`; `internal/services/evaluation/evaluation.go:133-143`.
- **Expected outcome:** the official score always uses the set as recorded in the DB.
- **Suggested implementation:**
  - Compare the SHA of each file with its `files.sha256` row; on mismatch, fail with `ErrInvalidState` and a clear message.
  - Alternatively, run `ValidateManifest`/`ValidateRubric` plus the cross-checks and compare the exercise list with the DB.
  - Require every `sel.Send` exercise to be in the manifest. Use DB weights.
- **Required regression tests:** remove a sent exercise from the manifest → commit fails and nothing is written; change a weight → fail (or DB weight used); rubric with `criteria: []` → fail.
- **Acceptance criteria:**
  - [x] All three scenarios are covered.
  - [x] The normal flow is unchanged.
- **Depends on:** none.

### - [x] CR-09 — Record answers that need manual review as "needs review", not "unanswered"
- **Problem:** answers in `sel.Review` (oversized or binary) become `unanswered` with score 0, with no label.
- **Affected files:** `internal/services/evaluation/commit.go:90-123,237-245`; `internal/services/evaluation/report.go:209-211`; `internal/services/topics/select.go:47-66`; templates for item status labels.
- **Expected outcome:** these items carry a `needs_review` flag and show «![warn] نیازمند بازبینی».
- **Suggested implementation:** pass `sel.Review` into `carried()`; set `Flags: ["needs_review"]` (the `attempt_items.flags` column already exists); add the label mapping in the UI and in `summary.md`.
- **Required regression tests:** evaluate q01 and q02; grow q02 past the cap; evaluate again → q02 is flagged `needs_review` and is not labelled unanswered in the result, the summary and the UI.
- **Acceptance criteria:**
  - [x] The label is visible.
  - [x] The score policy is documented (0 or carried).
- **Depends on:** none.

### - [x] CR-10 — Refuse in-root symlinks under `.app/` and restrict `Root.RemoveAll`
- **Problem:** a symlink or junction such as `.app/work` → `topics` makes sandbox cleanup delete user folders and write the sandbox into them. `RemoveAll` accepts any path.
- **Affected files:** `internal/fsx/root.go:167-180`; `internal/ai/prompt/composer.go:94-105`; `internal/jobs/runner.go:327`; `internal/services/maintenance/maintenance.go:58-81`.
- **Expected outcome:** no operation under `.app/` follows a symlink or reparse point; `RemoveAll` only works under `.app/work/`, `.app/staging/` or `.app/logs/`.
- **Suggested implementation:**
  - Add `fsx.Root.EnsureRealDir(rel)`, which runs `Lstat` on each path component and fails on `ModeSymlink` or `ModeIrregular` (a Windows reparse point).
  - Call it before `RemoveAll`/`MkdirAll` in the composer, the runner and maintenance.
  - Add a prefix allowlist inside `RemoveAll`.
- **Required regression tests:** `.app/work` → `topics` symlink → `Compose` fails and `topics/7` is unchanged; `RemoveAll("topics")` returns an error; maintenance skips symlinked entries.
- **Acceptance criteria:**
  - [x] All tests pass on Linux.
  - [x] Windows junction handling is reviewed in code.
- **Depends on:** none.

### - [x] CR-11 — Confine Claude/Codex reads to the sandbox and ignore project settings
- **Problem:** `--allowedTools Read,Glob,Grep` has no path scope; `--setting-sources project` honours `.claude/settings.json` in the base directory or git root; `codex --sandbox read-only` can read the whole disk.
- **Affected files:** `internal/ai/antigravity/dialects.go:67-113`; `internal/ai/antigravity/dialects_test.go`; `INSTALL.md` (risk note).
- **Expected outcome:** an AI run can read only its `WorkDir`, and no project hooks or settings apply.
- **Suggested implementation:**
  - Verify with the real CLI version, then use path-scoped rules (e.g. `Read(./**)`, `Glob(./**)`, `Grep(./**)`) or drop `--allowedTools` so that `-p` denies reads outside cwd.
  - Pass `--setting-sources ""`, or whatever value the CLI uses for "none".
  - For Codex, document the residual risk in `INSTALL.md` and the settings page.
- **Required regression tests:** an argument-builder test asserting the scoped rules and the setting sources. A manual check (recorded in `PROGRESS.md`): a prompt that asks to read `../../app.db` is refused by the real CLI.
- **Acceptance criteria:**
  - [x] Tests pass.
  - [x] The manual verification is recorded.
  - [x] The residual Codex risk is documented.
- **Depends on:** none.

### - [x] CR-12 — Bound `Probe` subprocesses and classify probe timeouts correctly
- **Problem:** `Probe` uses `CombinedOutput` without `WaitDelay` or a process group, so it can exceed its deadline. The settings handler holds `probeMu` during the probe. Timeouts are reported as "not authenticated".
- **Affected files:** `internal/ai/antigravity/adapter.go:70-110`; `internal/httpserver/handlers_settings.go:62-73`.
- **Expected outcome:** `Probe` returns within deadline + `WaitDelay`; a timeout gives `ErrTimeout` with a clear message; `/settings` never blocks for longer than one probe.
- **Suggested implementation:** set `cmd.WaitDelay = 2*time.Second` and start the command via `procgroup`; map `ctx.Err()` to `ai.ErrTimeout`; replace mutex-held probing with a singleflight-style cached result.
- **Required regression tests:** fake `--version` that runs `sleep 3 &` with a 500 ms context → returns in under 3 s with a timeout error; concurrent `/settings` requests do not serialize behind the probe.
- **Acceptance criteria:**
  - [x] Both tests pass.
  - [x] The "auth required" hint no longer appears on a timeout.
- **Depends on:** CR-48, which removes the probe from `GET /settings`; do the two together.

### - [x] CR-13 — Handle Windows `.cmd`/`.bat` shims safely (claude, codex, editor)
- **Problem:** npm installs `claude.cmd` and `codex.cmd`. Go does not quote arguments correctly for `cmd.exe`, so the multi-line prompt and schema arguments can be truncated or interpreted.
- **Affected files:** `internal/ai/antigravity/adapter.go:66,126-176`; `internal/ai/antigravity/dialects.go:67-113`; `internal/httpserver/handlers_exercises.go:277`.
- **Expected outcome:** on Windows, `.cmd`/`.bat` targets are refused with an actionable message, or the prompt and schema are passed through stdin or a file.
- **Suggested implementation:**
  - After `LookPath`, if the extension is `.cmd` or `.bat` (case-insensitive), return `ErrAdapterMissing` with a hint (use the native `.exe`, or configure `binary` to point at `node <entry>.js`).
  - Alternatively, feed the prompt via `cmd.Stdin` (`claude -p` with no prompt argument reads stdin; `codex exec -`) and the schema via a file in `WorkDir`.
- **Required regression tests:** Windows-only (`//go:build windows`): a `.cmd` echo shim is refused, or receives a multi-line argument intact. A cross-platform test that the stdin path delivers the exact prompt bytes.
- **Acceptance criteria:**
  - [x] Windows CI (CR-58) runs the test.
  - [x] The manual Windows checklist covers Claude and Codex.
- **Depends on:** CR-58 (Windows CI) for verification.
- **Done (2026-11-15):** `fsx.IsBatchShim` detects `.cmd` and `.bat` extensions case-insensitively; `ai.ErrBatchShimUnsupported` wraps `ai.ErrBinaryNotFound` with actionable hint; `Adapter.lookPath` refuses batch shims in both `Probe` and `Run`; `handlers_exercises.go` validates editor and refuses batch shims unless resolving to sibling `Code.exe` for VS Code; unit tests in `fsx_test.go`, `adapter_test.go`, `exercises_test.go`, and Windows-specific `adapter_windows_test.go`.

### - [x] CR-14 — Escape the database path in the SQLite DSN
- **Problem:** `fmt.Sprintf("file:%s?…", absPath)` lets `#`, `?` and `%` change which file is opened.
- **Affected files:** `internal/store/db.go:24-40`; `internal/store/db_test.go`.
- **Expected outcome:** the database is always created at exactly `<base_dir>/app.db` (or the given `--db`).
- **Suggested implementation:** `p := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3f").Replace(filepath.ToSlash(absPath))`. Verify the Windows `file:C:/…` form with modernc, and add a leading `/` if it is required.
- **Required regression tests:** `Open(tmp/"a#b"/"app.db")`, `Open(tmp/"p%41"/"app.db")` and `Open(tmp/"q?x"/"app.db")` (skip the last on Windows) → the file exists at the exact path and nothing is created in the parent.
- **Acceptance criteria:**
  - [x] Tests pass on Linux and, through CR-58, on Windows.
- **Depends on:** none.

### - [x] CR-15 — Make stable-key de-duplication linear
- **Problem:** `childPath` restarts the `#n` search at 2 for every duplicate, which is O(d²); 10 k duplicate headings take 5.4 s.
- **Affected files:** `internal/roadmap/stablekey.go:45-56`; `internal/roadmap/select.go` (the caller holding `used`).
- **Expected outcome:** linear time, and identical keys for every existing input.
- **Suggested implementation:** keep `next map[string]int` beside `used`; start the loop at `max(2, next[base])` and store `next[base] = n+1`.
- **Required regression tests:** benchmark plus a test: 50 k `## h` headings → `Select` takes under 1 s. Golden and stable-key tests unchanged.
- **Acceptance criteria:**
  - [x] Golden outputs are byte-identical.
  - [x] The performance test passes.
- **Depends on:** none.

### - [x] CR-16 — Slice roadmap sources in one pass and outside the write transaction
- **Problem:** `roadmap.Slice` re-normalises the whole file on each call; `Outline` and `Confirm.recordSource` call it per heading or topic, the latter inside the IMMEDIATE transaction.
- **Affected files:** `internal/roadmap/parse.go:81-93`; `internal/services/roadmaps/analyze.go:273`; `internal/services/roadmaps/confirm.go:237`.
- **Expected outcome:** O(size + topics), and no CPU-heavy work while the writer is held.
- **Suggested implementation:** add `type Lines struct{…}` with `NewLines(src)` (normalise and compute line starts once) and `Slice(start, end)`. Compute every `source.md` body before `WithTx`. Optionally add a `limits.max_topics_per_import` cap.
- **Required regression tests:** `Outline` over 50 k headings in under 1 s; equality test `NewLines(src).Slice(a,b) == Slice(src,a,b)` for random ranges; `Confirm` benchmark.
- **Acceptance criteria:**
  - [x] Results are byte-identical to the old `Slice`.
  - [x] The benchmark improves by ≥ 10×.
- **Depends on:** none.

### - [x] CR-17 — Bound and cache the re-import diff guesses
- **Problem:** fuzzy matching runs Levenshtein over every new × gone pair on each preview render; 3 k × 3 k takes ~20 s.
- **Affected files:** `internal/services/roadmaps/diff.go:103-147`; `internal/httpserver/handlers_roadmaps.go:357`; `import_drafts.diff` column (exists, unused).
- **Expected outcome:** a diff render finishes in under 1 s for large inputs.
- **Suggested implementation:**
  - Skip a pair when `min(len)/max(len) < 0.6`.
  - Cap compared runes at 200.
  - Skip guessing entirely when pairs exceed 250 k, and show a note.
  - Cache the computed diff in `import_drafts.diff`, keyed by draft content + rule + checked items.
- **Required regression tests:** `diffTopics` with 3000 × 3000 → under 1 s; the existing diff tests stay green.
- **Acceptance criteria:**
  - [x] Guess quality is unchanged on the existing fixtures.
- **Depends on:** none.

### - [x] CR-18 — Rebuild must survive copied topic folders
- **Problem:** two folders with the same `stable_key` in their manifest or result make rebuild fail with `UNIQUE(roadmap_id, stable_key)`.
- **Affected files:** `internal/services/rebuild/rebuild.go:243-275`.
- **Expected outcome:** rebuild completes with a warning for the duplicate.
- **Suggested implementation:** track used keys per roadmap; on a clash, use `fsx.HashString("rebuild:"+dir)[:16]` and append a warning.
- **Required regression tests:** `topics/02-http` and `topics/02-http-bak` with the same manifest → success, two topics, one warning.
- **Acceptance criteria:**
  - [x] Test passes.
  - [x] The CLI prints the warning.
- **Depends on:** none.
- **Done (2026-11-14):** the clash is checked in the suggested-topic branch (the only path that can reuse a key); the copy keeps its original key for manifest/result checks, so its sets and attempts are recorded. `TestRebuildToleratesCopiedFolder`.

### - [x] CR-19 — Persist the selection rule so rebuild can reproduce topics
- **Problem:** rebuild always applies `deepest` and puts unmatched topics in the first roadmap, which distorts roadmaps imported with chapters, items or level rules.
- **Affected files:** `internal/services/rebuild/rebuild.go:152,307-318`; `internal/services/roadmaps/confirm.go` (to write the rule file).
- **Expected outcome:** after a rebuild, topic keys and roadmap membership equal the originals.
- **Suggested implementation:**
  - At Confirm, write `roadmaps/<slug>/rule.json` (`WriteAtomic`) holding the rule and the chapter ranges, or a per-topic `topic.json` with key, roadmap slug and range.
  - Rebuild reads it, falling back to `deepest`, and chooses the fallback roadmap per folder (from the `roadmaps/<slug>` that the topic's `source.md` came from).
- **Required regression tests:** confirm a chapters-rule import → delete the DB → rebuild → keys and roadmaps match; legacy roadmap without `rule.json` → current behaviour plus a warning.
- **Phase 8 (TDD §13):** the rule file must also cover the `tree` rule, and rebuild must restore `topics.parent_id` (parent = nearest chosen ancestor heading); add a tree-rule case to the regression test.
- **Acceptance criteria:**
  - [x] Both tests pass.
  - [x] The TDD rebuild section is updated.
- **Depends on:** CR-06 (numbering helper reused by rebuild), CR-18.
- **Done (2026-11-10, R5):** per-revision `roadmaps/<slug>/rev-NNN.choice.json` (rule + excluded keys) instead of one `rule.json`, because the rule can change on re-import. `TestRebuildKeepsSelectionRule` (level rule with an exclusion, then a chapters re-import); legacy case in `TestRebuildFromFiles`. Not done: per-folder fallback roadmap for unmatched topics (still the first roadmap); `tree` + `parent_id` left to T8.3.

### - [x] CR-20 — Surface htmx errors and recover from a stale CSRF token
- **Problem:** responses not in 2xx/409/413/422 are neither swapped nor shown. After a server restart every htmx POST silently returns 403.
- **Affected files:** `internal/ui/static/app.js`; `internal/ui/templates/layout.html:6` (add an alert container); optionally `internal/httpserver/middleware.go` (send a distinguishable 403 body or header, e.g. `HX-Trigger: csrf-stale`).
- **Expected outcome:** the user always sees feedback; a stale token leads to an automatic reload.
- **Suggested implementation:** in `app.js`, `document.body.addEventListener("htmx:responseError", …)` and `"htmx:sendError"`: on a 403 CSRF failure, `location.reload()`; otherwise write a Persian message with `textContent` into `<div id="flash" role="alert">`.
- **Required regression tests:** template test: the layout contains `#flash` and `app.js` registers both listeners. Browser or acceptance test: an htmx POST with a wrong token reloads the page or shows the alert.
- **Acceptance criteria:**
  - [x] Manual check (Playwright, stale token simulated): restart the server with a tab open, click an action → page reloads and the action works.
- **Depends on:** none.

### - [x] CR-21 — Upgrade `golang.org/x/net` and run govulncheck
- **Problem:** the indirect `x/net v0.26.0` (used by bluemonday's tokenizer) predates fixes such as GO-2025-3595.
- **Affected files:** `go.mod:24`, `go.sum`; `PROGRESS.md` (record the `make vuln` result).
- **Expected outcome:** current `x/net`, and a clean govulncheck report recorded.
- **Suggested implementation:** `go get golang.org/x/net@latest && go mod tidy`; `make vuln` with network access; also upgrade other modules if govulncheck reports anything reachable.
- **Required regression tests:** the existing `render` XSS corpus, plus a payload from CVE-2025-22872 (unquoted attribute ending in `/`).
- **Acceptance criteria:**
  - [x] `govulncheck ./...` reports no reachable vulnerabilities.
  - [x] The output is pasted into `PROGRESS.md`.
- **Depends on:** none. Unblocks the govulncheck CI step in CR-58.

---

## P3 — Low

### - [x] CR-22 — Fix process-group kill timers (Unix)
- **Problem:** `Kill` arms a SIGKILL timer that is never stopped (risk of killing a reused pgid). `release()` sends SIGKILL immediately, so grandchildren get no grace period.
- **Affected files:** `internal/ai/procgroup/procgroup_unix.go:26-46`; `procgroup_test.go`.
- **Expected outcome:** SIGTERM, a single grace timer, then SIGKILL; nothing is signalled after the group is known to be gone.
- **Suggested implementation:** store `*time.Timer` on `Group`; `release` stops it; after a clean leader exit, send SIGTERM and arm one timer instead of an immediate SIGKILL; make `Kill` idempotent.
- **Required regression tests:** a grandchild trapping SIGTERM gets ≥ 1 s before SIGKILL; a spy kill function records no signal 3 s after a successful `Close`.
- **Acceptance criteria:**
  - [x] Existing procgroup tests stay green.
- **Depends on:** coordinate with CR-02.

### - [x] CR-23 — Handle SIGHUP in `serve` and `doctor`
- **Problem:** closing the terminal kills the hub without cancellation; AI children in their own group keep running.
- **Affected files:** `cmd/hub/main.go:100,266` (plus a Unix-only file for the signal list).
- **Expected outcome:** SIGHUP triggers the same graceful shutdown as SIGTERM.
- **Suggested implementation:** a `shutdownSignals` var with `os.Interrupt, syscall.SIGTERM, syscall.SIGHUP` on Unix and without SIGHUP on Windows; optionally `SysProcAttr.Pdeathsig = SIGKILL` on Linux.
- **Required regression tests:** subprocess test: start `hub serve` with a slow fake job, send SIGHUP → process exits, job is `failed/interrupted`, the child process is gone.
- **Acceptance criteria:**
  - [x] Test passes on Linux.
- **Depends on:** CR-44 (testable exit path).

### - [x] CR-24 — Do not ignore Windows Job Object attach errors
- **Problem:** errors from `OpenProcess`/`AssignProcessToJobObject` are discarded, so tree-kill silently degrades.
- **Affected files:** `internal/ai/procgroup/procgroup_windows.go:38-49`.
- **Expected outcome:** `Start` fails (and kills the child) if attaching fails, or the failure is at least logged.
- **Suggested implementation:** return a wrapped error; the caller maps it to `tool_error`.
- **Required regression tests:** Windows-only: force failure with a closed job handle → `Start` returns an error and no process remains.
- **Acceptance criteria:**
  - [x] Test runs in Windows CI.
- **Depends on:** CR-58.

### - [x] CR-25 — Unique log directories for parallel AI runs
- **Problem:** `.app/logs/jobs/<job>/<ns>-<task>` can collide between parallel evaluation steps.
- **Affected files:** `internal/ai/antigravity/adapter.go:327-338`.
- **Expected outcome:** each run gets its own directory.
- **Suggested implementation:** include `req.Step` (validated with `fsx.ValidateSegment`) and a short random suffix in the name.
- **Required regression tests:** two runs with an injected fixed clock and the same job and task → two directories, both succeed.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-26 — Respect cancellation before starting and before retrying
- **Problem:** `Run(cancelledCtx)` returns `ErrToolFailed`; `WatchValid` starts a second attempt after a cancel.
- **Affected files:** `internal/ai/antigravity/adapter.go:126-191`; `internal/ai/retry.go:34`.
- **Expected outcome:** `ErrCanceled`/`ErrTimeout` with no process and no log directory.
- **Suggested implementation:** an early `if err := ctx.Err(); err != nil { return nil, mapCtxErr(err) }` in `Run` and before the retry.
- **Required regression tests:** `Run(cancelled)` → `errors.Is(err, ai.ErrCanceled)`; `WatchValid` with a cancel after the first invalid output → exactly 1 adapter call.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** none.

### - [x] CR-27 — Bound stderr and NDJSON line buffers
- **Problem:** stderr is an unbounded `bytes.Buffer`; `ReadBytes('\n')` has no line limit.
- **Affected files:** `internal/ai/antigravity/adapter.go:179,262-264`; `internal/ai/antigravity/stream.go:81`.
- **Expected outcome:** memory stays bounded for any CLI output.
- **Suggested implementation:** a tail ring buffer for stderr (64 KB); a per-line cap of 16 MB → `invalid_output`.
- **Required regression tests:** a fake CLI writes 100 MB to stderr → bounded allocation (`testing.AllocsPerRun` or a measurement); an over-long line → `invalid_output`.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** CR-02 (the same reader code changes).

### - [x] CR-28 — Truncate strings on rune boundaries
- **Problem:** byte slicing splits Persian UTF-8 in error messages and retry notes.
- **Affected files:** `internal/ai/retry.go:28-29`; `internal/ai/antigravity/stream.go:95-96`.
- **Expected outcome:** truncated strings are always valid UTF-8.
- **Suggested implementation:** a helper `truncateRunes(s, maxBytes)` that steps back to `utf8.RuneStart`.
- **Required regression tests:** for every byte length of a Persian string, the result is `utf8.ValidString`.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** none.

### - [x] CR-29 — Narrow the error-classification input
- **Problem:** pattern matching scans the whole stderr, so generic words produce wrong `rate_limited`/`auth_required` codes.
- **Affected files:** `internal/ai/antigravity/stream.go:63-88`; `adapter.go:296-308`.
- **Expected outcome:** classification uses `res.Error` first, then only the last lines of stderr.
- **Suggested implementation:** run `classify(res.Error)`; if that is empty, `classify(lastLines(stderr, 20))`.
- **Required regression tests:** stderr with an early "quota project" debug line followed by a crash → `tool_error`; a real "rate limit" final line → `rate_limited`.
- **Acceptance criteria:**
  - [x] Existing classification tests stay green.
- **Depends on:** CR-27.

### - [x] CR-30 — Align AI output schemas with downstream limits; enforce `max_lesson_bytes`
- **Problem:** AI schemas lack the length and count limits of `manifest`/`rubric`, which wastes retries; `limits.max_lesson_bytes` is never used.
- **Affected files:** `internal/schema/ai-*.schema.json`; `internal/schema/rubric.schema.json`; `internal/schema/manifest.schema.json`; `internal/services/lessons/lessons.go` (`Validate`); `cmd/hub/main.go` (pass the limit).
- **Expected outcome:** anything the AI schema accepts, `Build` accepts; oversized lessons are rejected.
- **Suggested implementation:** copy the `maxLength`/`maxItems`/`minLength` limits; add a `MaxBytes` field to `lessons.Service` and check it in `Validate`.
- **Required regression tests:** a schema-consistency test comparing limits field by field; a lesson over the cap → `invalid_output`.
- **Acceptance criteria:**
  - [x] Tests pass.
  - [x] No config option is left without a consumer (grep).
- **Depends on:** none.

### - [x] CR-31 — Include the adapter name in the evaluation retry fingerprint
- **Problem:** after switching between tools with the same (empty) model, a retry reuses another tool's staged results.
- **Affected files:** `internal/services/evaluation/evaluation.go:158-166`.
- **Expected outcome:** a different adapter means a different fingerprint, so no reuse.
- **Suggested implementation:** `fp.WriteString(s.Adapter.Name() + "\x00")`.
- **Required regression tests:** fail under fake adapter "a", switch to "b", retry → every step re-runs.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** consider together with CR-42.

### - [x] CR-32 — Check staged evaluation outputs against the current pick
- **Problem:** the commit ignores `out.ExerciseID` and `out.AnswerSHA256`.
- **Affected files:** `internal/services/evaluation/commit.go:96-111`.
- **Expected outcome:** a mismatch fails the commit with `ErrInvalidState`.
- **Suggested implementation:** a two-line guard before use.
- **Required regression tests:** tamper with a staged output's SHA → commit fails and no files are written.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-33 — Undo on panic in commits; recover panics in evaluation step goroutines
- **Problem:** undo runs only on a returned error; a panic in a `wg.Go` step crashes the server.
- **Affected files:** `internal/services/lessons/lessons.go:330-332`; `internal/services/exercises/exercises.go:261-347`; `internal/services/evaluation/commit.go:166-231`; `internal/services/evaluation/evaluation.go:205-210`.
- **Expected outcome:** a panic leaves no orphan files and fails only the job.
- **Suggested implementation:** a `committed` flag plus `defer func(){ if !committed { undo() } }()`; inside `wg.Go`, `defer func(){ if p := recover(); p != nil { once.Do(func(){ first = fmt.Errorf("panic: %v", p) }) } }()`.
- **Required regression tests:** inject a panic into a step → job `failed`, server alive; inject a panic into the tx closure → no files remain.
- **Acceptance criteria:**
  - [x] Tests pass under `-race`.
- **Depends on:** CR-03 (the journal covers crashes that undo cannot).

### - [x] CR-34 — Fsync directories after create or rename; sweep stale temp files
- **Problem:** directory entries are not fsynced; `.tmp-*` leftovers from `WriteAtomic` are never removed.
- **Affected files:** `internal/fsx/writenew.go:43,91-107`; `internal/services/maintenance/maintenance.go`.
- **Expected outcome:** durable create and rename on Unix; no tmp files older than 1 h.
- **Suggested implementation:** a `syncDir(rel)` helper (no-op on Windows), called after `WriteNew`, `WriteAtomic` and `Link`; maintenance walks the known lesson and topic directories for `.tmp-*` older than 1 h.
- **Required regression tests:** a directory-sync spy is called; maintenance removes an old tmp file and keeps a fresh one.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** CR-07.

### - [x] CR-35 — Bound answer-file reads
- **Problem:** after a `Stat` check, the whole file is read into memory.
- **Affected files:** `internal/services/topics/select.go:40-66`.
- **Expected outcome:** at most `max_answer_bytes + 1` bytes are read.
- **Suggested implementation:** open, then `io.ReadAll(io.LimitReader(f, max+1))`.
- **Required regression tests:** a file larger than the cap → `Review`, with allocation bounded (an injected reader).
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** CR-09 (same selection data).

### - [x] CR-36 — Make the daily backup atomic
- **Problem:** an interrupted `VACUUM INTO` leaves a 0-byte `app-DATE.db`, which blocks that day's backup and pushes a real one out of the rotation.
- **Affected files:** `internal/services/maintenance/maintenance.go:90-119`.
- **Expected outcome:** only complete backups carry the final name.
- **Suggested implementation:** remove any stale `.tmp`, run `VACUUM INTO app-DATE.db.tmp`, rename on success, remove on failure; ignore 0-byte files in the exists and rotation checks.
- **Required regression tests:** `Run` with a cancelled ctx → no `app-*.db`; a second run the same day → a non-empty backup exists.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** none.

### - [x] CR-37 — Retry `Recover` instead of stopping the runner
- **Problem:** if `Recover` fails at startup, `Run` returns and jobs never execute, while the UI still enqueues them.
- **Affected files:** `internal/jobs/runner.go:214-219`; `cmd/hub/main.go:346-351`.
- **Expected outcome:** the runner keeps trying with backoff (or `serve` exits with an error).
- **Suggested implementation:** a loop with exponential backoff up to 30 s, honouring ctx; log every failure.
- **Required regression tests:** hold `BEGIN IMMEDIATE` on a second connection, start `Run`, release after 6 s → a queued job runs.
- **Acceptance criteria:**
  - [x] Test passes under `-race`.
- **Depends on:** none.

### - [x] CR-38 — Retry the final job-status write
- **Problem:** if the final `UPDATE` fails, the job stays `running`; after a restart it becomes `failed` even if its commit succeeded.
- **Affected files:** `internal/jobs/runner.go:318-325`.
- **Expected outcome:** the final status always lands, or the failure is visible.
- **Suggested implementation:** 5 retries with backoff on the `WithoutCancel` ctx; if all fail, keep an in-memory override that `Get` returns.
- **Required regression tests:** an injected writer failing twice → status recorded.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-39 — Lock `hub migrate`; refuse databases newer than the binary
- **Problem:** `migrate` ignores `hub.lock`; `migrateTo` treats `current > target` as up to date.
- **Affected files:** `cmd/hub/main.go:131-160`; `internal/store/db.go:136-160`.
- **Expected outcome:** `migrate` refuses while `serve` runs; an older binary refuses a newer schema with a clear message.
- **Suggested implementation:** reuse the flock code from `runRebuild`; `if current > target { return fmt.Errorf("database schema v%d is newer than this hub (v%d)", …) }`.
- **Required regression tests:** `user_version=99` → `Open` fails; `migrate` with the lock held → exit 1.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** CR-44 (exit codes).

### - [x] CR-40 — Tighten config validation
- **Problem:** integer durations are read as nanoseconds; zero or negative timeouts are accepted; `log_retention_days <= 0` purges everything; a missing `--config` file is ignored; unknown keys are ignored.
- **Affected files:** `internal/config/config.go:55-63,143-222`; `internal/config/config_test.go`.
- **Expected outcome:** invalid configurations fail fast with a clear message.
- **Suggested implementation:**
  - Require every timeout ≥ 1 s (or 0 only where explicitly documented as "disabled").
  - Require `LogRetentionDays >= 1`.
  - Error if an explicit `--config` file does not exist.
  - `md, err := toml.DecodeFile(...)`; if `len(md.Undecoded()) > 0`, return an error that lists the keys.
- **Required regression tests:** one table case per rule.
- **Acceptance criteria:**
  - [x] `config` coverage ≥ 80 %.
  - [x] `INSTALL.md` lists the valid ranges.
- **Depends on:** none.

### - [x] CR-41 — Resolve the default config location (code vs TDD)
- **Problem:** `DefaultConfigPath()` is unused; the TDD says config lives in `%APPDATA%\LearningHub\config.toml`.
- **Affected files:** `internal/config/config.go:130-141`; `cmd/hub/main.go` (Load calls); `technical-design-document.md:95,1307,1518`; `INSTALL.md`.
- **Expected outcome:** code and docs agree.
- **Suggested implementation:** either load `DefaultConfigPath()` when `--config` is absent and the file exists (preferred by the TDD R9 rationale), or delete the function and update the TDD.
- **Required regression tests:** `APPDATA` (or `HOME`) pointed at a temp dir containing `config.toml` → `Load("")` applies it (if option 1 is chosen).
- **Acceptance criteria:**
  - [x] The decision is recorded in `PROGRESS.md`.
  - [x] Docs are updated.
- **Depends on:** CR-40.

### - [x] CR-42 — Make the adapter switch atomic with respect to jobs
- **Problem:** the check for active jobs and `Switch.Set` race with `Enqueue`.
- **Affected files:** `internal/httpserver/handlers_settings.go:120-151`; `internal/ai/switch.go`; `internal/jobs/runner.go` (Enqueue).
- **Expected outcome:** a job always runs with the adapter it recorded.
- **Suggested implementation (preferred):** capture the adapter per job. At claim time, store `adapter` in `jobs` and resolve `Switch.Get(name)` inside the handler, instead of reading the global current adapter. Alternative: perform the busy check and `Set` inside the runner's enqueue serialisation (a `Runner.WithIdle(func() error)`).
- **Required regression tests:** concurrent enqueue and switch with a barrier under `-race` → the recorded adapter equals the adapter that ran.
- **Acceptance criteria:**
  - [x] Test passes.
  - [x] The comment in `switch.go:21` is updated.
- **Depends on:** CR-31.

### - [x] CR-43 — `hub doctor` and settings messages follow the selected adapter; doctor writes via `fsx`
- **Problem:** doctor probes `cfg.Adapter.Kind`/`cfg.Adapter.Model`, not the saved selection; the model warning hard-codes `agy`; the `.doctor_test` file is written with `os.WriteFile` and can overwrite a user file.
- **Affected files:** `cmd/hub/main.go:80-129`; `internal/httpserver/handlers_settings.go:50-56`.
- **Expected outcome:** doctor reports on the tool the UI will use, with correct wording, and never overwrites files.
- **Suggested implementation:**
  - Open the DB read-only (`mode=ro`) and read `SavedAdapter`, falling back to the config.
  - Use the selected tool's model.
  - Build the message from `Adapter.Name()` and the matching TOML section.
  - [x] Use `fsx.WriteNew` with a random name, then remove it. (done in R10; adapter-selection parts still open)
- **Required regression tests:** `meta.adapter_kind='claude'` → doctor probes `claude`; a message test for each adapter; an existing `.doctor_test` is not modified.
- **Acceptance criteria:**
  - [x] Tests pass.
  - [x] `PROGRESS.md:210` caveat removed.
- **Depends on:** none.

### - [x] CR-44 — Non-zero exit status on fatal `serve` errors
- **Problem:** several fatal startup paths `return` from `runServe`, so the process exits 0.
- **Affected files:** `cmd/hub/main.go:220-372`.
- **Expected outcome:** exit 1 after the deferred cleanup.
- **Suggested implementation:** `func runServe(args) error`; `main` calls `os.Exit(1)` on a non-nil result, after `runServe` has returned (so its defers have run).
- **Required regression tests:** subprocess test: port 8787 occupied (use a custom `--config` with a free port that the test binds first) → exit status 1.
- **Acceptance criteria:**
  - [x] Test passes.
  - [x] `cmd/hub` has at least one test file.
- **Depends on:** none.

### - [x] CR-45 — Full page on htmx history restore for `/topics`
- **Problem:** a history-cache miss returns the fragment, which replaces `<body>`.
- **Affected files:** `internal/httpserver/handlers_topics.go:39-42` (or `internal/ui/templates/layout.html:6`).
- **Expected outcome:** Back navigation always shows the full page.
- **Suggested implementation:** `if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true"`; or add `"refreshOnHistoryMiss":true` to the htmx config.
- **Required regression tests:** request with both headers → the response contains `<header`.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-46 — Draft form: do not post on text-input `change`
- **Problem:** blur on chapter-title inputs posts and swaps the form, which loses focus and races the merge buttons.
- **Affected files:** `internal/ui/templates/draft.html:20-43`; `internal/ui/static/app.js`.
- **Expected outcome:** only the rule select and the checkboxes trigger live updates; title edits are submitted explicitly.
- **Suggested implementation:** a delegated `change` listener in `app.js` that calls `htmx.trigger(form, "selection-change")` only for `select` and checkbox targets; set `hx-trigger="selection-change"`; give inputs stable `id`s.
- **Required regression tests:** browser test: tabbing between titles keeps focus and value; title edit + merge → N−1 chapters with the edited title.
- **Acceptance criteria:**
  - [x] Manual check recorded.
- **Depends on:** CR-20 (shared `app.js` changes).

### - [x] CR-47 — Copy button restores its original label
- **Problem:** a second click within 1.5 s saves "کپی شد" as the original label.
- **Affected files:** `internal/ui/static/app.js:5,14`.
- **Expected outcome:** the label always returns to the original.
- **Suggested implementation:** `btn.dataset.label ??= btn.textContent;` and restore from `dataset.label`.
- **Required regression tests:** a browser or DOM test with two quick clicks.
- **Acceptance criteria:**
  - [x] Manual check.
- **Depends on:** none.

### - [x] CR-48 — Add CORP and remove the side effect from `GET /settings`
- **Problem:** without `Cross-Origin-Resource-Policy`, cross-site pages can embed `/files/{id}`; a cross-site `GET /settings` spawns the AI probe.
- **Affected files:** `internal/httpserver/middleware.go:57-62`; `internal/httpserver/handlers_settings.go:62-95`.
- **Expected outcome:** cross-origin subresource loads are blocked; the probe runs only on an explicit POST (or same-origin navigation).
- **Suggested implementation:** set `Cross-Origin-Resource-Policy: same-origin`; refuse GETs with `Sec-Fetch-Site: cross-site` unless `Sec-Fetch-Dest: document`; show the "run doctor" button instead of auto-probing.
- **Required regression tests:** header assertion; a cross-site `GET /settings` does not call `Probe` (spy adapter).
- **Acceptance criteria:**
  - [x] Tests pass.
  - [x] The settings page still shows the cached result.
- **Depends on:** do together with CR-12.

### - [x] CR-49 — Ignore `?tab=` on `/topics/{id}`
- **Problem:** a manual `?tab=` renders a tab without its data.
- **Affected files:** `internal/httpserver/handlers_panel.go:59`.
- **Expected outcome:** `showTopic` always renders the lesson tab.
- **Suggested implementation:** pass `""` instead of `tabOf(r)`.
- **Required regression tests:** `GET /topics/1?tab=reports` → lesson tab content.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-50 — Rebuild validates `report_file` and warns instead of aborting
- **Problem:** `report_file` from disk is joined without validation; some inconsistencies (and unsupported folder names) abort the whole rebuild.
- **Affected files:** `internal/services/rebuild/rebuild.go:574-581` (and the folder walk); `internal/schema/result.schema.json:63`.
- **Expected outcome:** bad entries are skipped with warnings, and rebuild completes.
- **Suggested implementation:** require `report_file == path.Base(report_file)` and `fsx.ValidateSegment`; add a `pattern` to the schema; turn "exercise not in manifest" into a warning; skip folders that fail `ValidateRelPath` (shared helper with CR-04).
- **Required regression tests:** `report_file: "../x.md"` → a warning; a folder named `x?` → a warning; rebuild succeeds.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** CR-04.

### - [x] CR-51 — Fold invisible format characters in `Normalize`
- **Problem:** ZWSP, ZWJ, LRM/RLM and embedded BOM change stable keys and slip past the title checks.
- **Affected files:** `internal/roadmap/stablekey.go:15-34`; `internal/roadmap/parse.go:160`; `internal/roadmap/chapters.go` (empty-title check).
- **Expected outcome:** visually identical titles get identical keys.
- **Suggested implementation:** drop `unicode.Is(unicode.Cf, r)` characters except ZWNJ. On the next re-import, match old keys by recomputing them with the legacy normaliser, to avoid archiving existing topics.
- **Required regression tests:** `Normalize("Go\u200fLang") == Normalize("GoLang")`; a chapter title made only of U+200B is rejected; a re-import of an existing roadmap whose titles contain RLM archives nothing.
- **Acceptance criteria:**
  - [x] Golden tests checked (no non-ZWNJ format characters present in golden inputs; existing golden outputs remain byte-identical), with a note in `PROGRESS.md`.
- **Depends on:** none.

### - [x] CR-52 — Sync: guard updates, re-verify moves, ignore empty-file matches
- **Problem:** Scan writes stale observations unconditionally; ApplyMoves does not re-check hashes; empty files can match as moves.
- **Affected files:** `internal/services/syncsvc/syncsvc.go:133-144,226-260,381-390`.
- **Expected outcome:** no stale overwrite, no move applied to a changed file, no empty-file matching.
- **Suggested implementation:** `UPDATE … WHERE id=? AND rel_path=? AND sha256=?`; recompute the target hash (or header) in ApplyMoves; skip `sha256("")` in matching.
- **Required regression tests:** change the target between Scan and Apply → refused; an empty missing file and an empty new file → no proposal.
- **Acceptance criteria:**
  - [x] Tests pass.
- **Depends on:** CR-04.

### - [x] CR-53 — One timestamp format per attempt
- **Problem:** `started_at` has millisecond precision; `finished_at` uses RFC 3339 seconds.
- **Affected files:** `internal/services/evaluation/commit.go:64-72`.
- **Expected outcome:** both use `2006-01-02T15:04:05.000Z` in UTC.
- **Suggested implementation:** a shared `timefmt` constant used for both values.
- **Required regression tests:** `result.json` timestamps match one regex.
- **Acceptance criteria:**
  - [x] Test passes.
- **Depends on:** none.

### - [x] CR-54 — Fix flaky cancel tests in `internal/jobs`
- **Problem:** the tests check work and staging cleanup immediately after the status changes, but cleanup happens after the status write.
- **Affected files:** `internal/jobs/cancel_test.go:74-85,163-172`.
- **Expected outcome:** deterministic tests.
- **Suggested implementation:** poll until the directories are gone, with a 5 s deadline.
- **Required regression tests:** `go test -race -count=200 ./internal/jobs` green.
- **Acceptance criteria:**
  - [x] 200 iterations pass.
- **Depends on:** none.

### - [x] CR-55 — gofmt, dead code and the reserved-name list in `fsx`
- **Problem:** three files are not gofmt-clean; `validSegmentRegex` is unused; there is a no-op `if`; the reserved-name list is incomplete.
- **Affected files:** `internal/fsx/fsx_test.go`, `internal/fsx/root.go`, `internal/fsx/safename.go:25-63`; `Makefile` (test target).
- **Expected outcome:** clean formatting, no dead code, full reserved list (`CONIN$`, `CONOUT$`, `COM0`, `LPT0`, superscript ¹²³ variants).
- **Suggested implementation:** `gofmt -w`; delete the dead code; extend the list; add `test -z "$(gofmt -l .)"` to `make test`.
- **Required regression tests:** a reserved-name table test; the `make test` gofmt gate.
- **Acceptance criteria:**
  - [x] `gofmt -l .` is empty.
  - [x] Tests pass.
- **Depends on:** none.

### - [x] CR-56 — Reproducible release artifacts
- **Problem:** `dist/hub` and `dist/hub.exe` were built from `ceae190+dirty` (T6.8), not HEAD; `dist/INSTALL.md` is outdated.
- **Affected files:** `Makefile` (release target), `cmd/hub/main.go` (`version` output), `dist/`.
- **Expected outcome:** release binaries always match a clean commit, and `hub version` prints the revision.
- **Suggested implementation:** in `make release`, fail if `git status --porcelain` is non-empty; print `debug.ReadBuildInfo()` `vcs.revision`/`vcs.modified` in `hub version`; rebuild `dist/` after the Phase 1 fixes.
- **Required regression tests:** a release-script check that `go version -m dist/hub` shows no `+dirty` and the revision equals `git rev-parse HEAD`.
- **Acceptance criteria:**
  - [x] `dist/` is rebuilt from a clean tree.
  - [x] `diff INSTALL.md dist/INSTALL.md` is empty.
- **Depends on:** Phase 1 (CR-01 … CR-04) completed first.

### - [x] CR-57 — Update outdated and contradictory documentation
- **Problem:** `AGENTS.md`/`GEMINI.md` are Antigravity-only and do not point to open review findings; `implementation-strategy-report.md` describes 6 phases and only `agy`; `skills/answer-evaluator/SKILL.md:7,20` names `inputs/answer`; the TDD describes journal recovery and tmp+link writes as if implemented; `PROGRESS.md` says "complete / 100% green" while acceptance items are open; there is no recovery runbook.
- **Affected files:** `AGENTS.md`, `GEMINI.md`, `PROGRESS.md`, `implementation-strategy-report.md`, `technical-design-document.md`, `skills/answer-evaluator/SKILL.md`, `INSTALL.md`.
- **Expected outcome:** the docs match the code, and the continuity protocol includes "read `CODE_REVIEW_TODO.md` for open findings".
- **Suggested implementation:**
  - Edit each file.
  - Bump the `answer-evaluator` skill version. Note that `skills.Install` never overwrites user copies, so document how users get the update.
  - Add a short "Recovering from a stuck commit" section to `INSTALL.md` until CR-03/CR-05 ship.
- **Required regression tests:** `skills_test`: every `inputs/...` path mentioned in a SKILL.md exists in the composer whitelist.
- **Acceptance criteria:**
  - [x] Docs reviewed.
  - [x] The skills test passes.
- **Depends on:** decisions in CR-03, CR-07, CR-41.

### - [x] CR-58 — Close the critical test gaps and add CI
- **Problem:**
  - No tests for: crash recovery, suggestion → exercises, misbehaving children, hostile file names, pathological uploads, config edge cases, `cmd/hub`, SIGHUP, htmx error paths.
  - No Windows runtime tests and no CI configuration in the repository.
  - `config` (44.9 %), `ai` (53.2 %) and `topics` (54.5 %) have low coverage.
- **Affected files:** test files across the packages above; a new CI workflow (e.g. `.github/workflows/ci.yml` or the equivalent for your host); `Makefile`.
- **Expected outcome:** a CI matrix (ubuntu, windows) running `vet`, `gofmt`, `test -race`, `staticcheck`, `govulncheck`; regression tests for every CR task.
- **Suggested implementation:**
  - Add the tests listed in each task.
  - Add a crash-injection hook (an unexported package variable called right before `WithTx` in each commit) for CR-03/CR-05 tests.
  - Windows jobs for CR-13, CR-14, CR-24.
  - Add `make lint` (gofmt + staticcheck) and `make vuln` to CI.
- **Required regression tests:** this task is the test suite itself.
- **Acceptance criteria:**
  - [x] CI is green on Linux and Windows.
  - [x] Coverage ≥ 70 % for `config` (86.3 %), `ai` (78.0 %), `topics` (86.2 %).
  - [x] Every CR task's tests are in CI.
- **Depends on:** CR-21 (for a green govulncheck). Grows with each task.
- **Done (2026-11-15):** Added comprehensive unit test suites in `internal/services/topics` (`panel_test.go`, `attempts_exercises_test.go`) covering `Attempts`, `AttemptItems`, `Sets`, `Exercises`, `File`, `AnswerStatus`, `Scope`, `Panel`, `refs`, and `SuggestionTopic`, raising `topics` package coverage from 57.8% to 86.2%; added tests for `IsAllowedInput` and `ReadSource` in `internal/ai/prompt` raising coverage to 84.3%; added test coverage for error and edge cases in `internal/ai/procgroup` raising coverage to 84.2%; added `make lint` target to `Makefile` with gofmt, vet, and staticcheck; configured multi-platform GitHub Actions CI matrix in `.github/workflows/ci.yml` running across `ubuntu-latest` and `windows-latest` with gofmt, vet, test, `-race`, `make lint`, and `make vuln`.

### - [x] CR-59 — Provide `favicon.ico` or 204 handler to clear browser console 404
- **Problem:** Browser requests `/favicon.ico` and receives 404 Not Found, logging an error in Chrome Developer Tools console.
- **Affected files:** `internal/httpserver/server.go`, `internal/ui/templates/layout.html`, or `internal/ui/static/`.
- **Expected outcome:** Browsers loading any page encounter zero 404 console errors for favicon.
- **Acceptance criteria:**
  - [x] Loading `/favicon.ico` returns 200 (with valid SVG/ICO) or 204 No Content.
  - [x] Chrome console logs 0 errors on clean load.

### - [x] CR-60 — Improve search empty state UX and group title matching on `/topics`
- **Problem:**
  - When `?q=` matches 0 topics, the page outputs `0 موضوع یافت شد` and displays the "ورود نقشه راه جدید" (New Roadmap) button as if the library is empty, confusing users.
  - Search only queries `topics.title_norm`; it does not match roadmap group/phase names (e.g. searching "Recursion" misses topics inside "Phase 1 — Math, Complexity & Recursion").
- **Affected files:** `internal/services/topics/list.go`, `internal/ui/templates/topics.html`.
- **Expected outcome:** Clear "هیچ موضوعی با این مشخصات یافت نشد" message when filtered count is 0 while total topics > 0; optionally match group names.
- **Acceptance criteria:**
  - [x] `topics.html` renders a distinct empty search result message instead of the initial setup state.
  - [x] Test covers empty search result display.

### - [x] CR-61 — BiDi isolation and formatting in Persian RTL interface
- **Problem:** Multiple places where English identifiers, technical flags, and punctuation are mixed with Persian text produce visual scrambling:
  - Outdated skills list in `settings.html`: `:chapter-detector 1.0.0 ← 2.0.0`
  - Technical flags in `settings.html`: inverted parentheses `( --json-schema )` and broken `--dangerously-skip-permissions`
  - Draft preview heading in `draft.html`: `persian.md :پیش‌نمایش ورود`
  - Privacy ack date in `settings.html`: raw UTC ISO timestamp instead of localized date
  - Markdown bullet points with operators in `source.md`: `var و :=` reordered as `=: و var`
- **Affected files:** `internal/ui/templates/settings.html`, `internal/ui/templates/draft.html`, `internal/ui/static/app.css`, `internal/render/render.go`.
- **Expected outcome:** English tokens and punctuation isolated with `<bdi>` or `dir="ltr"` and formatted correctly.
- **Acceptance criteria:**
  - [x] All English/technical phrases in Persian text use `<bdi>` or `dir="ltr"`.
  - [x] Visual verification in Chrome shows no inverted punctuation or scrambled token orders.

### - [x] CR-62 — Mobile responsive layout fixes for `/settings` (390px)
- **Problem:** At 390px viewport width, the AI adapter `<select>` and "ذخیره" submit button wrap onto separate lines awkwardly, and definition list `<dl>` elements have irregular alignment.
- **Affected files:** `internal/ui/static/app.css`, `internal/ui/templates/settings.html`.
- **Expected outcome:** Clean vertical or horizontal stacking without awkward overflow or misaligned keys.
- **Acceptance criteria:**
  - [x] Settings page renders smoothly at 390px width without awkward wraps.

### - [x] CR-63 — Roadmap list on `/topics` is one endless column
- **Problem:** Every imported roadmap rendered as a full-width section with its whole topic tree expanded, one under another. With 5 roadmaps / 39 topics the page was ~2600px tall; reaching the last roadmap meant scrolling past every other tree, and there was no overview of what had been imported.
- **Affected files:** `internal/ui/templates/topics.html`, `internal/ui/static/app.css`, `internal/ui/static/app.js`.
- **Expected outcome:** Roadmaps appear side by side as short cards (title, progress, «ادامه یادگیری»); a card's topic list opens on demand and then takes the whole row.
- **Acceptance criteria:**
  - [x] Several roadmaps start as closed cards in a responsive grid (one column at 390px, no horizontal scroll).
  - [x] An opened card spans the row and stays open after reload (per browser, `localStorage.openRoadmaps`).
  - [x] A search, status filter, «نمایش بایگانی‌شده» or a lone roadmap renders the list open without touching the saved state.
  - [x] «باز/بستن همه» covers roadmap cards and groups.

### - [x] CR-64 — Roadmap cards follow-ups from the T15.1 review
- **Problem 1 (accessibility):** Every card's `<summary>` reads only «فهرست موضوعات». A screen-reader user tabbing through the page hears the same label once per roadmap, with no roadmap name, so the cards cannot be told apart by ear.
- **Problem 2 (saved state):** «باز/بستن همه» closes every `details` in `#topic-results`, groups included, and the `toggle` listener saves each group to `localStorage.closedGroups`. After one "close all", opening any card shows only folded group titles, and the groups the user had kept open are forgotten.
- **Affected files:** `internal/ui/templates/topics.html:66`, `internal/ui/static/app.js:7`, `internal/httpserver/server_test.go` (`TestRoadmapCards`, `TestTopicListDensity`).
- **Suggested implementation:**
  - `<summary>فهرست موضوعات<span class="sr-only"> <bdi>{{.Title}}</bdi></span></summary>` (`.sr-only` already exists in `app.css`).
  - In the toggle-all handler, open everything but close only the cards: `const sel = open ? "#topic-results details" : "#topic-results > .roadmap > details";`.
- **Acceptance criteria:**
  - [x] Each card's summary includes the roadmap title for screen readers (`TestRoadmapCards` checks it).
  - [x] "Close all" closes the roadmap cards and leaves `closedGroups` unchanged; "open all" still opens cards and groups (JS test in `TestTopicListDensity`, exit code 8 adjusted).

---

### - [x] CR-65 — A racy drill can be keyed as a fixed output (found in the T16.7 browser check)
- **Problem:** `RunProgram` calls a program `nondeterministic` only when its 5 runs differ. A real race that rarely shows up in 5 runs gets `kind = output`. Seen on «گوروتین‌ها»: `for … { go sendWelcomeEmail(u) }; fmt.Println("signup handler returned")` printed only the last line 5 times, so it was keyed `output`. The AI's own explanation says the goroutines may or may not print, so a learner who answers «خروجی ثابت نیست» is marked wrong, which teaches the opposite of the lesson.
- **Affected files:** `internal/services/evaluation/run.go` (`RunProgram`), `internal/services/drills/drills.go`, `skills/output-predictor/SKILL.md`.
- **Suggested implementation (pick the smallest that works):** vary the scheduler across runs (for example alternate `GOMAXPROCS=1` and `GOMAXPROCS=NumCPU`, and use more runs when the source has a `go` statement), and/or have the skill avoid programs whose output depends on goroutines racing with `main`'s exit, unless they are meant to be nondeterministic. The race detector is not an option, because it needs cgo.
- **Acceptance criteria:**
  - [x] A unit test with a `go f()` plus no-wait program, run in a loop, is never keyed `output`, or is dropped.
  - [x] Existing `TestRunProgram` cases stay green and `-count=3` is stable.
- **Done (2026-12-06):** when the source has a `go` statement, `RunProgram` builds one probe: the same `main.go` with `defer hubExitDelay();` inserted after main's brace (lines kept) plus a file that sleeps 1 s. If the probe's output (panic `+0x…` offsets stripped) or exit code differs from the plain runs, the kind is `nondeterministic`; a probe that fails to build or run proves nothing. `TestRunProgram` adds the unawaited-goroutine case (fails without the probe) and a WaitGroup-joined case that stays `output`. Skill `output-predictor` 1.0.1 warns against unawaited goroutines outside deliberately unstable drills. Limit: a goroutine that prints later than 1 s after main returns is still missed.

---

## Phase 18 review (2026-12-06) — found in the second product review

Fix these in **T18.6** (`PROGRESS.md`); design notes are in TDD §16.5. All five were found by reading the code, and none was reproduced at runtime.

### - [x] CR-66 — Batch cancel can cancel a job that has just started
- **Problem:** `cancelBatch` (`internal/httpserver/handlers_batch.go`) lists queued ids with `topics.BatchQueued` and then calls `Runner.Cancel` for each one. `Cancel` also cancels **running** jobs (`internal/jobs/runner.go:245`). A job claimed between the SELECT and its `Cancel` is killed, even though the page says running jobs are left alone. The code carries a `shortcut:` comment that admits this.
- **Fix:** `Runner.CancelQueued(ctx, id) (canceled bool, err error)` does `UPDATE jobs SET status = 'canceled', cancel_requested = 1, finished_at = … WHERE id = ? AND status = 'queued'`. `cancelBatch` uses it, and the `shortcut:` comment is removed.
- **Acceptance criteria:**
  - [x] A unit test: `CancelQueued` on a running job returns `false` and leaves `cancel_requested = 0` with its context alive; on a queued job it returns `true`.
  - [x] `TestBatchJobs` cancel cases stay green.

### - [x] CR-67 — The auto-retry of a batch's first job escapes "cancel batch"
- **Problem:** the first batch job is the batch id and has no `"batch"` key in `params`. `BatchQueued` matches it only by `j.id = batch` (`internal/services/topics/batch.go:76`). When that job ends `rate_limited` or `interrupted`, `autoRetry` queues a new job with a new id and the **same params**, which still have no key, so cancel batch skips it.
- **Fix:** right after enqueueing the first job, run `UPDATE jobs SET params = json_set(params, '$.batch', id) WHERE id = ?`. `autoRetry` copies params from the row, and the lesson and exercises handlers ignore unknown keys. TDD §15.3 ("the first job has no `batch` key") is updated.
- **Acceptance criteria:**
  - [x] An HTTP/runner test: the first batch job fails `rate_limited`, the auto-retry is queued, and cancel batch cancels the retry.

### - [x] CR-68 — "With N hints" on a carried-over item counts hints revealed after its score
- **Problem:** `AttemptItems` (`internal/services/topics/attempts.go:55`) counts `hint_reveals` with `created_at <= a.started_at` of the **current** attempt. A `carried_over` item keeps the score of the attempt that evaluated it, so hints revealed between that attempt and this one are shown as if they had been used for the score.
- **Fix:** compare with `COALESCE(c.started_at, a.started_at)`. `c` (the carried-from attempt) is already joined there.
- **Acceptance criteria:**
  - [x] A test: attempt 1 evaluates q01 with 0 hints, one hint is revealed, attempt 2 carries q01 over, and attempt 2 shows q01 with 0 hints. A newly evaluated item still counts the hints revealed before its own attempt.

### - [x] CR-69 — A hand-edited rubric with more than 3 hints gives a 500 on the fourth reveal
- **Problem:** `revealHint` passes `n = len(hints)` from the rubric on disk to `RevealHint`, but `hint_reveals` has `CHECK (level BETWEEN 1 AND 3)`. Generated rubrics are capped at 3 by the schema, so only a manual edit triggers this.
- **Fix:** `n = min(len(hints), 3)` where `n` is read (`internal/services/topics/hints.go`). The button then shows "k of 3".
- **Acceptance criteria:**
  - [x] A test with a 4-hint rubric: three reveals succeed, the fourth changes nothing (303, no row), and there is no 500.

### - [x] CR-70 — `language` is documented as "UI and prompt language", but the UI is Persian only
- **Problem:** `config.example.toml:16` and the README say `language` sets the UI and the prompt language. Every template is hard-coded Persian. `language` only reaches the AI `task.json`, so `language = "en"` gives English lessons in a Persian RTL UI.
- **Fix (documentation only):** describe it as "the language of AI output; the UI is Persian only" in `config.go` (comment), `config.example.toml` and the README config section.
- **Acceptance criteria:**
  - [x] The three places agree. No code change.

---

## T19.5d review (2026-12-08) — `/code-review` of commit `9a5689a`

Fix these in **T19.6** (`PROGRESS.md`); the design note is in TDD §16.9 ("T19.5d review follow-up"). All five came from reading the code; none was reproduced at runtime. All are minor, and the order below is the work order.

### - [x] CR-71 — `.md` containers follow the UI language, not the content language
- **Problem:** T19.5d set `.md { direction: inherit }` (`internal/ui/static/app.css:219`) and `.md li[dir=auto] { direction: inherit }` (`:243`). Both override the `dir="auto"` attribute on the containers, so the container direction is the UI's. Paragraphs, headings and cells carry their own `dir` from `render.dirTransformer`, so their text is fine, but everything that takes the **container's** direction is not: list items and bullets, the `pre`/table pinning (`[dir=rtl] .md > pre`), the copy button, and hint `<li class="md">` items. With `ui_language = en` and Persian lessons, lists are LTR with bullets on the left and code is pinned left; the reverse happens with `fa` UI and English lessons. The CSS comment also says each block is pinned "to its own reading-start edge", which no longer holds for lists. Plain `dir="auto"` on the container is not a fix: it skips children that have their own `dir` and falls back to LTR (the reason for the old `direction: rtl`).
- **Fix:** the container's direction comes from the **content language** (`language` in config, the language of AI output), which the server already knows.
  - `httpserver.Settings` gets `ContentLanguage` (from `cfg.Language` in `cmd/hub/main.go`, next to `UILanguage`); FuncMap gets `contentDir` = `"rtl"` for `fa`, `ar`, `he`, `ur`, else `"ltr"` (add `i18n.ContentDir(lang)` next to `Dir`; `Dir` stays fa/en only).
  - Every `class="md" dir="auto"` in `topic.html` and `items.html` becomes `dir="{{contentDir}}"` (11 places today; grep for them).
  - CSS: drop `direction: inherit` from `.md` so the attribute applies; `[dir=rtl] .md > pre` becomes `.md[dir=rtl] > pre`; keep `li[dir=auto] { direction: inherit }` (now inherits the content direction, so bullets of one list stay on one side). Fix the two comments.
  - Accepted limit (write it as a `shortcut:` comment in the CSS): content generated under a different `language` than the current one keeps per-block text direction but gets the current container direction. Upgrade path: store the language per lesson if that ever matters.
- **Acceptance criteria:**
  - [x] A handler test: `language = fa`, `ui_language = en` renders the lesson `<article class="md" dir="rtl">` inside `<html dir="ltr">`; `language = en`, `ui_language = fa` gives the reverse.
  - [x] `TestTemplates` (or a new scan) fails if any `class="md"` element still has `dir="auto"`.
  - [x] Playwright, both mixes: bullets and code blocks sit on the content's side; `fa`/`fa` looks the same as before T19.5d.

### - [x] CR-72 — `theme.js` parses the catalog on every `apply()`, unguarded
- **Problem:** `apply()` (`internal/ui/static/theme.js:14`) runs `JSON.parse` on `#i18n` on each call, including the pre-body call where no button exists. A missing or malformed catalog makes every call throw. `data-theme` is set before the parse, so the theme itself still changes (the reviewer's "no theme, flash" overstates it), but the button label is never written and each load and click logs an uncaught error. `theme.js` had no failure path before T19.5d.
- **Fix:** read the catalog lazily, once, in `try/catch`: a `label(mode)` helper caches `msg` (fallback `{}`) and is called only when `btn` exists. The label then falls back to the mode name, as now.
- **Acceptance criteria:**
  - [x] A node stub test in `server_test.go` (same pattern as the existing stubs) with `#i18n` missing and with invalid JSON: no throw, `data-theme` set, clicking cycles the mode.

### - [x] CR-73 — A bad catalog stops all of `app.js`; `msg` and `t` are page globals
- **Problem:** `internal/ui/static/app.js:2` runs `JSON.parse` at top level. A missing or invalid catalog throws on line 2, so no listener is registered: copy buttons, group toggles, shortcuts and the htmx error handler all die. `const msg`/`const t` are global lexical bindings, so a later classic script declaring either fails with a redeclaration error.
- **Fix:** `try { … } catch { msg = {} }` around the parse, and wrap the file in one IIFE (`(() => { … })();`, as `theme.js` already does). `t()` keeps "missing key ⇒ key". No behaviour change with a good catalog.
- **Acceptance criteria:**
  - [x] A node stub test: with an invalid catalog `app.js` loads and a copy click still copies (the label shows the key).
  - [x] Existing `app.js` stub tests stay green.

### - [x] CR-74 — `TestScripts` exempts any whole line containing `.replace(/`
- **Problem:** `internal/i18n/i18n_test.go:154` skips the Persian check for a line that contains `.replace(/`, so `btn.textContent = "کپی"; x.replace(/ي/g, "ی")` passes. `strings.Cut(line, "//")` also cuts at `//` inside a string such as `"http://…"`, hiding the rest of the line.
- **Fix:** strip only what is allowed, then check: remove regexp literals that follow `.replace(` (`\.replace\(/(?:\\.|[^/\\\n])+/[a-z]*`) and comments that start a line or follow whitespace (`(^|\s)//.*$`), then match Persian on what is left.
- **Acceptance criteria:**
  - [x] A table test of the scanner itself: the line above is flagged; a fold regexp alone, a `// فارسی` comment and `"http://x" // فارسی` are not.
  - [x] `TestScripts` stays green on the current `app.js`/`theme.js`.

### - [x] CR-75 — `layout.theme.auto` duplicates `js.theme.auto`
- **Problem:** `internal/i18n/en.go:87` and `:93` (and the same pair in `fa.go`) hold the same text. The layout renders `layout.theme.auto` on the server and `theme.js` replaces it with `js.theme.auto`; if a translator edits one, the label visibly changes when the script runs.
- **Fix:** `layout.html:19` uses `{{t "js.theme.auto"}}`; delete `layout.theme.auto` from both catalogs. `TestCatalogs` and `TestTemplates` already catch a missed reference.
- **Acceptance criteria:**
  - [x] `layout.theme.auto` is gone from the code; `make test` is green.

---

## Phase 22 — Product audit (2026-12-15)

Found by the product audit (`docs/product-audit.md`) at commit `e291da1`. Only defects confirmed in the current code are listed; product ideas are in `docs/feature-proposals.md`. "Reproduced" means it was run in an isolated copy with a stub AI or a throwaway test. The work is scheduled as T22.1–T22.6, T22.19 and T22.20 in `PROGRESS.md`.

### - [x] CR-76 — P1 — Text being typed is lost when a job finishes
- **Problem:** when a polled job ends, the server sends `HX-Refresh` (`internal/httpserver/handlers_panel.go:519-520`) and the whole page reloads. The recall, notes and Q&A boxes stay editable while a job runs, so anything typed in them is gone. Reproduced in Chrome: a question was asked, text was typed in `#recall-text` and `#notes-text`, and both were empty after the job ended. The draft page uses the same refresh (`handlers_roadmaps.go:672-673`).
- **Fix:** `app.js` marks the page dirty when a textarea or text input differs from its `defaultValue` and adds `dirty=1` to the poll request (`htmx:configRequest`). With `dirty=1` the server returns the finished card without `HX-Refresh` and without polling attributes, plus a "Result ready: show it" link. A clean page keeps today's refresh.
- **Acceptance criteria:**
  - [x] Given typed text in recall, notes or Q&A, when a job on that topic ends, then the text is still there, polling stops and the link is shown.
  - [x] Given no typed text, when the job ends, then the page reloads as today.
  - [x] The same holds for an edited title on the draft page.
  - [x] A handler test covers both values of `dirty`; a Playwright check covers the topic and draft pages.
- **Done (2026-12-15, T22.1):** as planned. Text the server accepted counts as sent, so a page holding only the submitted question still reloads. The link has an empty `href` (a `#fragment` link would not reload) and a note to save the text first.

### - [x] CR-77 — P2 — Persian notes and recalls over about 10,000 characters are rejected
- **Problem:** every body outside `/roadmaps/drafts` is capped at 64 KiB *encoded* (`internal/httpserver/middleware.go:86`), but notes and recall allow 64 KiB of *raw* text (`internal/services/topics/notes.go:20`, `internal/services/recall/recall.go:30`). A Persian letter takes 2 bytes raw and 6 bytes URL-encoded. Reproduced: a note of 10,000 letters is saved, 11,000 gets 413. The reply is the plain English text `Request body too large` (`middleware.go:145`). For recall it replaces `#job-area`, off-screen, and the next submit does nothing because its target is gone. For notes it is a bare page without links.
- **Fix:** allow 3 × 64 KiB plus a small overhead for `POST /topics/{id}/notes` and `POST /topics/{id}/jobs/recall`; keep 64 KiB elsewhere. Return the 413 as the normal localized message, inside the `#job-area` fragment for htmx and inside the page for a plain form.
- **Acceptance criteria:**
  - [x] 30,000 Persian letters are accepted by both forms (about 59 KiB raw).
  - [x] Text over 64 KiB raw gets 422 with the localized limit message, and the text stays in the box.
  - [x] After a 413 on an htmx form `#job-area` still exists and a shorter resubmit works.
  - [x] Other routes still reject bodies over 64 KiB (`middleware_test.go`).
- **Done (2026-12-15, T22.1):** the cap of the two routes is 1 MiB, not 3 × 64 KiB: a plain form cannot keep the text after a 413, so texts well over the limit must reach the 422.

### - [x] CR-78 — P2 — After `hub rebuild` a chapter project can never be generated again
- **Problem:** `rebuild` does not restore `projects` rows (documented, `internal/services/rebuild/rebuild.go:8-9`), so `internal/services/projects/projects.go:65` picks version 1 again. `WriteNew` then refuses because `.internal/project-v1.json` is still on disk. Reproduced twice in a row: each try spent one AI call and failed with "file already exists: cannot overwrite protected file".
- **Fix:** take the next version as one more than the highest version in the table **and** on disk (`project-vN.json`, `answers/vN/project/`), before the AI call.
- **Acceptance criteria:**
  - [x] Given a rebuilt database and `project-v1.json` on disk, when a project is generated, then it succeeds as version 2 and every v1 file is byte-for-byte unchanged.
  - [x] Without a rebuild, version numbers are the same as today.
- **Done (2026-12-15, T22.2):** as planned (`freeVersion` in `projects.go`).

### - [x] CR-79 — P2 — `hub rebuild` drops quality flags and "broken exercise" marks
- **Problem:** the `INSERT INTO attempt_items` at `internal/services/rebuild/rebuild.go:683-684` has no `flags` column, and `ResultItem.Excluded` (`internal/schema/models.go:126`) is never read. Reproduced: a result with `compile.status=failed` came back with `flags='[]'`, and an `excluded:true` item created no `exercise_flags` row. The comment in `internal/store/migrations/0025_exercise_flags.sql:2` says rebuild restores it. Mastery ignores attempts with `compile_failed`/`tests_failed` (`internal/services/topics/list.go:67,72`), so a topic may turn "mastered" after a rebuild; that consequence follows from the query and was not run.
- **Fix:** derive the flags that `result.json` supports and insert them; create `exercise_flags` rows from the latest attempt of each set. Update the loss list that `hub rebuild` prints (`cmd/hub/main.go:326`): it still says selection rules are lost, and omits recalls, projects, target dates and the review log.
- **Acceptance criteria:**
  - [x] Evaluate with a failed compile check, rebuild: the same topic is mastered or not mastered as before.
  - [x] An excluded exercise is still excluded after rebuild, and the topic score is unchanged.
  - [x] The printed list matches the header of `rebuild.go`. A flag set or cleared after the last evaluation is named as not recoverable.
- **Done (2026-12-15, T22.2):** `compile_failed` and `tests_failed` are restored; a carried-over item takes the flags of the attempt it came from. The other review flags are not in `result.json` and do not affect mastery, so they are listed as lost. The list lives once, in `rebuild.NotRecovered`; the package header points to it and `hub rebuild` prints it.

### - [x] CR-80 — P2 — A new exercise set leaves the topic marked "evaluated"
- **Problem:** the exercises commit only moves the status up from `created`/`content_ready` (`internal/services/exercises/exercises.go:421-422`). Reproduced in the browser: after a new set the badge said "evaluated", all four steps were ticked and the roadmap still counted the topic as done, while the answers tab said 0 of 3. `/topics` shows the next step for the old state. It is corrected only by the next sync scan: `status.Recompute` is called from `syncsvc.go:188,559` and `rebuild.go:90` only, while the TDD (line 545) says it runs after every event.
- **Fix:** call `status.Recompute` inside the exercises commit transaction instead of the partial `UPDATE`.
- **Acceptance criteria:**
  - [x] Given an evaluated topic, when a new set is committed, then its status is `exercises_ready` without a sync, and the roadmap count drops by one.
  - [x] The old attempts and reports are still listed and unchanged.
- **Done (2026-12-16, T22.3):** not with `status.Recompute`: it would set a chapter that has a mixed set but no lesson of its own back to `created` (CR-93). The commit now sets `exercises_ready` whatever the old status was; a new set never has answers or attempts. The roadmap count is computed from `topics.status`, so it follows.

### - [x] CR-81 — P2 — Edited titles are dropped silently when a roadmap is confirmed
- **Problem:** titles in the import preview are saved only by their own "Save titles" button (`internal/ui/templates/draft.html:38,49`). The confirm and "continue without AI" forms are separate and do not send `ch_title`, and `confirmDraft` (`internal/httpserver/handlers_roadmaps.go:466-535`) does not look for it. Reproduced with "continue without AI": the roadmap was created with the original title and no warning. The main confirm form has the same shape but was not run.
- **Fix:** give both confirm buttons the `form` of the titles table, or send its fields with the confirm, and save them with the existing `formTree`/`formChapters` before confirming.
- **Acceptance criteria:**
  - [x] Given an edited title that was not saved, when I confirm by either button, then the topic has the edited title.
  - [x] Given an invalid chapter edit, then confirm returns 422, nothing is imported, and the edits stay in the fields.
  - [x] Without JavaScript the behaviour is the same.
- **Done (2026-12-16, T22.4):** every preview field and both confirm buttons belong to `#draft-form` (`form`/`formaction`), and confirm saves the form under the rule it was shown with. Unsaved ticks are sent too. "Continue without AI" on a chapters list still imports every heading, with the chapters' titles. Rows nobody edited keep the stored rule, so a heading over 200 characters still imports. A hidden first button makes Enter save instead of confirm.

### - [x] CR-82 — P2 — Anthropic API: the retry after invalid output is an identical request
- **Problem:** `ai.WatchValid` adds the validator's reason to `req.Prompt` (`internal/ai/retry.go:58`), but the API adapter builds its message in `readSandbox` (`internal/ai/anthropicapi/adapter.go:185-222`) and never reads `req.Prompt`. Reproduced against a local fake server: two identical bodies, the reason was not sent. `stop_reason=max_tokens` is mapped to `ErrInvalidOutput` too (`adapter.go:157`), so a cut-off reply is paid for twice. The CLI adapters are not affected.
- **Fix:** carry the note in its own `Request` field that every adapter sends. Map `max_tokens` to an error that is not retried, keeping the hint to raise `adapter.anthropic.max_tokens`.
- **Acceptance criteria:**
  - [x] The second request contains the rejection reason; the first one is unchanged.
  - [x] `max_tokens` causes exactly one request and the message names the setting.
  - [x] The CLI adapters' prompts are unchanged (existing tests stay green).
- **Done (2026-12-16, T22.5):** the note is in `Request.RetryNote` and still in `Prompt`, so the CLI adapters needed no change. `max_tokens` is the new `ai.ErrOutputCut` (`output_cut`), whose message names the setting in both languages. Tested against a local fake server, not the real API.

### - [x] CR-83 — P2 — The requested number of exercises is neither explained to the AI nor checked
- **Problem:** the form lets the learner pick a count, and `task.json` carries `exercise_count` (`internal/services/exercises/exercises.go:267`), but `skills/exercise-generator/SKILL.md` never mentions that field and the profile template says 6 (`skills/profile.md.tmpl:13`). The result is only checked against the general range 3–12 (`internal/services/exercises/build.go:174`, `internal/schema/crosscheck.go:28`). Reproduced: the default of 6 was requested, the stub returned 3, and the set was accepted without a word. How often a real model ignores the field was not measured.
- **Fix:** one SKILL rule ("return exactly `exercise_count` exercises", minor version bump), and a count check in `Build` that returns `ErrInvalidOutput`, so the existing single retry applies.
- **Acceptance criteria:**
  - [x] Requested 10, received 6, then 10 on the retry: the set has 10.
  - [x] Wrong count twice: the job fails with a message naming both numbers and no file is left behind.
  - [x] Mixed sets follow the same rule.

### - [x] CR-84 — P3 — Search hides matches inside a collapsed group
- **Problem:** search results open every group, then `restoreGroups` closes the ones the learner had collapsed (`internal/ui/static/app.js:118-122,137-139`). Reproduced: the match was in the page but not visible.
- **Fix:** do not apply `closedGroups` while a search text or status filter is active.
- **Acceptance criteria:**
  - [x] A match in a collapsed group is visible during a search; clearing the search collapses the group again, and the stored choice is unchanged.
- **Done (2026-12-19, T22.19):** `#topic-results` carries `data-filtered` while `q` or `status` is set; `restoreGroups` then closes nothing and the toggle listener does not save group toggles. Node test in `TestTopicListDensity`; `TestRoadmapCards` checks the marker. Not checked in a real browser.

### - [x] CR-85 — P3 — A card can be graded twice when its box does not change
- **Problem:** `GradeCard` ignores a repeated grade only if the box changed (`internal/services/topics/flashcards.go:102`). With "Again" in box 1 or "Good" in box 5 it stays the same. Reproduced with the same card open in two tabs: two `card_reviews` rows 0.8 s apart, and the stability was updated twice. A double click sent only one request in Chrome.
- **Fix:** ignore a grade for a card that is no longer due, as `AnswerDrill` already does for drills (`internal/services/topics/drills.go:100`). Grade buttons are only shown for due cards.
- **Acceptance criteria:**
  - [x] The same form posted twice creates one review, for every grade and box; the next real review still counts.
- **Done (2026-12-19, T22.19):** `GradeCard` reads `COALESCE(relearn_at, due_at) <= now` and ignores a card no longer due (the box guard stays). This also closes the T22.11 limit (a second "Good" on a relearning card). `TestGradeTwiceOneReview`; `TestFlashcards` now makes the card due before its "Again".

### - [x] CR-86 — P3 — Every saved note is listed as a new file on `/sync`
- **Problem:** notes are on purpose not in the `files` table (T21.5), but the walk in `internal/services/syncsvc/syncsvc.go:252-275` reports every unregistered file. Reproduced: one saved note gave `topics/01-http/notes/notes-0001.md` under "new".
- **Fix:** skip `topics/<dir>/notes/notes-NNNN.md` in the walk, and only that pattern.
- **Acceptance criteria:**
  - [x] Saved notes are not listed; another file in `notes/` still is.
- **Done (2026-12-19, T22.19):** `savedNoteRe` (`^topics/[^/]+/notes/notes-\d{4,}\.md$`) skipped in the walk; `TestSavedNotesNotNew`.

### - [x] CR-87 — P3 — `/jobs` cannot filter recall jobs
- **Problem:** `jobKinds` (`internal/httpserver/handlers_jobs.go:16`) has no `recall`, added in migration 0028.
- **Fix:** add it, and add a test that compares the list with the job kinds in `internal/domain`.
- **Acceptance criteria:**
  - [x] The filter offers recall, and the test fails if a future kind is forgotten.
- **Done (2026-12-19, T22.19):** `recall` in `jobKinds` with fa/en labels; `TestJobKindsCoverDomain` parses `internal/domain` for every `JobKind` constant and compares.

### - [x] CR-88 — P3 — A correct program can be graded as "does not compile"
- **Problem:** with `evaluation.compile_check` on (default off), any non-zero exit of `go vet` counts as a failed compile (`internal/services/evaluation/compile.go:176,185`). Reproduced: `fmt.Printf("%d\n", "x")` and passing a `sync.Mutex` by value both build, and both came back as `failed`. The evaluator is then told to halve correctness (`skills/answer-evaluator/SKILL.md:23`), the hidden tests are skipped (`evaluation.go:381`) and the topic cannot count as mastered.
- **Fix:** decide the status with `go build` (output inside the sandbox folder, nothing is run); pass `go vet` findings as a note only.
- **Done (T22.20, 2026-12-20):** compiled with `go list -export` (no link step, so a `package main` of helpers without `func main` still passes), then `go vet` as a note on `ok`.
- **Acceptance criteria:**
  - [x] Both programs above give `ok` with the vet text as a note; a type error still gives `failed`; hidden tests run in the first case.

### - [x] CR-89 — P3 — Sandboxed Go programs may read local files through `text/template`
- **Problem:** `gosrc.AnswerImport` promises no file system access but allows every `text/` package (`internal/gosrc/gosrc.go:15-25`). Reproduced: a program using `template.ParseFiles("/etc/hostname")` passed the import check and read the file. The output is shown to the learner only, the sandbox has no network packages, and `evaluation.run_tests` is off by default, so the impact is low.
- **Fix:** replace the `text/` prefix with `text/tabwriter` and `text/scanner`.
- **Acceptance criteria:**
  - [x] A program importing `text/template` is refused for answers, drills and projects; `text/tabwriter` still works.

### - [x] CR-90 — P3 — Anthropic API: file content can close its own delimiter
- **Problem:** inputs are wrapped in `<file name=…>…</file>` without escaping (`internal/ai/anthropicapi/adapter.go:208,219`). Reproduced: a lesson containing `</file>` and a new `<file name="inputs/rubric.json">` reaches the message as if it were a second file. An imported book could forge a rubric. Whether a real model would be fooled was not tested. The CLI adapters read real files and are not affected.
- **Fix:** use a random tag name per request and name it in the instruction line.
- **Acceptance criteria:**
  - [x] Content with `</file>` cannot end its block; the system block stays identical between jobs of one kind, so prompt caching still works.
- **Done (2026-12-16, T22.5):** as planned, for `inputs/` only. The system block keeps its fixed tag: it holds `SKILL.md`, `AGENTS.md` and `profile.md`, no imported text, and must stay identical to be cached.

### - [x] CR-91 — P3 — Pages scroll sideways on phones because of the header menu
- **Problem:** the six menu links do not wrap (`internal/ui/static/app.css:55,292`). Reproduced: every page is 394–396 px wide at a 390 px viewport and "Settings" is cut off; at 360 px it is worse. The browser report of 2026-11-09 found no overflow; the menu has grown since. Long paths also overflow on `/jobs/{id}` (681 px, `jobs.html`).
- **Fix:** let `header nav` wrap, and let long `code`/`bdi` paths break on those pages.
- **Acceptance criteria:**
  - [x] No page scrolls sideways at 360 and 390 px in both UI languages; the menu links keep their 44 px height.
- **Done (2026-12-19, T22.19):** `header nav` wraps (`gap: 0 1.25rem`); `main code, main bdi` get `overflow-wrap: anywhere`. Playwright on a fresh scratch install: `/settings`, `/topics`, `/roadmaps/new`, `/jobs`, `/sync`, `/insights`, `/review` at 360 and 390 px in fa and en: no page wider than the viewport, every menu link 44 px. `/jobs/{id}` with a long path was not checked (no job in the scratch data).

### - [x] CR-92 — P3 — Wrong or untranslated messages
- **Problem:** an invalid target date answers "Invalid answer" (`internal/httpserver/handlers_batch.go:158`). Several stored errors are fixed Persian text and appear unchanged in the English UI through `jobs.html:15`: `internal/jobs/runner.go:29,31`, `internal/services/drills/drills.go:35,182`, `internal/services/projects/evaluate.go:34`.
- **Fix:** a message key for the date, and error codes translated at display time for the others.
- **Acceptance criteria:**
  - [x] A bad date says so in both languages; the job pages show no Persian system text in the English UI.
- **Done (2026-12-19, T22.19):** `msg.target.invalid`. The fixed texts stay Persian in `jobs.error_message` (old rows keep working) and are exported (`jobs.InterruptedMessage`, `jobs.LateCancelMessage`, `drills.RunTestsOffText`, `drills.NoneRunnableText`, `projects.NoProjectText`); the `jobText` template func swaps each for its `job.text.*` key in `jobs.html`, `topic.html`, `draft.html` and the late-cancel response. `TestJobTextAndTargetDate` also checks that the fa catalog equals the stored text. Other Persian `%w:` texts not listed in this CR still show as-is.

### - [x] CR-93 — P2 — Sync sets a chapter with only a mixed set back to "created"
- **Problem:** `status.Recompute` (`internal/services/status/status.go:17`) answers `created` for every topic without a current lesson, before it looks at exercise sets. A mixed set (T21.4) needs no lesson of the chapter itself, and the form ticks "mixed" by default exactly then (`internal/ui/templates/topic.html:386`). So the next sync or `hub rebuild` drops such a chapter from `exercises_ready`/`answered`/`evaluated` to `created`, and the roadmap no longer counts it as done. Found by reading the code in T22.3; not run.
- **Fix:** in `Recompute`, check the current exercise set before the lesson. This changes the result for a normal topic whose lesson file is missing, so decide that case first.
- **Acceptance criteria:**
  - [x] Given a chapter with an evaluated mixed set and no lesson, when a sync runs, then its status stays `evaluated`.
- **Done (2026-12-20):** `Recompute` answers `created` for a missing lesson only unless the topic has sub-topics and a present current set (that is a mixed set). A normal topic with a deleted lesson stays `created`. `TestRecompute` covers both.

---

### - [x] CR-94 — P3 — Server mode: first-run step 1 says the AI tool is not checked
- **Problem:** found in the T23.8 local rehearsal. In server mode, after the key was saved (and probed), `/topics` first-run step 1 still said "AI tool not checked yet" and offered the local doctor check (`internal/ui/templates/topics.html:6`).
- **Fix:** in server mode the step links to `/settings/ai` instead; the key is probed on save and the layout banner shows a missing key.
- **Acceptance criteria:**
  - [x] `TestServerModeClosesUnsafeRoutes` checks the step in both modes.
- **Done (2026-12-20).**

---

## Server branch review (2026-12-22, commits up to `1d047c2`) — T23.9

Found by `/code-review` on the `server` branch. CR-95 and CR-96 were confirmed by reading the code; the others were found by reading and not reproduced. Do CR-95 … CR-98 before the T23.8 staging run.

### - [x] CR-95 — P1 — A new user can get a deleted user's folder
- **Problem:** `users.id` is `INTEGER PRIMARY KEY` without `AUTOINCREMENT` (`internal/accounts/accounts.go:72`), so SQLite reuses the highest id after `hub user delete`. Data lives in `users/<id>`, and `manager.dropDeleted` (`cmd/hub/tenant.go:359`) removes it only on the next 1-minute sweep, or at the next start if the server is down. A user added in that window logs in to the old user's notes, answers and lessons.
- **Fix:** `AddUser(email string, floor int64)` inserts the id explicitly: `INSERT INTO users(id, email, created) VALUES(MAX((SELECT COALESCE(MAX(id),0) FROM users), ?)+1, ?, ?)`. `hub user add` (`cmd/hub/user.go:56`) passes the highest numeric folder name under `<base_dir>/users` as `floor`. Reuse of an id is harmless once its folder is gone, and a tenant that is still open always has its folder (`manager.get` creates it). Not `AUTOINCREMENT`: an existing `accounts.db` would need a table rebuild, and that still would not cover ids deleted before the upgrade.
- **Acceptance criteria:**
  - [x] `accounts` test: with `floor = 7` and no rows, `AddUser` gives id 8. With rows up to 9 and `floor = 7`, it gives 10.
  - [x] `cmd/hub` test: add a user and create their folder, delete the user, add another user: the new id is greater than the folder's id.
- **Depends on:** none.
- **Done (2026-12-22):** `AddUser(email, floor)`; `hub user add` passes `highestUserDir`. Tests: `TestAddUserIDFloor`, `TestHighestUserDir` (the CLI's delete-then-add path is covered by those two, not run end to end).

### - [x] CR-96 — P2 — A key of only spaces is probed with the host's `ANTHROPIC_API_KEY`
- **Problem:** `saveAIKey` (`internal/httpserver/handlers_aikey.go:47`) rejects only `""`. `keyring.Save` (`cmd/hub/keyring.go:95`) trims the key to `""`, and `anthropicapi.New(Config{APIKey: ""})` never calls `SetKey`. `client()` then falls back to the SDK's environment lookup, so the probe succeeds on the operator's key and an empty key is saved. The banner disappears, and every job fails with a 401 and marks the key invalid.
- **Fix:** trim in the handler before the empty check. In `Save`, return `ai.ErrAuthRequired` for `""`, and probe with `p := anthropicapi.New(anthropicapi.Config{}); p.SetKey(key)` so the environment is never consulted.
- **Acceptance criteria:**
  - [x] `aikey_test.go`: posting `"   "` returns 422 with `aikey.err.empty`, and `Keys.Save` is not called.
  - [x] `keyring` test with `ANTHROPIC_API_KEY=host` and `ANTHROPIC_BASE_URL` pointing at an `httptest` server: `Save("  ")` fails without a request, and `Save("k")` sends `k`, not `host`.
- **Depends on:** none.
- **Done (2026-12-22):** handler trims; `keyring.Save` refuses `""` and probes through `SetKey`. Tests: `TestAIKeyGateAndPage` (spaces → 422), `TestKeyringSaveProbesOnlyTheGivenKey` (fails on the old code: it sent `host-key`).

### - [x] CR-97 — P2 — Saving in the browser editor skips the disk quota
- **Problem:** the quota gate (`cmd/hub/quota.go`) is wired only into `runner.Admit` and `drafts.Admit` (`cmd/hub/tenant.go:105`). `saveEditor` (`internal/httpserver/handlers_editor.go:133`) keeps one history copy per save, up to `limits.max_answer_bytes` each, with no quota check. The quota also caches the folder size for a minute, so a burst of saves inside that minute is never counted.
- **Fix:** change `quota` to `func(extra int64) error`: refuse when `size+extra > limit`, otherwise add `extra` to the cached size. Wrap it for the runner and drafts as `func() error { return admit(0) }`. Add `Admit func(int64) error` to `httpserver.Settings` (nil in local mode). `saveEditor` calls it with `len(head+text)` before `replaceAnswer`, and on `domain.ErrQuota` re-renders the editor with 422 and the user's text kept.
- **Acceptance criteria:**
  - [x] `quota` test: two calls whose combined `extra` crosses the limit within one minute → the second returns `ErrQuota`.
  - [x] Editor handler test: with an `Admit` that refuses, the POST returns 422, the answer file is unchanged and `history/` stays empty.
- **Depends on:** none.
- **Done (2026-12-22):** `quota` is `func(extra int64) error` and counts admitted bytes; `Settings.Admit` gates editor saves with `editor.err.quota`. Tests: `TestQuotaCountsAdmittedBytes`, `TestAnswerEditorQuotaAndFailedWrite`.

### - [x] CR-98 — P2 — A failed editor save loses the answer file
- **Problem:** `replaceAnswer` (`internal/httpserver/handlers_editor.go:163`) renames the answer into `history/` and then calls `WriteNew`. If `WriteNew` fails (disk full, fsync error), the answer is no longer at its path. The editor and the evaluator then show it as missing.
- **Fix:** on a `WriteNew` error, `a.root.Rename(to, rel)` back and return the original error, logging the rollback error if there is one. For the test, `app` gets a `writeNew` field that defaults to `a.root.WriteNew`.
- **Acceptance criteria:**
  - [x] With `writeNew` failing, the save returns 500, `rel` holds the old content and `history/` is empty.
- **Depends on:** do together with CR-97 (same function).
- **Done (2026-12-22):** `replaceAnswer` renames the history copy back when the write fails; the write goes through the `writeAnswer` test hook. `TestAnswerEditorQuotaAndFailedWrite` fails without the rollback.

### - [x] CR-99 — P3 — The idle sweep can close a tenant during a request
- **Problem:** `manager.ServeHTTP` (`cmd/hub/tenant.go:296`) takes the tenant from `get` and uses it with nothing protecting it. `sweep` (`cmd/hub/tenant.go:321`) can choose the same tenant as idle and `close()` its DB and root while the request is still running. A user returning after about 30 minutes can get a 500.
- **Fix:** add an `inflight atomic.Int64` to `tenant`. `get` increments it while holding `m.mu`, and `ServeHTTP` decrements it with `defer`. In the `WithIdle` callback, `sweep` deletes the tenant only if `inflight == 0` and it is still idle; otherwise it returns an error so `close()` is skipped.
- **Acceptance criteria:**
  - [x] Test with `idle = 0`: a handler blocked mid-request, then `sweep` runs: the tenant is still in `m.ts` and its DB answers after the handler resumes.
- **Depends on:** none.
- **Done (2026-12-22):** `tenant.inflight`, counted in `manager.get(id, true)` under `m.mu`; the sweep re-checks it and the idle time inside `WithIdle`. Test: `TestSweepSkipsTenantInUse`.

### - [x] CR-100 — P3 — `public_origin` with `:443` or capitals blocks every request
- **Problem:** `Validate` (`internal/config/config.go:320`) keeps `u.Host` as written. Browsers never send `:443`, so `https://hub.example.org:443` fails the Host check. The Origin comparison is case-sensitive, so `https://Hub.Example.org` fails every POST.
- **Fix:** lowercase the host and strip a `:443` suffix before building `"https://" + host`.
- **Acceptance criteria:**
  - [x] `config` test: `https://Hub.Example.org:443` normalises to `https://hub.example.org`, and `:8443` is kept.
- **Depends on:** none.
- **Done (2026-12-22):** host lowercased, `:443` dropped. `TestServerMode` covers both cases.

### - [x] CR-101 — P3 — Changing the password has no limit on wrong attempts
- **Problem:** `ChangePassword` (`internal/accounts/accounts.go:331`) checks the current password with argon2 (64 MiB each) and records no failure. Someone holding a stolen session cookie can guess the password without limit and load the server's memory.
- **Fix:** reuse the `failures` table with `kind = "pw"` and `key` set to the user id. Refuse with `ErrThrottled` at 5 failures in 15 minutes, before hashing, and record each wrong current password.
- **Acceptance criteria:**
  - [x] `accounts` test: after 5 wrong attempts, the 6th is refused even with the right password, and it succeeds after the clock moves 15 minutes.
- **Depends on:** none.
- **Done (2026-12-22):** `failures` rows with kind `pw`, 5 per 15 minutes; the `/account` page shows `auth.err.throttled` (429). Test: `TestChangePasswordThrottle`.

### - [x] CR-102 — P3 — Rotating the master key while the server runs breaks later keys
- **Problem:** `hub user rotate-master-key` re-encrypts `accounts.db` from the CLI process (`internal/accounts/keys.go:197`). A running server keeps the old master key in memory and keeps sealing new API keys with it. After the restart with the new master key, those rows do not decrypt.
- **Fix:** before rotating, the CLI dials the configured `listen` address. If something answers, it refuses with "stop the server first". The deploy guide states the same.
- **Acceptance criteria:**
  - [x] `cmd/hub` test: with a listener on the configured address, rotation fails and `accounts.db` is unchanged.
- **Depends on:** none.
- **Done (2026-12-22):** the CLI dials `listen` and refuses when it answers; `docs/server-deploy.md` stops the service first. Test: `TestServerRunning` (the helper; the CLI exit path is not run).

---

## Review of both branches (2026-12-22, `server` at `d95e12a`, `main` at `cfc308e`) — T23.10 and T22.26

Tests and vet pass on both branches, so none of these is covered by a test yet. Unless an item says "by reading", it was reproduced with a throwaway test or command in a copy of the repo.

- **T23.10, only on `server`:** CR-103 … CR-113. Do CR-103 … CR-106 before the T23.8 staging run.
- **T22.26, on both branches:** CR-114 … CR-122. Fix on `main` first, then port to `server` (as with T22.25). Start with CR-114.

### - [x] CR-103 — P1 — A signed-in user can see another user's topic through the 413 page
- **Branch:** `server`.
- **Problem:** `NewHandler` sets `sm.TooLarge = a.bodyTooLarge` (`internal/httpserver/server.go:36`), but server mode shares one `SecurityManager` and builds one handler per user. The last opened tenant wins. When user A posts more than 1 MB to `/topics/1/notes`, `bodyTooLarge` renders topic 1 from the database of that other user. The unsynchronised write is also a data race.
- **Fix:** `NewHandler` no longer touches `sm`. It returns `*Handler{http.Handler; TooLarge http.HandlerFunc}`. `NewServer` and local mode set `sm.TooLarge = h.TooLarge`. `newManager` sets it once to a method that takes `UserID(r)`, gets that user's tenant with `m.get(id, true)` (and decrements `inflight` when done) and calls the tenant's `TooLarge`; without a session it uses the guest. The middleware already puts the user in the request context before the size check.
- **Not chosen:** a context flag that lets the oversized request continue to the handler. A handler that ignores the flag would then run without the CSRF check.
- **Acceptance criteria:**
  - [x] `cmd/hub` test: users A and B, B opened last, B has topic 1. A's oversized POST to `/topics/1/notes`, with and without `HX-Request`, contains nothing of B.
  - [x] When A has a topic 1, A gets the localized 413 with A's own topic.
  - [x] The existing CR-77 tests still pass in local mode.
- **Depends on:** none.
- **Done (2026-12-22):** `NewHandler` returns `*Handler`; `newManager` sets `sm.TooLarge` once and takes the sender's tenant. Test: `TestTooLargePageIsTheSenders`.

### - [x] CR-104 — P1 — Starting with an older or empty `accounts.db` deletes user folders
- **Branch:** `server`.
- **Problem:** `dropDeleted` (`cmd/hub/tenant.go`) removes every `users/<id>` folder with no row in `accounts.db`, and `start` runs it at once. After restoring yesterday's accounts backup, as `docs/server-deploy.md` §7 describes, everyone added since then loses all data. With a lost `accounts.db`, `accounts.Open` creates an empty one and every user's data is deleted.
- **Fix:** delete only on an explicit record, never because a row is missing.
  - New table `deleted(user_id INTEGER PRIMARY KEY, at INTEGER NOT NULL)`, created with `IF NOT EXISTS`. `Store.Delete` inserts into it in the same transaction that deletes the user.
  - `sweep` removes a folder only when its id is in `deleted` and not in `users`. Rows in `deleted` are kept for good, and `AddUser` also starts above `MAX(deleted.user_id)`, so an id is never used twice.
  - A folder with neither a user nor a `deleted` row is kept and logged as a warning once per start.
- **Docs:** in `docs/server-deploy.md` §7, say that folders of users missing from a restored `accounts.db` are kept, and how to reconnect one: add the user again, stop the server, move the old `users/<id>` folder to the new id.
- **Acceptance criteria:**
  - [x] Restore an `accounts.db` older than user B, then `start`: B's files are still there and a warning is logged.
  - [x] Start with an empty `accounts.db`: no folder is removed.
  - [x] `Delete` followed by `sweep` still removes the folder (`TestTenantsAreIsolated`, adapted).
  - [x] After deleting the highest id and removing its folder, `AddUser` gives a new, higher id.
- **Depends on:** none (extends CR-95).
- **Done (2026-12-22):** table `deleted`, `Store.Deleted`; `dropDeleted` acts only on it, `start` warns about folders without an account. Tests: `TestStartKeepsFoldersWithoutAccount`, `TestDeletedIDsAreRecorded`, `TestTenantsAreIsolated`. A folder whose user was deleted before this change and not yet swept is also kept, with the warning.

### - [x] CR-105 — P1 — An older invite link still works after a password reset
- **Branch:** `server`.
- **Problem:** `invite` (`internal/accounts/accounts.go`) only adds a row, and `RedeemInvite` deletes only the token that was used. After `hub user reset-password`, an earlier unused link still sets a new password until its 7 days are over. Whoever holds it can take over the account.
- **Fix:** `invite` first deletes the user's other invites, in one transaction with the insert. `RedeemInvite` deletes every invite of that user, not only the one redeemed; this also covers links created before the fix.
- **Acceptance criteria:**
  - [x] `AddUser` → `ResetPassword`: the first token gives `ErrInvite`, the second works.
  - [x] With two rows inserted directly, redeeming one makes the other invalid.
- **Depends on:** none.
- **Done (2026-12-22):** tests: `TestOnlyNewestInviteWorks`.

### - [x] CR-106 — P2 — Parallel sign-ins bypass the throttle and can exhaust memory
- **Branch:** `server`.
- **Problem:** `Login` counts failures, hashes, and only then records the failure. In a test, 39 of 40 parallel wrong guesses were checked although the limit is 5. Each argon2 call takes 64 MiB, so an unauthenticated burst can also use up the host's memory. `ChangePassword` has the same order.
- **Fix:**
  - Reserve before hashing: in one transaction, count and refuse with `ErrThrottled`, else insert the failure rows. On success, delete the rows this attempt reserved and, as today, the email's failures. `ChangePassword` does the same with kind `pw`.
  - Limit hashing: a package-level semaphore of 4 slots around `argon2.IDKey`, used by `hashPassword` and `checkPassword`.
- **Acceptance criteria:**
  - [x] 40 parallel wrong logins for one email: exactly 5 return `ErrBadLogin`, the rest `ErrThrottled`. The same for `ChangePassword`.
  - [x] A successful login leaves no failure row behind for its email or its own IP attempt.
  - [x] `TestChangePasswordThrottle` and the existing login throttle tests still pass, also with `-race`.
- **Depends on:** none.
- **Done (2026-12-22):** `Store.reserve`, `hashSlots`. Test: `TestThrottleHoldsInParallel` (also with `-race`). A database error during sign-in is now logged and gives 500 instead of "wrong password".

### - [x] CR-107 — P2 — Browser editor history confuses `/sync`
- **Branch:** `server` (the editor is also on in local mode there).
- **Problem:** `replaceAnswer` leaves older versions in `answers/vN/history/`, with the same `@hub` header as the live answer. `unregistered` (`internal/services/syncsvc/syncsvc.go:269`) treats them as ordinary files. Every save shows up as "new". After an answer is deleted, sync can offer an old version, even the blank template, as the moved file. A real rename is no longer matched.
- **Fix:** skip them like `savedNoteRe` (CR-86), with a pattern that covers exercise and project history but not other files a learner puts in a `history` folder: `^topics/[^/]+/answers/(.+/)?history/(.+/)?[^/]+\.\d{4,}(\.[^./]+)?$`.
- **Acceptance criteria:**
  - [x] One save, then rename `q01.go`: sync offers the rename and lists nothing from `history/`.
  - [x] One save, then delete `q01.go`: reported missing, no move offered.
  - [x] The same for a project file. `history/my-notes.md` is still listed as new.
- **Depends on:** none.
- **Done (2026-12-22):** `answerHistoryRe`. Test: `TestEditorHistoryIgnored`.

### - [x] CR-108 — P2 — `hub backup` reports success in server mode without any user data
- **Branch:** `server`.
- **Problem:** `runBackup` (`cmd/hub/main.go`) archives `<base_dir>/app.db` and `topics/`, which do not exist in server mode. It creates an empty `app.db`, writes a ZIP with only that, and exits 0. `migrate` and `rebuild` also work on that stray database.
- **Fix:** one helper used by `backup`, `migrate` and `rebuild`, right after `loadConfig`: when `cfg.Mode == "server"`, exit 1 before touching any file, and say that user data is under `users/<id>` and that `docs/server-deploy.md` §7 describes backups. Migration needs no command there: each user's database is migrated when it is opened.
- **Skipped:** a server-wide ZIP backup. The guide already says to copy `base_dir` with the host backup; add one if operators ask.
- **Acceptance criteria:**
  - [x] In server mode the three commands exit 1, create no `app.db` and no ZIP.
  - [x] Local mode is unchanged.
- **Depends on:** none.
- **Done (2026-12-22):** `localOnly`. Test: `TestServerModeRefusals`.

### - [x] CR-109 — P3 — The idle sweep closes a user's data while an automatic retry is waiting
- **Branch:** `server`.
- **Problem:** `sweep` uses `runner.WithIdle`, which on purpose ignores queued jobs whose `not_before` is in the future (T13.7). A user who leaves during a batch loses the pending retry until they return or the server restarts.
- **Fix:** in the `WithIdle` callback of `sweep`, before taking `m.mu`, query the tenant for any `queued` job and return `errInUse` when there is one. `WithIdle` itself stays as it is, because switching tools relies on it.
- **Acceptance criteria:**
  - [x] With `idle = 0` and one queued job due in 2 minutes, the tenant stays open; once the job is finished, the next sweep closes it.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestSweepKeepsTenantWithWaitingRetry`.

### - [x] CR-110 — P3 — A master key inside `base_dir` stops the server without a message
- **Branch:** `server`.
- **Problem:** `runServe` returns the error of `checkMasterKeyPlace` without logging it, and `serve` only sets the exit code. The operator sees "Starting" and exit 1.
- **Fix:** log it with `slog.Error` before returning, as the other fatal paths do.
- **Acceptance criteria:**
  - [x] `runServe` with the key inside `base_dir` returns an error and stderr names `server.master_key_file`.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestServerModeRefusals`.

### - [x] CR-111 — P3 — `accounts.db` can be read by every account on the host
- **Branch:** `server`.
- **Problem:** SQLite creates `accounts.db` with mode 0644, and the daily copy gets the same. It holds emails, password hashes and CSRF tokens. User folders are already 0700.
- **Fix:** in `accounts.Open`, create the file with `O_CREATE` and 0600 before opening it, and `chmod` an existing one to 0600; SQLite gives `-wal` and `-shm` the mode of the main file. In `Backup`, `chmod` the temp file to 0600 before the rename. Add `UMask=0077` to the systemd unit in the guide.
- **Acceptance criteria:**
  - [x] Unix test: a new file, an existing 0644 file and a backup all end up 0600.
- **Depends on:** none.
- **Done (2026-12-22):** also an existing `-wal`/`-shm`. Test: `TestFileModes`.

### - [x] CR-112 — P3 — A disabled user's jobs keep running
- **Branch:** `server`. By reading.
- **Problem:** `hub user disable` ends the sessions, but an open tenant keeps running its queue and spending on the user's API key. `start` already skips disabled users.
- **Fix:** `sweep` also closes open tenants of disabled users: under `m.mu`, when `inflight == 0`, remove from `m.ts`, then `close()`. Running jobs are recorded as interrupted and queued jobs stay. After `enable`, the next request opens the tenant and they continue.
- **Acceptance criteria:**
  - [x] Disable a user with an open tenant and a queued job, then `sweep`: the tenant is closed and the job is still `queued`. After enabling, `get` opens it again.
- **Depends on:** do together with CR-104 and CR-109 (same function).
- **Done (2026-12-22):** `closeDisabled`. Test: `TestSweepClosesDisabledUser`.

### - [x] CR-113 — P3 — Saving notes or the profile skips the disk quota
- **Branch:** `server`. By reading.
- **Problem:** every save writes a new file (`internal/services/topics/notes.go`, `profileBackup` in `handlers_settings.go`), but only jobs, roadmap drafts and the answer editor ask the quota (CR-97).
- **Fix:** `saveNote` and `saveProfile` call `settings.Admit` with the size of the new file before writing. On refusal, return 422 with `editor.err.quota` and keep what the user typed; `saveNote` already re-renders the text for its other errors. An unchanged save may be counted for up to a minute until the size is measured again, which is acceptable.
- **Acceptance criteria:**
  - [x] With an `Admit` that refuses, both forms return 422, no file is written and the typed text is on the page.
- **Depends on:** none.
- **Done (2026-12-22):** `app.admit`. Test: `TestNotesAndProfileQuota`.

### - [x] CR-114 — P1 — Crash recovery can delete the only copy of an edited lesson
- **Branch:** both.
- **Problem:** when a lesson is regenerated, the journal records `lesson.md` with `RestoreFrom` = the history copy. `replayEntry` (`internal/jobs/journal.go`) restores only if that copy matches `files.sha256`, the hash of the *generated* text. If the learner had edited the lesson, it never matches, so nothing is restored. The next entry, the history copy, has no database row and is then removed. This breaks CR-03's "No user-modified file is ever deleted by the recovery".
- **Fix:** in `replayJournal`, build a map from path to journaled hash.
  - For an entry with `RestoreFrom`, the expected old content is the journaled hash of the history entry; use the `files` row only if the journal has none. When the disk already has that content, the lesson was never overwritten: nothing to do.
  - When `lesson.md` cannot be restored (changed again after the crash, or the copy does not match), do not remove the history copy. Rename it to a free name `lesson.NNNN.recovered-<job id>.md` and name it in the job's message. It must not keep its old name: the next regeneration would find a different file there and fail every time.
- **Acceptance criteria:**
  - [x] Edit `lesson.md`, regenerate, crash after `WriteAtomic` and before the transaction, `Recover`: `lesson.md` has the learner's text and the history copy is gone.
  - [x] The same, but `lesson.md` changes again after the crash: that change is kept, the earlier edit is in the `recovered` file, and another regeneration succeeds.
  - [x] Crash after the history copy and before `lesson.md` is overwritten: the learner's text stays and the job has no "kept" note.
  - [x] The CR-03 tests still pass.
- **Depends on:** none.
- **Done (2026-12-22):** `restoreEntry`; journals are replayed newest first, so two crashed commits of one lesson undo in order. "Committed" now means that the history copy has a `files` row. Test: `TestCrashKeepsEditedLesson`.

### - [x] CR-115 — P2 — Search on `/topics` returns 500 for a topic without a group
- **Branch:** both.
- **Problem:** when the query matches a group title, `internal/services/topics/list.go:176` adds `t.group_id IN (…)`. That is NULL for a topic without a group, so the `IN_LESSON` column becomes NULL if the topic's lesson or note matches too, and scanning it into a `bool` fails.
- **Fix:** `COALESCE(t.group_id IN (%s), 0)`.
- **Acceptance criteria:**
  - [x] One roadmap with a group "Basics", one with an ungrouped topic whose note contains "basics": searching `basics` returns both, the second with `InLesson`.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestListSearchUngroupedNote`.

### - [x] CR-116 — P2 — Merging a renamed topic hides the learner's note
- **Branch:** both.
- **Problem:** `emptyTopic` (`internal/services/topics/merge.go`) does not look at notes. Merging deletes the topic that has the note. The file stays on disk, but the app never shows it. Its `note_fts` row also stays, and a later topic with the same id would match searches for the old note.
- **Fix:**
  - A topic with a note is not empty: add `AND NOT EXISTS (SELECT 1 FROM note_fts WHERE rowid = t.id AND body <> '')`. This covers both the offered candidates and `Merge`. To merge anyway, the learner moves the text and clears the note.
  - `Merge` also deletes the target's `note_fts` row (a cleared note leaves an empty one).
  - `IndexNotes`, at startup, first deletes `note_fts` rows whose topic no longer exists, to clean up after earlier merges.
- **Skipped:** joining the two notes automatically, which belongs to the full merge the `shortcut:` comment leaves out.
- **Acceptance criteria:**
  - [x] A topic with a note has no merge candidates and `Merge` gives `ErrInvalidState`; after clearing the note, the merge works and no `note_fts` row is left for the deleted id.
  - [x] An orphan `note_fts` row is gone after `IndexNotes`.
- **Depends on:** none.
- **Done (2026-12-22):** tests: `TestMerge`, `TestIndexNotesDropsOrphans`.

### - [x] CR-117 — P2 — One file with an unusual name makes the whole backup fail
- **Branch:** both.
- **Problem:** `archive.Write` opens every file under `topics/` with `root.Open`, which applies the app's own naming rules. A learner's file called `aux.go`, `a:b.txt` or `why?.md`, or a path over 220 bytes (about 100 Persian letters), makes both `hub backup` and the settings download fail.
- **Fix:** include these files instead of skipping them.
  - Writing: open the files found by the walk through `root.FS()`. It is still confined to the base dir and refuses links that leave it (checked), but has no naming rules. Only names that are not valid UTF-8 are skipped, with a `slog.Warn`, because the ZIP manifest cannot hold them.
  - Restoring: `validName` keeps its checks for clean relative paths and the allowed folders, and rejects `:` and `\` only on Windows, where they are dangerous. Restoring such a backup on Windows still stops with an error that names the file.
- **Note:** an older hub refuses to restore a backup that contains such a name.
- **Acceptance criteria:**
  - [x] Backup and restore of `aux.go`, `a:b.txt`, `why?.md`, `notes.` and a 240-byte path give identical files (Linux).
  - [x] A name with invalid UTF-8 is skipped with a warning and the backup succeeds.
  - [x] Existing tests for unsafe paths (`../`, absolute, outside the allowed folders) still pass.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestUnusualNames` (restoring on Windows not run).

### - [x] CR-118 — P2 — `hub rebuild` splits a topic that was renamed and linked
- **Branch:** both.
- **Problem:** `ConfirmLinked` (T11.2) keeps a renamed topic's folder and gives it the new key, but the link is not in the saved `.choice.json`. After a rebuild the folder becomes an archived topic with the old title, and an empty topic is added under the new title, without a warning. By reading: sets and results made after the link carry the new key and are skipped as belonging to another topic.
- **Fix:**
  - Add `Links map[string]string` (`json:"links,omitempty"`, new key → old key) to `roadmaps.Choice`, and write it in `ConfirmLinked`.
  - In rebuild, keep a map per roadmap from each key to all its earlier keys, extended revision by revision so that A → B → C also works. Register the candidate under the earlier keys too, as `LegacyKey` does today, except when that revision has its own topic with the old key.
  - Pass a set of accepted keys (current, legacy and linked) to `contents`, `set` and `attempts` instead of the single `key`.
  - One candidate can now be under several keys, so the loop that collects `rest` must take each one once. Otherwise `insertTopic` runs twice and breaks the unique key. By reading, `LegacyKey` can already cause this.
  - Add to `NotRecovered`: renames linked before this version, and topics merged by hand.
- **Acceptance criteria:**
  - [x] Import, lesson, re-import with a linked rename, exercises, evaluation, rebuild: one active topic in the same folder, with both the old and the new sets.
  - [x] Two renames in a row (A → B → C) also give one topic.
  - [x] A linked topic without a folder is inserted once.
  - [x] An old `.choice.json` without `links` is still read.
- **Depends on:** none.
- **Done (2026-12-22):** instead of a separate map, each candidate inherits the keys of the same topic in the revision before, and its folder slugs, so a renamed topic with only a lesson is matched too. Test: `TestRebuildKeepsLinkedRenames`.

### - [x] CR-119 — P2 — A project file that does not parse is left out of the test run
- **Branch:** both.
- **Problem:** in `ProjectTests` (`internal/services/evaluation/project.go:67`), a learner file with a broken package or import line is skipped with `continue`, although the comment says `go test` will report it. `go test` never sees the file, so a project that does not build can get full marks for tests.
- **Fix:** handle it like the refused files next to it: set `r.Output` to `<file>: does not parse: <error>` and return, so every test counts as failed. Correct the comment. Do not pass the file on to `go test`: its imports have not been checked.
- **Acceptance criteria:**
  - [x] A correct `bank.go` plus an `extra.go` with an unterminated import: 0 tests passed, and the output names `extra.go`.
  - [x] The same with an empty `.go` file.
- **Depends on:** none.
- **Done (2026-12-22):** test: two cases in `TestProjectTests`.

### - [x] CR-120 — P2 — A rate limit or overload in the middle of a response is not retried
- **Branch:** both.
- **Problem:** `mapErr` (`internal/ai/anthropicapi/adapter.go:205`) looks only at the HTTP status. An error event sent after the stream has started has status 200, so it becomes `tool_error` and the automatic retry (T10.8) does not run.
- **Fix:** after the status switch, check the SDK's `apiErr.Type()`: `ErrorTypeRateLimitError` and `ErrorTypeOverloadedError` map to `ai.ErrRateLimited`. Use the type, not the message text; the SDK says the wording can change.
- **Acceptance criteria:**
  - [x] Fake server that starts a stream and then sends each of the two error events: `ai.Code(err) == "rate_limited"`. Another error type stays `tool_error`.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestRunErrors` (mid-stream cases).

### - [x] CR-121 — P3 — The "topic is busy" page after archiving shows an empty note
- **Branch:** both.
- **Problem:** the `ErrScopeBusy` branch of `setArchived` (`internal/httpserver/handlers_topics.go:122`) calls `fillLesson` but not `fillNote`. The saved note is safe but looks gone, and saving from that page is refused.
- **Fix:** call `a.fillNote(r, d)` after `a.fillLesson(r, d)`.
- **Acceptance criteria:**
  - [x] Save a note, start a job, POST archive: the 409 page contains the note and its hash.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestArchiveTopic`.

### - [x] CR-122 — P3 — Lesson sections stay disabled after a job ends
- **Branch:** both. By reading.
- **Problem:** a lesson page loaded while a job runs renders the question, recall, cards and drills forms as disabled. When a section's job ends, only that section is refreshed, and only on success. The others stay disabled until a reload.
- **Fix:** do not disable these four forms for a busy topic. A page that was open before the job started already behaves this way, and the server already refuses a second job with a "busy" message without clearing the text. Keep the "no keywords" reason for the cards button. The learner can then also write the next question while waiting.
- **Not chosen:** refreshing all four sections when a job ends; it would replace text the learner is typing.
- **Acceptance criteria:**
  - [x] A lesson page loaded during a job has these four forms enabled, and the main lesson button is still disabled (`panel_test.go:270`).
  - [x] Submitting one while busy returns 409 with the message in its section. Checked once in a browser: the typed text stays.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestSectionFormsEnabledWhileBusy`; checked in a browser with a question and a recall: 409, message in the section, text kept.

### - [x] CR-123 — P2 — `extra_args` can turn off the read-only sandbox of `codex`
- **Branch:** both.
- **Problem:** `checkExtra` (`internal/ai/antigravity/dialects.go`) matched a short flag only when it stood alone, so `-sdanger-full-access` or `-cKEY=VALUE` passed; `codex` 0.174.0 accepts that form. Newer flags were also missing from the lists, such as `--approve-for-me` (workspace-write sandbox). Only the owner's own config file can set these arguments.
- **Fix:** `checkExtraShort` refuses attached short flags for `claude` and `codex` (not `agy`, where `-name` is a long flag); added `approve-for-me`, `trust`, `worktree`, `remote`, `enable`, `disable` for `codex` and `plugin-url`, `chrome`, `worktree` for `claude`.
- **Acceptance criteria:**
  - [x] Each of these arguments returns `ErrForbiddenArg`; harmless flags such as `--ephemeral` still pass.
- **Depends on:** none.
- **Done (2026-12-22):** test: `TestDialectArgs`.

### - [x] CR-124 — P2 — A git failure is reported as a compile error of a correct program
- **Branch:** both.
- **Problem:** the Go sandbox (`openSandbox`, `internal/services/evaluation/compile.go`) lives under `base_dir`. When that folder is inside a git repository (for example a versioned home folder), `go build` asks git for a VCS stamp. If git fails there, the build exits with "error obtaining VCS status", and `RunProgram` returned `compile_error`.
- **Fix:** `GOFLAGS` of the sandbox includes `-buildvcs=false`.
- **Acceptance criteria:**
  - [x] A correct program under a folder with a broken `.git` builds and runs.
- **Depends on:** none.
- **Done (2026-12-24):** test: `TestRunProgramInsideBrokenRepo`.

### - [x] CR-125 — P3 — Three tests fail only on Windows
- **Branch:** both; the third only on `server`. Tests only.
- **Problem:** `TestChildSuspendedUntilAttached` resumed the child itself, so it could exit before `attach` opened its thread. `TestReadmeConfigKeysMatchExample` did not match a README checked out with CRLF. `TestKeyNeverLeaks` looked for `/logs/jobs/` in paths with backslashes.
- **Fix:** read the suspend count and leave the child suspended; normalise CRLF; compare with `filepath.ToSlash`.
- **Acceptance criteria:**
  - [x] All three pass on Windows.
- **Depends on:** none.
- **Done (2026-12-24).**

### - [x] CR-126 — P3 — Saving an untouched CRLF `profile.md` counts as an edit
- **Branch:** both.
- **Problem:** `saveProfile` normalises the form text to LF but compared it with the raw file. A file with CRLF (Notepad) was rewritten and backed up although nothing was edited.
- **Fix:** compare with the file's text normalised to LF.
- **Acceptance criteria:**
  - [x] The file keeps its bytes and no history entry is written.
- **Depends on:** none.
- **Done (2026-12-24):** test: `TestSettingsProfileCRLFUnchanged`.

## README review of both branches (2026-12-24, `main` at `bd28610`, `server` at `b037654`) — T22.29, T22.30 and T23.11

`README.md` was compared with the code of its own branch. The tests pass on both branches, so none of these is covered by a test. Each item says how it was confirmed.

- **T22.29, on both branches:** CR-127 (a code bug the README hides). Fix on `main` first, then port to `server`.
- **T22.30, on both branches:** CR-128 … CR-130 (README text). Do it after CR-127, because the backup text depends on it.
- **T23.11, only on `server`:** CR-131, CR-132. Do both before the T23.8 staging run.

### - [x] CR-127 — P2 — A full backup leaves out the learner's edited skills
- **Branch:** both.
- **Problem:** `internal/services/archive/archive.go:34` archives a folder named `skills`, but the app installs and reads skills in `.agent/<name>/SKILL.md` (`skills/skills.go:21`). No code writes `<base_dir>/skills`. The README ("a ZIP of the whole base folder", "a complete copy") and the settings page (`settings.archive.note`: "profile and skills") promise them. After a restore, `skills.Install` writes the default skills, so the learner's edits are lost without a message. Reproduced: edited `.agent/lesson-generator/SKILL.md` in a fresh base folder and ran `hub backup`; the ZIP held only `app.db`, `profile.md`, `AGENTS.md` and `manifest.json`. `archive_test.go:26` hides it, because its fixture uses `skills/s/SKILL.md`.
- **Fix:**
  - Add `.agent` to `dirs`; it includes the `SKILL.<version>.bak.md` files. Keep accepting `skills/` when restoring, so older ZIPs still work.
  - `server`: `SkipSkills` in `restore.go` must also skip `.agent/`. Otherwise an imported ZIP could replace the skills the server installs (prompt text chosen by the user).
  - An older hub refuses a ZIP with `.agent/` entries as an unsafe path. Say so in `INSTALL.md`, under "Restoring a full backup".
  - `.app/profile-history/` (old profile versions) is not in the ZIP either: add it, or name it as left out in the README and the settings note.
- **Required regression tests:** use `skills.Install` for the fixture instead of a hand-written path.
- **Acceptance criteria:**
  - [x] Edit an installed skill, back up, restore into an empty folder, start: the edit is still there.
  - [x] A ZIP made before this fix still restores.
  - [x] `server`: importing a ZIP with a changed `.agent/lesson-generator/SKILL.md` leaves the installed skill as it was.
- **Depends on:** none.
- **Done (2026-12-24, T22.29, both branches):** `dirs` in `archive.go` has `.agent` and `.app/profile-history`; `skills` stays so that older ZIPs restore. On `server`, `isSkill` makes `SkipSkills` cover `.agent/` too. `INSTALL.md` says what the ZIP holds and that an older hub refuses it. Tests: `TestEditedSkillsSurvive`, `TestRestoreTreesAccepted`; on `server` also `TestRestoreWithUntrusted`, `TestImportLocalBackup`. Checked with a real `hub backup`, `restore` and `serve` on `main`.

### - [x] CR-128 — P2 — README: install and build steps that do not work as written
- **Branch:** both.
- **Problem:**
  - The Windows build command `CGO_ENABLED=0 go build -o hub.exe ./cmd/hub` is POSIX syntax. Reproduced in PowerShell: "The term 'CGO_ENABLED=0' is not recognized"; `cmd.exe` has no such syntax either.
  - The config search order misses a place. When the current folder has neither `app.db` nor `config.toml`, `config.Load` reads `config.toml` in the OS data folder (`%LOCALAPPDATA%\LearningHub`, `~/.local/share/learninghub`) before the one in `%APPDATA%` or `~/.config`. Reproduced: with a file in both, the data folder won. `INSTALL.md` has the same gap.
  - The Platform badge links to `#installation-guide`; the heading's anchor is `#-installation-guide`, as in the table of contents.
  - "Go 1.26 or higher": `go.mod` asks for 1.26.4. An older 1.26 has to download that toolchain first.
- **Fix:** give a PowerShell line (`$env:CGO_ENABLED = "0"; go build -o hub.exe ./cmd/hub`) and keep the POSIX one for Linux, macOS and Git Bash; add the data folder as step 3 of the order in `README.md` and `INSTALL.md`; correct the anchor; write 1.26.4.
- **Required regression tests:** extend `cmd/hub/docs_test.go`: every `(#…)` link in the README matches a heading's GitHub anchor; the Go version in the README equals the one in `go.mod`. A config test for the order cwd → data folder → user config folder.
- **Acceptance criteria:**
  - [x] The Windows command builds `hub.exe` when pasted into PowerShell.
  - [x] The documented search order matches the config test.
  - [x] The link test fails on the old badge.
- **Depends on:** none.
- **Done (2026-12-24, T22.30, both branches):** as planned. The new link test also found the two table-of-contents links to headings with a U+FE0F emoji (Architecture, Configuration Reference): GitHub keeps that character in the anchor, so they are `#%EF%B8%8F-…` now. The data folder step is skipped when the current folder holds `app.db`; the docs say so. Tests: `TestReadmeAnchorsResolve`, `TestReadmeGoVersion`, `TestConfigSearchOrder`. The PowerShell line was run and built `hub.exe`.

### - [x] CR-129 — P3 — README: the CLI reference misses flags of `backup` and `restore`
- **Branch:** both.
- **Problem:** `--config` is listed for "serve, doctor, migrate, rebuild", but `backup` takes it too. `backup --out` is missing. `restore --from` and `--to` appear only in the command line, not under "Flags", and there is no backup or restore example. The command table of `INSTALL.md` has neither `backup` nor `restore`.
- **Fix:** complete the flag list; add one example of `hub backup --out …` and one of `hub restore --from … --to …`; add both rows to the table in `INSTALL.md`. The block is headed "Usage: hub <command> [flags]", but no command prints it: say that `hub <command> -h` shows a command's flags.
- **Required regression tests:** in `docs_test.go`, collect the commands and flag names from the CLI source and check that the README block names each one.
- **Acceptance criteria:**
  - [x] The test fails when a flag or command is added without a README entry.
- **Depends on:** none.
- **Done (2026-12-24, T22.30, both branches):** `TestReadmeCLIReference` reads the commands of `main` and every flag set from the source and compares them with the README block, also which commands take a flag. On `server` this needed `user` and `mail` with their flags in the block. The new examples were run with a real `hub`.

### - [x] CR-130 — P3 — README: behaviour text that no longer matches the app
- **Branch:** both. Found by reading the code.
- **Problem and correct text:**

| README says | The code does |
|---|---|
| Import: pick a rule, "or let the AI suggest", then Confirm | After the privacy notice is accepted, an upload queues chapter detection by itself (`autoDetect`) and applies the result. Confirm waits for it, or the learner picks "continue without AI" (`msg.draft.ai_pending`) |
| After a crash the user clicks "Retry" | `interrupted` and `rate_limited` jobs are queued again by themselves, up to `jobs.auto_retry` times (default 2). "Retry" is for after that, or for `auto_retry = 0` |
| Crash recovery "removes orphan staged files" | It also puts back an overwritten `lesson.md` from its copy, and leaves files that were changed since (CR-114) |
| One active job per topic "(lesson generation, exercise creation, or evaluation)" | Every topic job kind shares the topic's scope, also `qa`, `flashcards`, `drills`, `project`, `project_evaluate`, `recall`. A draft has its own scope |
| Lessons "in Persian" | In the language set by `language` (default `fa`) |
| "a ZIP of the whole base folder", "a complete copy" | Without `config.toml`, logs, `.app/backup` and temporary folders (`archive.go`) |
| `hub rebuild` does not recover: (list) | The list lacks the audit log, and broken-exercise marks *cleared* after the last evaluation (`rebuild.NotRecovered`) |
| Answer files `q01.py`, `q02.go` | `q01-<slug>.<ext>`, for example `q02-simple-calculator.go` |
| Write "beneath the `@hub` comment header" | Below the line `--- WRITE YOUR ANSWER BELOW THIS LINE ---`, which follows that header |
| Folder tree | Lacks `AGENTS.md`, `profile.md` and `.agent/` in the base folder, and `notes/`, `recall/`, `answers/vN/project/`, `reports/project-vN/` in a topic |
| `evaluate_parallelism` | Values above 3 are lowered to 3 |
| CI on Ubuntu: (list) | Also builds the two macOS binaries |

- **Fix:** correct each row in place and keep the README's length: one sentence each. In step 3 say that `deepest` is only the starting rule before the AI result.
- **Required regression tests:** a test that every entry of `rebuild.NotRecovered` has its keyword in the README; the rest is text.
- **Acceptance criteria:**
  - [x] Every row above is corrected on both branches.
  - [x] The two READMEs differ only in text about server mode.
- **Depends on:** CR-127 (what a backup holds).
- **Done (2026-12-24, T22.30, both branches):** every row corrected. "Continue without AI" imports every heading, not the chosen rule; the README says so. `INSTALL.md` had the same old text about retries and crash recovery and is corrected too. Test: `TestReadmeNamesNotRecovered`. The READMEs differ only in the server config block and the `user`/`mail` lines.

### - [x] CR-131 — P2 — README: server mode appears only in the config block
- **Branch:** `server`.
- **Problem:** the README names `mode = "server"` and its keys, and nothing else. A reader does not learn that it exists, and several sentences are wrong for it:
  - The CLI reference has no `hub user` (`add`, `list`, `disable`, `enable`, `reset-password`, `delete`, `admin`, `quota`, `rotate-master-key`) and no `hub mail test`. `backup`, `migrate` and `rebuild` refuse to run in server mode; the README does not say so.
  - "At least one CLI must be ready": in server mode only the Anthropic API is used, each user stores a key at `/settings/ai`, and `adapter.kind` has no effect (`newAdapter`).
  - "Inaccessible from external network adapters": the hub still listens on loopback, but a TLS proxy publishes it. Host and Origin are checked against `public_origin`, every page needs a session, and HSTS is sent.
  - "Open the file in your editor": server users answer in the browser (`/files/{id}/edit`, in local mode too); each save moves the old version to `history/`.
  - Sync, output-prediction drills, `compile_check`, `run_tests`, the editor command, and changing the tool or upgrading skills in Settings are off.
  - The folder tree lacks `accounts.db` and `users/<id>/`. `LEARNINGHUB_MASTER_KEY` is not named, and without a master key `serve` stops at start. `docs/server-deploy.md` is only mentioned in a comment, so the link test does not check it.
- **Fix:** one section "Server mode (many users)", at most about 40 lines, with an entry in the table of contents: what it is, a minimal config with the master key, a table "local / server" for the differences above, the operator commands, and a real link to `docs/server-deploy.md` for everything else. Add `user` and `mail` to the CLI reference. Mark the other affected sentences with "(local mode)" or a link to the section; do not repeat the deployment guide.
- **Required regression tests:** the CLI test of CR-129 also covers `user` and `mail`, with the `hub user` subcommands. (T22.30 already added both commands and their flags to the CLI reference, and the test checks them; the subcommands are named there but not tested.)
- **Acceptance criteria:**
  - [x] An operator who starts from the README reaches the deployment guide by a link that `TestDocLinksResolve` checks.
  - [x] No sentence outside the new section claims something that is false in server mode without saying "local mode".
- **Depends on:** CR-128 … CR-130, so the shared text is ported first.
- **Done (T23.11, 2026-12-24):** README section "Server Mode (many users)", `TestReadmeServerMode`.

### - [x] CR-132 — P3 — `hub doctor` always fails for a correctly configured server
- **Branch:** `server`.
- **Problem:** the README's first step is `hub doctor`, "you will see `[OK] ready`". In server mode it probes the host's own `ANTHROPIC_API_KEY`, which the server never uses for users' jobs, and names `<base_dir>/app.db`, which does not exist there. Reproduced with `mode = "server"` and no key in the environment: "no Anthropic credentials found", `[FAIL] not ready`, exit code 1. It says nothing about what the server does need: run right after it, `hub serve` stopped with "no master key".
- **Fix:** in server mode skip the AI probe and check what `serve` needs: `base_dir` is writable, the master key can be read and lies outside `base_dir`, `accounts.db` opens read-only if it exists and its schema is not newer than this hub, and the SMTP settings load if a host is set (send nothing). Refuse `--live` with a sentence. Keep the `--json` shape and add the new checks. Name the command in `docs/server-deploy.md`.
- **Required regression tests:** server mode with a good key and no `ANTHROPIC_API_KEY` → `ok`; no key, a key inside `base_dir`, a newer `accounts.db` → not ready, each with its own message; the check creates no file.
- **Acceptance criteria:**
  - [x] `hub doctor` ends with `[OK] ready` exactly when `hub serve` with the same config would start (a busy port aside).
  - [x] Local mode output is unchanged.
- **Depends on:** none.
- **Done (T23.11, 2026-12-24):** `cmd/hub/doctor_server.go`, `store.FileVersion` (reads `user_version` without making `-wal`/`-shm`), `TestDoctorServerMode`. It also checks the guest database (`.app/guest/app.db`) and that existing `.app` folders are writable, because `serve` stops on those too. In `--json`, `adapter` is `null`, and `mode` and `checks` are new, in server mode only.

---

## Windows and local acceptance (2026-12-25) — T22.31 and T23.8

### - [x] CR-133 — P2 — Windows: writing a file fails while a virus scanner has it open
- **Branch:** both. Found by flaky `internal/services/roadmaps` tests, then reproduced: with the target open for 150 ms by another program, `WriteAtomic` and `Rename` failed with "Access is denied".
- **Problem:** Windows refuses to replace or move a file that another program holds open without sharing deletion, and scanners do that to fresh files. A lesson, roadmap or answer could then fail to save.
- **Fix:** `fsx.RetryBusy` repeats the rename for up to 2 seconds on these two errors, on Windows only. On `server` the folder swap of a backup import uses it too.
- **Test:** `TestRenameWaitsForABusyFile`. The flood case of `TestRunProgram` also prints less now, because it missed its 3 s limit on a slow machine.
- **Done (T22.31, 2026-12-25).**

### - [x] CR-134 — P2 — The answer editor's style is blocked by the CSP
- **Branch:** `server`. **Problem:** the `style=` attribute in `editor.html` breaks `style-src 'self'`, so code was typed in a narrow box with a proportional font. **Fix:** class `code-editor` in `app.css`; email and password boxes get the common input style. **Test:** `TestTemplatesHaveNoInlineStyle`.

### - [x] CR-135 — P3 — Server users see the host's folders
- **Branch:** `server`. **Problem:** Settings showed the data folder, the database path and an `rm`/`cp` restore command, and the answers and project tabs showed full paths. A server user cannot use any of them. **Fix:** hidden in server mode, or shown relative to the user's own folder. **Test:** `TestServerModeHidesHostPaths`.

### - [x] CR-136 — P2 — Windows: free disk space was a constant
- **Branch:** `server`. **Problem:** `freeBytes` returned 4 EB, so `/healthz`, `/admin` and the import check never noticed a full disk. It matters now that the server edition runs on Windows. **Fix:** `GetDiskFreeSpaceEx`. **Test:** `TestFreeBytes`.
- **CR-134 … CR-136 done (T23.8, 2026-12-25).**

### - [x] CR-137 — P2 — The server serves nobody for 25 s after a start with 200 users
- **Branch:** `server`. Found by the load check of T24.9.
- **Problem:** `manager.start` opened every user's tenant before the first request was answered: 24.5 s and 2 GB with 200 users. Opening one tenant also wrote and deleted 14 temporary files, because `skills.Install` tried to write files that were already there.
- **Fix:** a start checks each database (schema, unfinished jobs) and opens only the users with unfinished jobs; the others open with their first request. `skills.Install` looks first. Now 0.8 s and 75 MB.
- **Test:** `TestStartOpensOnlyUsersWithJobs`, `TestLoad` (on request).
- **Done (T24.9, 2026-12-25).**

### - [x] CR-138 — P3 — The first view of `/admin` is slow with many users
- **Branch:** `server`. **Problem:** the folders of all users were walked one by one, 4 s for 200 users with 480 files each. **Fix:** four at a time; about 2.4 times faster when measured alone on 40 folders; next to the backups of a fresh start it can still take 4 s. A storage number is still kept for a minute. **Test:** `TestLoad`, `TestAdminPages`.
- **Done (T24.9, 2026-12-25).**

---

## Second review of both branches (2026-12-28, `main` at `154cf51`, `server` at `5036dd3`) — T22.34 and T23.13

Covers the code changed since the review of 2026-12-22, plus the server core. The tests pass on both branches, so none of these is covered by a test. CR-143 was found by reading `ci.yml`; the others were reproduced.

- **T22.34, on both branches:** CR-142, then CR-143, then CR-141. Fix on `main` first, then port to `server`.
- **T23.13, only on `server`:** CR-139, CR-140, then CR-144. Do CR-139 and CR-140 before anyone else gets access (T23.12).

### - [x] CR-139 — P2 — Rejected uploads stay in the server's temp folder
- **Branch:** `server`. `main` never copies the request, so it is not affected.
- **Problem:** `internal/httpserver/middleware.go:110` replaces the request with a copy (`r.WithContext`), and line 191 parses the form on that copy. `net/http` deletes a form's temp files only for the request it created itself, so every uploaded file over 1 MiB stays in the OS temp folder. Only `importArchive` deletes its own. Reproduced: `POST /settings/import` with an old CSRF token returned 403 and left the 30 MB file; `/roadmaps/drafts` left its file too. One try can leave a whole import upload (up to `sm.ImportLimit`), outside the user's quota, so a signed-in user can fill the disk.
- **Fix:**
  - In the middleware, right after `ParseMultipartForm`: if `r.MultipartForm != nil`, `defer r.MultipartForm.RemoveAll()`. It runs after the handler returns, and also on the 403 path and after a panic.
  - Remove the same `defer` from `importArchive` (`handlers_settings.go:647`); one place owns the cleanup.
- **Not covered:** a crash in the middle of an upload still leaves that one file until the OS cleans its temp folder.
- **Required regression tests:** `TestUploadTempFilesRemoved` through a real `httptest.NewServer` (a `ResponseRecorder` never runs the `net/http` cleanup), with `TMPDIR`, `TMP` and `TEMP` set to an empty folder.
- **Acceptance criteria:**
  - [x] The temp folder is empty after an import with a stale token (403), an accepted import, and a roadmap upload over 1 MiB.
  - [x] `TestImportLocalBackup` still passes.
- **Done (T23.13, 2026-12-28):** the middleware removes the files; `importArchive` no longer does. `TestUploadTempFilesRemoved` fails on the old code.
- **Depends on:** none.

### - [x] CR-140 — P2 — A crash during a save locks the learner out of their answer
- **Branch:** `server` (the editor also runs in local mode there; `main` has no editor).
- **Problem:** `replaceAnswer` (`internal/httpserver/handlers_editor.go:195`) renames the answer into `history/` and then writes the new file. If the process stops between the two steps, the answer file does not exist. Reproduced: the editor then opens empty with "file missing", and every later save returns 404, because `saveEditor` must read the old file first. The old text is still in `history/`, but the learner cannot reach it.
- **Fix:** never let the answer's name disappear.
  - Copy first: write the bytes `saveEditor` already read (`old`) to the next free `historyRel` with `fsx.WriteNew`; on `fsx.ErrFileExists` try the next number.
  - Then replace the answer in one step with `fsx.WriteAtomic`, the way `lessons.go:455` replaces `lesson.md`. `writeAnswer` becomes `(*fsx.Root).WriteAtomic`.
  - If the replace fails, remove the history copy just made, so a failed save changes nothing (CR-98). The rename back is no longer needed.
  - A crash between the two steps now leaves the old answer in place and one extra, identical history entry. That is harmless.
  - `AGENTS.md:34` says the new version is written with `fsx.WriteNew`. Change it to: the old version is copied to `history/` with `fsx.WriteNew`, then the answer is replaced with `fsx.WriteAtomic`. The rule itself, no answer is ever lost, stays.
- **Not covered:** an answer already lost this way before the fix; copy its newest `history/` file back by hand.
- **Required regression tests:** extend `editor_test.go`: replace `writeAnswer` with a function that checks, at the moment of the write, that the answer still has its old text and that the history copy exists.
- **Acceptance criteria:**
  - [x] That test fails on the old code and passes on the new.
  - [x] `TestAnswerEditor` (7 history entries after 5 concurrent saves), `TestAnswerEditorQuotaAndFailedWrite` and `TestProjectEditor` pass unchanged.
- **Done (T23.13, 2026-12-28):** copy with `WriteNew`, then `WriteAtomic`. The check at the moment of the write is in `TestAnswerEditorQuotaAndFailedWrite`; it fails on the old code.
- **Depends on:** none.

### - [x] CR-141 — P2 — Leftover backup files are never deleted
- **Branch:** both.
- **Problem:** `POST /settings/archive` builds `.app/work/archive-<n>.zip` (`handlers_settings.go:601`) and `.app/work/snapshot-<n>.db` (`internal/services/archive/archive.go:63`), and removes them with `defer`. A process that stops in between leaves them, each up to the size of the whole data folder. The hourly cleanup skips them: `clean` only takes folders with a numeric name, and `sweepTmp` only names that `fsx.IsTempName` knows. Reproduced on both branches: files dated a year ago survived `maintenance.Run`. On `server` they also count against the user's quota, and the user cannot delete them.
- **Fix:** in `sweepTmp` (`internal/services/maintenance/maintenance.go`), which already walks `.app`, also accept a path that matches `^\.app/work/(archive-\d+\.zip|snapshot-\d+\.db)$`. The existing one-hour limit stays. A file that is still being downloaded after an hour is safe on Linux; on Windows the removal fails, is logged and is tried again an hour later.
- **Note for `server`:** the cleanup of a signed-out user runs only when their database changed (`Due`), otherwise with their next visit. That is enough, because the quota matters to them only then.
- **Required regression tests:** extend `TestRunSweepsStaleTempFiles`: an old archive and an old snapshot are removed; a fresh one, and an old file with another name in `.app/work`, stay.
- **Acceptance criteria:**
  - [x] The test fails on the old code and passes on the new, on both branches.
- **Done (2026-12-28, both branches):** `staleArchive` in `maintenance.go`; five cases added to `TestRunSweepsStaleTempFiles`.
- **Depends on:** none.

### - [x] CR-142 — P2 — `make lint` fails on a clean checkout
- **Branch:** both.
- **Problem:** `Makefile:19` runs `staticcheck@latest`. The current version, v0.8.2, reports SA1019 for `parser.ParseDir` in `internal/httpserver/jobkinds_test.go:14` and exits with 1. The Linux CI job runs `make lint`, so it should fail too. It is the only finding on either branch. A floating version can break CI again on any day, without a change in this repository.
- **Fix:** pin `staticcheck@v0.8.2`, as `make vuln` pins `govulncheck`. In the test, replace `ParseDir` with `filepath.Glob("../domain/*.go")` and `parser.ParseFile` for each file.
- **Required regression tests:** none new; `TestJobKindsCoverDomain` must still find every `JobKind`.
- **Acceptance criteria:**
  - [x] `make lint` exits with 0 on both branches.
  - [x] Removing one kind from `jobKinds` still makes the test fail.
- **Done (2026-12-28, both branches):** as planned.
- **Depends on:** none.

### - [x] CR-143 — P2 — CI does not run on pushes to `server`
- **Branch:** the gap is on `server`. `ci.yml` is the same file on both branches, so change it on both.
- **Problem:** `.github/workflows/ci.yml:4` lists only `main`. A push to `server` runs no race, lint, vulnerability or Windows check, unless a pull request is open.
- **Fix:** `branches: [main, server]`.
- **Watch for:** under `-race`, `internal/httpserver` took 394 s here, next to other test runs, and `go test` stops a package after 10 minutes. If the first CI run comes near that, add `-timeout 20m` to the race step.
- **Required regression tests:** none; the check is the first run on GitHub, after the user agrees to a push.
- **Acceptance criteria:**
  - [x] A push to `server` starts both jobs, and both pass.
- **Done (changed 2026-12-28, first green runs checked 2026-12-29, both branches):** `ci.yml` and the CI line in `README.md`. Both jobs passed on `server` (`c754c1b`) and `main` (`57edb2a`).
- **First runs (2026-12-28):** both jobs started on `server` and failed, on `main` too, for two older reasons:
  - Windows: without `.gitattributes`, Git checks files out with CRLF and `gofmt -l` lists 302 of them. Fixed with `* text=auto eol=lf`.
  - Linux: `make test`, the race step and lint passed; `make vuln` failed because `go.mod` asked for Go 1.26.4, whose standard library has 28 known vulnerabilities this code can reach. Fixed with `go 1.26.12` (and the README). A local `make vuln` missed this: `govulncheck` switched to a newer toolchain by itself.
  - Race step (failed on `server` at `fbd23af`; the public API does not show which test): a local `-race` run found three timing problems. `serve` opened its port before it handled signals, so a signal in between killed it without a graceful shutdown (`cmd/hub/main.go`, `TestServeShutsDownGracefullyOnSIGHUP`): the handler now comes first. `TestLessonGenerateFlow` and `TestPollsDoNotWaitForWriter` had limits too tight for `-race`. The step now has `-timeout 20m`, because `internal/httpserver` took up to 537 s here.
  - `go vet` and the tests on Windows were skipped in these runs, after `gofmt` failed; they passed in the green runs.
- **Depends on:** CR-142, otherwise the first run fails on lint.

### - [x] CR-144 — P3 — A late 401 for the old API key marks the new key invalid
- **Branch:** `server`.
- **Problem:** the adapter reports a 401/403 without saying which key was refused (`internal/ai/anthropicapi/adapter.go:184`), and the callback marks whatever key is stored now (`cmd/hub/keyring.go:74`). Reproduced: a job started with the old key, the user saved a valid new key, then the 401 for the old one arrived. The new key was marked invalid, and all of the user's jobs waited until they saved it again. The user also gets a wrong "key invalid" email.
- **Fix:**
  - `client()` also returns the key it used; `Run` passes it on: `OnAuthRejected(fn func(key string))`. Never log it.
  - `keyring` gets a mutex and the current key. `Save` holds the mutex over `SaveKey` + `SetKey`, and `Delete` over `DeleteKey` + `SetKey`; the probe stays outside. The callback takes the mutex and does nothing when the refused key is not the current one. Without the mutex, a 401 between `SaveKey` and `SetKey` would still mark the new key.
  - Send the email after the mutex is released.
  - Remove the field `Config.OnAuthRejected`: nothing sets or reads it.
- **Required regression tests:** `TestLateRejectionKeepsNewKey` in `cmd/hub`: a fake API holds the first request, `Save` stores a new key, then the 401 is sent; the new key stays valid and no email goes out. Adapt `TestPerUserKey` to the new callback and check that it receives the refused key.
- **Acceptance criteria:**
  - [x] A 401 for the current key still marks it invalid and sends one email (`mail_test.go`).
  - [x] `go test -race ./cmd/hub ./internal/ai/anthropicapi` is clean.
- **Done (T23.13, 2026-12-28):** as planned. `TestLateRejectionKeepsNewKey` fails on the old code.
- **Depends on:** none.

---

## UI/UX review — 2026-12-29 (CR-145 … CR-155)

Found by using the app in Chrome (local and server mode, a stand-in AI, Persian and English, 1280 and 390 px, light and dark). Work order: T23.14 (`server` only), then T22.35 and T22.36 (`main` first, then `server`). Rules for every fix here: no inline script or style (CSP), every new string in both `fa.go` and `en.go`, and the page still works with JavaScript off.

### - [x] CR-145 — P1 — Text typed in the answer editor is lost
- **Branch:** `server`.
- **Problem:** two ways to lose an answer, both reproduced.
  - The session ends while the learner writes (14 days idle, 30 days in all, "sign out other sessions", a password reset). Save goes to `/login`, the text is gone, and signing in leads to `/topics` (`middleware.go`, step 2b; `auth.go:97`).
  - The learner follows a link or closes the tab with unsaved text. Nothing warns them; `app.js` has no `beforeunload`.
- **Fix:**
  - **Draft in the tab.** `editor.html` gets `data-draft="<user id>:<file rel path>"` on the form. `app.js` stores `{text, base}` under that key in `sessionStorage`, 500 ms after typing stops and again on submit. `sessionStorage`, not `localStorage`: it survives the trip to `/login` in the same tab and is gone when the tab closes, so an answer does not stay on a shared computer. The key uses the path, not the file id, because ids can change after a backup import.
  - **Restore.** When the editor opens and the draft differs from the text on the page, put the draft and its `base` (CR-146) back and show "Your unsaved text was restored" with a "Discard it" button. When they are equal, delete the draft.
  - **Clear.** Delete the draft when a page shows `data-saved` for that key (CR-147), and all drafts when the sign-out form is submitted.
  - **Warning.** `beforeunload` asks when any `textarea` has unsent text (`value !== defaultValue`, as `textFields` does today), except the form being submitted. This also covers notes, recall and questions. A page that shows the typed text again after an error needs `data-unsaved` on the form, because there `defaultValue` already equals the typed text.
  - **Back to the same page.** The gate redirects to `/login?next=<path and query>` for a GET, and for `POST /files/{id}/edit` (same path as its GET). Any other POST keeps plain `/login`. `login.html` carries `next` in a hidden field, also after a wrong password.
  - **Open redirect.** `safeNext` accepts only a value that starts with one `/`, has no `\` or control character, and parses with no scheme and no host. Anything else becomes `/topics`.
- **Known limit:** with browser storage blocked, an expired session still loses the text; the warning on leaving still works.
- **Required tests:** `TestLoginNext` (GET, editor POST, other POST, wrong password then right one); `TestSafeNext` (`//evil`, `/\evil`, `https://evil`, `javascript:`, empty, a good path with a query).
- **Acceptance criteria:**
  - [x] In a browser: type, end the session, Save, sign in → the editor opens with the typed text, and Save stores it.
  - [x] Leaving with unsaved text asks; leaving after Save does not.
  - [x] Another user who signs in in the same tab never sees the first user's draft.
- **Done (T23.14, 2026-12-29):** `sessionStorage` draft, leave warning and `next` as planned. `data-unsaved` is on the editor's error pages and on the notes form after a refused note; the job poll now treats it as unsent text too. Tests: `TestLoginNext`, `TestSafeNext`, `TestAnswerDraft` (app.js in node). Seen in Chrome in server mode: type, sessions ended from another browser, Save, wrong then right password, the text is back, Save stores it; a second user in the same tab sees no draft; signing out clears it.
- **Depends on:** CR-146 (`base`) and CR-147 (`data-saved`); do the three together.

### - [x] CR-146 — P1 — Two tabs editing one answer: the second save silently replaces the first
- **Branch:** `server` (also protects local mode, where the same file may be open in an editor on the computer).
- **Problem:** `saveEditor` never checks what the learner started from. The first save survives only in `history/`, which a server user cannot open.
- **Fix:**
  - The form carries a hidden `base`: `fsx.HashBytes` of the file as it was read. `editorPage` always sets it from the file on disk.
  - Under `editMu`, when `base` is present, differs from the hash of `old`, and `prev != text`: answer 409. The page shows the typed text, a message, the now-saved text in a `<details>`, and the new `base`. Pressing Save again then replaces it on purpose, and the replaced version goes to `history/` as usual.
  - Compute the new hash and the shown text from `old`, the bytes read under the lock, not from a second read.
  - No `base` (a page opened before the upgrade) saves as today.
- **Required tests:** `TestAnswerEditorConflict`: two forms with one base; the second gets 409, keeps its text, changes no file and adds no history entry; sent again with the new base it saves. The same text twice is not a conflict.
- **Acceptance criteria:**
  - [x] The test fails on the old code. `TestAnswerEditor`, `TestAnswerEditorQuotaAndFailedWrite` and `TestProjectEditor` pass unchanged.
- **Done (T23.14, 2026-12-29):** as planned, with one change: a page refused for another reason (422) keeps the **sent** `base`, not the hash of the file on disk; a fresh hash there would let the next Save replace the other tab's version without a word. A conflicting upload is shown in the text box. Test: `TestAnswerEditorConflict`.
- **Depends on:** none.

### - [x] CR-147 — P2 — The editor shows no question, and saving gives no confirmation
- **Branch:** `server`.
- **Problem:** `editor.html` shows only a file name such as `q01.md`, so the learner keeps switching pages. The exercises tab has no link to the editor. After Save the learner lands on the list with no message.
- **Fix:**
  - **Question.** For an exercise, find `ex_id` and the set's `exercises.md` through `exercises.answer_file_id`, cut it with `exercises.Section` and render it above the text box in `<details open>`. For a project file, show the brief the same way but closed, because it is long. If the file cannot be read, log it and show the editor without the question.
  - **Link.** In the `.ex-list` rows of the exercises tab (`topic.html`), add a button "Write the answer" to `/files/{{.AnswerFileID}}/edit`.
  - **Confirmation.** Redirect to the tab with `?saved=<file id>`. The answers and project tabs show "Answer saved" (`role="status"`) with `data-saved="<draft key>"` for CR-145. Look the id up like `editTarget` does; an unknown id shows nothing.
- **Required tests:** extend `TestAnswerEditor`: the page has this question and not the next one; the exercises tab links to the editor; the page after a save has the message. A set with a missing `exercises.md` still opens the editor.
- **Acceptance criteria:**
  - [x] At 390 px the question and the text box do not make the page scroll sideways.
- **Done (T23.14, 2026-12-29):** question, link and message as planned; `app.js` removes `?saved=` from the address, so a refresh does not repeat the message. The save now redirects to `…?saved=<id>`, so the `Location` that `TestProjectEditor` expects changed. Tests: `TestAnswerEditorQuestion`, `TestProjectEditor` (brief). No sideways scroll at 390 px in Chrome, with a wide code block and table in the question.
- **Depends on:** none.

### - [x] CR-148 — P2 — "Report" seems to do nothing
- **Branch:** both.
- **Problem:** the link reloads the page at the top; the report is below two tables. `admintopic.html` has `#report` in the same link, `topic.html:236-237` does not.
- **Fix:** add `#report` to both links in `topic.html`. The target `<h2 id="report">` exists.
- **Required tests:** extend the reports test in `exercises_test.go` to expect `&ex=q01#report`.
- **Done (T22.35, 2026-12-29):** `#report` on both links. Test: the reports test in `exercises_test.go`.
- **Depends on:** none.

### - [x] CR-149 — P2 — Admin: one-click disable, and an unsafe refresh after an invite
- **Branch:** `server`.
- **Problem:** "Disable" acts at once and sits next to "Reset password". After an invite or a reset without SMTP the address stays on the POST URL: a refresh sends the form again, and opening the address gives 405. The link has no copy button.
- **Fix:**
  - `data-confirm="<question with the email>"` on the disable button, `class="danger"`, and one delegated `click` listener in `app.js` that calls `confirm()` and prevents the submit on "Cancel".
  - Keep showing the link in the answer to the POST. **Do not** redirect with the token in the URL: it would reach the proxy's log and the browser history. Instead `admin.html` marks its page with `data-url="/admin"`, and `app.js` calls `history.replaceState` when the address differs, so a refresh is a plain `GET /admin`.
  - `GET /admin/invite` and `GET /admin/users/{id}/{action}` redirect to `/admin`. Register them so that `GET /admin/users/{id}/courses/…` keeps working.
  - Show the link in a read-only input with the existing `data-copy` button.
- **Required tests:** extend `TestAdminPages`: the two GETs redirect for an admin and stay 404 for others; the disable button has `data-confirm`; the token appears in no `Location` header.
- **Acceptance criteria:**
  - [x] In a browser: refresh after an invite shows `/admin`, asks nothing and creates no new link.
- **Done (T23.14, 2026-12-29):** as planned. `data-url` marks both the admin page and the message of CR-147. Test: `TestAdminPages`. In Chrome: a refresh after an invite sends no POST; Cancel on "Disable" does nothing.
- **Depends on:** none.

### - [x] CR-150 — P2 — `/jobs`, a job's page and `/topics` stay stale while a job runs
- **Branch:** both.
- **Problem:** only a topic's own page polls. The other three show "running" until the user reloads.
- **Fix:** poll only while something is active, so an idle page sends nothing.
  - **`/jobs`:** wrap the table in `<div id="job-list">`. When a listed job is `Active`, it gets `hx-get` with the current filters and page, `hx-trigger="every 5s"`, `hx-select="#job-list"` and `hx-swap="outerHTML"`. The filter form stays outside. Give the links an `id`, so htmx keeps the keyboard focus.
  - **`/jobs/{id}`:** the same around the status, times, error, steps and actions (`#job-live`). The technical `<details>` stays outside, so it does not close.
  - **`/topics`:** do **not** swap `#topic-results`; it holds open groups and half-filled forms. Give the status and badges of each row an `id`. When a topic is busy, `topic-results` ends with a poller (`every 10s`) that takes only the busy rows with `hx-select-oob` and replaces itself. With no busy topic left, the poller is gone.
- **Known limit:** with a status filter on, a row that no longer matches keeps its old badge until the next search or reload.
- **Required tests:** `poll_test.go`: each of the three pages has the poll attributes with an active job and none without; filters and page number are in the poll URL.
- **Acceptance criteria:**
  - [x] In a browser, on each page: a finished job shows without a reload; an open group, an open `<details>`, a half-filled target date and the keyboard focus survive a poll.
  - [x] `/topics` with 1000 topics and one busy topic: record the time of one poll. Over 300 ms, raise the interval.
- **Done (T22.36, 2026-12-29):** as planned; on a job's page the technical details moved below the actions, so they stay outside the refreshed part. A poll does not touch the groups (`app.js` restores them only after a search), and an error of a still active job is not announced again on every poll. Test: `TestListPagesPollWhileActive`. In Chrome on both branches (local mode, English, desktop width): all the points above. One poll of `/topics` with 1000 topics and one busy: median 31 ms on `main`, 43 ms on `server` (20 polls, at most 70 ms), so the interval stays 10 s.
- **Depends on:** none.

### - [x] CR-151 — P2 — A failed request is easy to miss, and does not say "sign in"
- **Branch:** both; the 401 part only `server`.
- **Problem:** `#flash` is at the top of the page and does not stick, so further down a lesson it is probably off-screen (read from the CSS, not measured). For an expired session it says "refresh", which loses the typed text. A 403 with `X-CSRF-Stale` reloads the page at once, also with unsent text on it.
- **Fix:**
  - `#flash` becomes `position: fixed` at the bottom of the window, above the content, in both themes; hidden in print.
  - On 401: "You are signed out. Sign in, then come back", with a link to `/login` in a new tab, so the text stays on the page. Build it with DOM calls, never `innerHTML`.
  - On `X-CSRF-Stale`: reload only when `textFields(document)` has no unsent text. Otherwise show "Copy your text, then reload the page". This is also what a learner meets after signing in again in the other tab.
- **Required tests:** both new `js.*` keys exist in both languages (`i18n_test.go` covers this); the rest in a browser.
- **Acceptance criteria:**
  - [x] In a browser, scrolled to the end of a lesson: an expired session shows the message in view and the typed note is still there; the message covers no focused field at 390 px.
- **Done (T22.35, 2026-12-29):** as planned. `showFlash` skips a message that is already shown, so a poll does not take the focus from the link; the page gets room below, so the message covers no focused field. In Chrome at 390 px: an expired session, signing in again in the other tab, and a stale token with and without typed text. The 401 link is only on `server`.
- **Depends on:** none.

### - [x] CR-152 — P2 — Phone layout: little content on the first screen, and one page scrolls sideways
- **Branch:** both.
- **Problem:** at 390 px (Persian, local mode) the header is 199 px high, the stepper takes two rows (its comment in `app.css` says one), and the lesson starts at 697 px of 844. In the English UI an opened Persian hint makes the exercises page 397 px wide.
- **Fix:**
  - `header nav` becomes one row that scrolls sideways (`flex-wrap: nowrap; overflow-x: auto`, links `flex: none`). `app.js` scrolls the current link into view inside the nav only.
  - Stepper at phone width: `flex-wrap: nowrap`, equal widths, smaller text. Touch targets stay 44 px.
  - Hints: move `dir` and `lang` from each `<li>` to the `<ol>` in `topic.html`. The numbers then sit on the side that has the padding.
- **Acceptance criteria (browser, 390 px, both languages, local and server mode with an admin):**
  - [x] The header is at most 110 px, the stepper is one row, and the lesson starts above 560 px (without a job card).
  - [x] No page is wider than 390 px, with hints open.
- **Done (T22.35, 2026-12-29):** as planned; on `server` the admin and account links moved into the nav, because they did not fit beside the buttons. In Chrome at 390 px, both languages, local mode and server mode with an admin: header 98 px, stepper one row, no page wider than 390 px with a hint open. The lesson starts at 546 px; while a finished job's card is shown it starts at 650 px. `/admin` itself was not opened.
- **Depends on:** none.

### - [x] CR-153 — P3 — Lesson text: wrong side for quotes and lists, tables without padding, code out of keyboard reach
- **Branch:** both.
- **Problem:**
  - A Persian blockquote has its bar on the left. `render.go` sets `dir="auto"` on the quote and on the paragraph inside it; the browser skips children that have their own `dir`, finds no text and picks left-to-right.
  - List items separated by blank lines produce the same markup (`<li dir="auto"><p dir="auto">`), so they have the same fault. Seen in the renderer's output, not yet in a browser.
  - The first column of a lesson table touches its border: `main td:first-child` wins over `.md td` (`app.css:142`).
  - A wide code block scrolls but cannot get keyboard focus (axe: serious).
- **Fix:**
  - `dirTransformer` no longer marks `Blockquote`, nor a `ListItem` in a loose list (`!list.IsTight`). They take the direction of the article; the paragraph inside keeps `dir="auto"`.
  - Write the lesson table rule as `main .md th, main .md td`.
  - `addCodeButtons` sets `tabIndex = 0` on each `pre`.
- **Required tests:** `render_test.go`: change the expected `<blockquote dir="auto">`; add a tight and a loose Persian list.
- **Done (T22.35, 2026-12-29):** as planned. Tests: `TestGolden`, `TestListItemDir`.
- **Depends on:** none.

### - [x] CR-154 — P3 — Exercise reports: scrambled date, English severity, a hash line
- **Branch:** both.
- **Problem:** `evaluation/report.go` writes the raw UTC time (shown as `29T09:50:51.964Z-12-2026` in right-to-left text), `[major]` in a Persian report, a `sha256:` line, and "70 از ۱۰۰" with two kinds of digits.
- **Fix:**
  - Date as `2026-12-29 09:50 UTC` inside a code span, which `app.css:288` already isolates left-to-right. The table above the report keeps showing local time.
  - Severity: جزئی، مهم، بحرانی.
  - Drop the visible `sha256:` line. **Keep** the `rawMarker` comment: `SplitReport` and `RawAnswer` need it.
  - Write "از 100", so both numbers match.
  - Old reports are never rewritten, so they keep the old look.
- **Required tests:** update `report_test.go:68` and `acceptance_test.go:237`; add a severity case. An old-format report still passes `SplitReport`.
- **Done (T22.35, 2026-12-29):** as planned; `summary.md` had the same date and digits, so it changed too. Tests: `TestReportSectionsAndScore`, `TestRawAnswerOldReport`.
- **Depends on:** none.

### - [x] CR-155 — P3 — Small text and form faults
- **Branch:** both, unless marked.
- **Fix:**
  - **Digits in Persian:** pass the numbers through `fa`: status counts (`topics.html:33`), line ranges (`draft.html:45,56`), `set.weight`, `rep.carried`. Ordered lists: `:lang(fa) ol { list-style-type: persian }`, without touching the lists that have no marker.
  - **"Why is it broken?" field** (`topic.html:133`): add `type="text"`.
  - **Failed login clears the email** (`server`): pass the address back to `login.html`, also when throttled, and focus the password.
  - **English plurals** ("1 days", "1 hints", "1 drills"): reword, with no plural code: "Days practised in this period: %s", "Hints used: %s", "Left: cards %s, drills %s".
  - **Confirm with 0 topics:** disable the button when the draft has no topics. The 422 stays as the real check.
  - **"Close my account"** (`server`): `class="danger"`.
  - **"Copy path" label:** the accessible name must contain the visible words: "Copy path of %s".
- **Required tests:** `auth_test.go`: a failed login shows the escaped email. Adapt existing tests that contain the old strings.
- **Done (T22.35, 2026-12-29):** as planned, also for the line range of the source tab. A changed selection swaps the confirm button too (`hx-swap-oob`), so it follows the ticks. Tests: `TestDraftChapterFlow`, `TestServerModeLoginFlow`.
- **Depends on:** none.

---

## INFO — Optional improvements (not defects)

- [x] **CR-I1** — Remove the port-less `Origin` entries; optionally require the configured port in the Host check (`internal/httpserver/middleware.go:47-54,88-93`).
- [x] **CR-I2** — Parse the form (or check `Content-Length`) on the header-CSRF path so oversized htmx bodies return 413 (`middleware.go:112-123`).
- [x] **CR-I3** — Document why `ReadTimeout`/`WriteTimeout` are unset (`internal/httpserver/server.go:68-73`).
- [x] **CR-I4** — Stream `serveFile` with `http.ServeContent`; give `/static/` a short `max-age` (`handlers_exercises.go:232`).
- [x] **CR-I5** — State in the TDD that each report embeds that exercise's rubric criteria (`evaluation/report.go:96-98`).
- [x] **CR-I6** — Add `CREATE INDEX idx_jobs_scope ON jobs(scope_key, id)`; order `claim` by `id` (`jobs/view.go:61`, `runner.go:263`).
- [x] **CR-I7** — Check the error from the deferred `PRAGMA foreign_keys = ON` and fail `Open` on error (`store/db.go:150`).
- [x] **CR-I8** — Join the maintenance goroutine before `db.Close` (`cmd/hub/main.go:325-353`).
- [x] **CR-I9** — Document environment inheritance (`ANTHROPIC_API_KEY`, `CLAUDECODE`) in `INSTALL.md`.
- [x] **CR-I10** — Re-check the prompt size after appending the retry note; align `>` vs `>=`; require a non-empty `Schema` in `Compose` (`ai/retry.go`, `ai/prompt/composer.go:82`).
- [x] **CR-I11** — Search for the answer marker only after the header lines (`fsx/answertpl.go:78-92`).
- [x] **CR-I12** — Put the analyze commit's two `UPDATE`s in one transaction (`services/roadmaps/analyze.go:172-184`).
- [x] **CR-I13** — Keep the phrase-list injection guard as an accepted risk (no action; tracked for visibility).
- [x] **CR-I14** — Verify Windows console-close shutdown in the manual checklist (`INSTALL.md`).

---

## Dependency Overview

```
CR-06 ─┬─> CR-05
       └─> CR-19 <── CR-18
CR-07 ──> CR-34          CR-03 ──> CR-33
CR-04 ──> CR-50, CR-52   CR-31 ──> CR-42
CR-02 ──> CR-27 ──> CR-29;  CR-02 ↔ CR-22 (same kill path)
CR-12 ↔ CR-48 (do together)   CR-20 ──> CR-46
CR-44 ──> CR-23, CR-39   CR-40 ──> CR-41
CR-09 ──> CR-35          CR-21 ──> CR-58 (govulncheck in CI)
CR-58 ──> CR-13, CR-24 (Windows verification)
CR-01..CR-04 ──> CR-56 (rebuild dist after Phase 1)
CR-03, CR-07, CR-41 ──> CR-57 (docs reflect decisions)
CR-142 ──> CR-143 (lint must pass before CI runs on server)
CR-146, CR-147 ──> CR-145 (the draft needs the base hash and the saved mark)
```

[warn]: docs/icons/triangle-alert.svg
