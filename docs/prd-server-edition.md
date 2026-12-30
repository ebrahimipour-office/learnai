# PRD — LearningHub Server Edition, Phase 1 (login + bring-your-own AI key)

| | |
|---|---|
| Status | Implemented (S1 – S7; T23.1 – T23.7 and T23.9 – T23.11 in `PROGRESS.md`). Open: S8, the acceptance run with a real key (T23.8), then on a staging server (T23.12). |
| Date | 2026-12-20 |
| Branch | `server` (forked from `main` at the end of Phase 22) |
| Scope | Phase 1 only: accounts, per-user API key, the existing app per user |

---

## 1. Summary

Today LearningHub is a single-user, local-first app: one process on `127.0.0.1:8787`, one base folder, one SQLite DB, and AI work done by a CLI on the user's machine (`agy`, `claude`, `codex`) or by the Anthropic API with a key from an environment variable.

The Server Edition runs the same app on a server for many users. A user signs in, saves the API key for their AI service, and then uses the app as they do locally: import a roadmap, generate lessons and exercises, answer them, get them graded, and review.

Phase 1 is deliberately small: **accounts, one API key per user, and full isolation of each user's data**. Everything else stays as it is today, or is turned off when it cannot work safely on a shared server.

## 2. Goals and non-goals

### Goals
- **G1.** A user can sign up or be invited, sign in, sign out, and change their password.
- **G2.** A user can save, replace, test and delete their own AI API key. The server never shows it back in full, never logs it, and never uses it for another user.
- **G3.** After sign-in, a user has the full local learning loop in the browser: roadmaps, lessons, exercises, answers, evaluation, reports, review, insights, jobs.
- **G4.** One user can never read, change or spend anything that belongs to another user: files, DB rows, jobs or key.
- **G5.** The server can run on one Linux host behind HTTPS, set up by one operator.

### Non-goals (Phase 1)
- Billing, plans or quotas sold by us: users pay their AI provider directly.
- Teams, sharing or public profiles. *(Sharing courses inside one server was added later: F-42 in [feature proposals](feature-proposals.md).)*
- SSO/OAuth sign-in, MFA, email verification, self-service password reset by email.
- Running learners' code on the server (`evaluation.run_tests`, drills, `compile_check`).
- CLI adapters (`agy`, `claude`, `codex`) on the server.
- Horizontal scaling and multiple app servers.
- Mobile apps.

## 3. Users

| Persona | Need |
|---|---|
| **Learner** | Has an API key, wants the app without installing a binary or a CLI. |
| **Operator** (us) | Deploys, invites users, resets passwords, backs up, watches health. Is not a learner. |

## 4. Key decisions (recommended defaults)

These are the choices this PRD assumes. Items marked **![warn] confirm** are in §11.

| # | Decision | Why |
|---|---|---|
| D1 | **One base folder per user** (`<data>/users/<user-id>/`) containing that user's own `app.db`, `topics/`, `roadmaps/` and `.app/`. A small separate **`accounts.db`** holds users, sessions and encrypted keys. | Reuses the whole existing app unchanged (`fsx.Root` per user, existing migrations, `hub backup`/`rebuild` per user). Isolation comes from the folder boundary, not from adding `user_id` to 30 migrations' worth of tables. |
| D2 | **API adapters only.** Phase 1 ships the existing `anthropic` adapter, with the key passed per job instead of read from the environment. **![warn] confirm** which other providers are needed. | CLI tools read the host's disk and use one host login: unsafe and not per-user. |
| D3 | **Keys encrypted at rest** (AES-256-GCM, master key from an environment variable or file outside the data folder). Jobs decrypt the key only in memory for the duration of the job. | Jobs run in the background and are retried automatically (`jobs.auto_retry`), so a key held only in the browser session would not work. |
| D4 | **Invite-only sign-up** in Phase 1: the operator creates users with `hub user add`; optional open sign-up behind a config switch, default off. **![warn] confirm** | Users bring their own key, so AI cost is theirs, but disk and CPU are ours. |
| D5 | **Server still binds to loopback**, behind a reverse proxy (Caddy or nginx) that terminates TLS. The app gets a configured `public_origin` used for Host/Origin checks. | Keeps the existing "loopback only" rule and the existing middleware; the proxy is the only public listener. |
| D6 | **Long-lived `server` branch**, with server-only code in new packages (`internal/accounts`, `internal/tenant`) and small, guarded hooks in existing code. `main` is merged into `server` regularly. | Keeps merges from `main` cheap. |
| D7 | **Answers are written in the browser.** The local app expects the learner to edit `answers/vN/qNN.ext` with their own editor; on a server there is no such access. | Without this, users cannot answer exercises or projects. |

## 5. Functional requirements

### 5.1 Accounts and sessions
- **FR-1** Sign in with email + password. Passwords hashed with argon2id (or bcrypt), from `golang.org/x/crypto`.
- **FR-2** Session cookie: random 256-bit ID stored hashed in `accounts.db`; `HttpOnly`, `Secure`, `SameSite=Lax`; 14-day idle expiry and 30-day absolute expiry; rotated on sign-in and on password change.
- **FR-3** Sign out ends the current session. Password change ends all other sessions.
- **FR-4** Every route except `/login`, `/healthz` and `/static/` requires a session; otherwise 303 to `/login` (or 401 for HTMX/JSON requests).
- **FR-5** Login throttling: 5 failures per email per 15 minutes, plus a per-IP limit. Error text never says whether the email exists.
- **FR-6** Operator CLI: `hub user add <email>` (prints a one-time password or invite link), `hub user disable`, `hub user reset-password`, `hub user list`, `hub user delete` (with confirmation; removes the user's folder and key).
- **FR-7** The existing CSRF token is bound to the session, not just to the process.

### 5.2 AI key ("bring your own key")
- **FR-8** Settings → *AI service*: pick a provider (Phase 1: Anthropic), paste the key, pick a model and effort from the list the key can see. On save the server calls `Probe` (lists models). An invalid key is rejected with the provider's reason and is not stored.
- **FR-9** After saving, only the provider, model, the last 4 characters and the time saved are shown. The full key is never returned by any page, log, job log, export or backup.
- **FR-10** Replace or delete the key at any time. Deleting it cancels the user's queued jobs with a clear reason; a running job finishes or fails on its own.
- **FR-11** Without a valid key, AI actions (lesson, exercises, evaluate, Q&A, batch, …) are disabled with a link to the key setting. Reading existing content still works.
- **FR-12** A provider error that means "bad key" (401/403) marks the key *invalid*, stops the user's queue, and shows a banner. Rate limits keep the existing `rate_limited` + `auto_retry` behaviour.
- **FR-13** The existing `daily_token_budget` becomes a per-user setting.

### 5.3 The learning app per user
- **FR-14** Every existing page and action listed in `internal/httpserver/server.go` works for the signed-in user against only their own folder and DB, except those in §5.4.
- **FR-15** **In-browser answer editor** on the exercises page and the chapter project page: a monospace textarea per exercise (with the starter code as initial content), Save and Upload file. Saving keeps the previous content as history (`answers/vN/history/qNN.NNNN.ext`, same pattern as `lesson/history/`), so no answer is ever lost. Size and extension limits from `[limits]` and `[exercises]` apply.
- **FR-16** Roadmap import works by paste and file upload (already exists); the bundled sample stays.
- **FR-17** *Settings → Full backup* downloads a ZIP of the user's own folder, minus `.app/logs` and anything key-related.
- **FR-18** The privacy notice (`/settings/privacy`) is rewritten for the server: what is sent to the AI provider, what the server stores, and that the operator can technically access stored data.

### 5.4 Turned off in the Server Edition
| Feature | Why | In the UI |
|---|---|---|
| `agy` / `claude` / `codex` adapters, CLI doctor | Host disk and host login | Hidden |
| `POST /files/{id}/open`, `[editor]` | Opens an editor on the server | Hidden |
| `/sync` (scan disk for moved files) | Users have no disk access | Hidden |
| `evaluation.run_tests`, output-prediction drills, `compile_check` | Run or build learner code on a shared host | Hidden; evaluation is AI-only |
| `hub restore` from the UI, skill upgrade from the UI | Operator actions | Operator CLI only |
| `base_dir`, `listen`, adapter binaries in user settings | Server config | Not user-editable |

### 5.5 Jobs and fairness
- **FR-19** One job runner per active user, each with today's rules (one active job per topic, single jobs before batch jobs).
- **FR-20** A global limit on concurrent AI jobs across all users (`server.max_concurrent_jobs`, default 4) and a per-user limit (default 1). Queued jobs show their position.
- **FR-21** A user's runner is started on their first request or at server start if they have queued jobs, and stopped after an idle period. Crash recovery (`commit_journal`) runs per user folder as today.
- **FR-22** `max_tokens` and the existing timeouts are server settings; users can pick model and effort only.

### 5.6 Operator
- **FR-23** `hub serve --server` (or `mode = "server"` in config) turns on everything in this PRD; without it the binary behaves exactly as the local app.
- **FR-24** Structured JSON logs to stderr with user ID (never email or key) and job ID.
- **FR-25** Nightly backup of `accounts.db` and each user's `app.db` (reuse `backup_keep`), plus a documented restore for one user.
- **FR-26** `/healthz` stays public and reports DB and disk-space status only.

## 6. Non-functional requirements

| Area | Requirement |
|---|---|
| Isolation | Every request resolves the user from the session and gets that user's `fsx.Root` and DB handle; no handler receives a path or DB outside it. A user ID in a URL is never trusted. |
| Security | TLS at the proxy; HSTS; existing CSP, CSRF, Host/Origin checks against `public_origin`; `X-Forwarded-*` trusted only from the loopback proxy. |
| Secrets | Master key never in the repo, config file or data folder. Rotating it re-encrypts all keys with a CLI command. |
| Privacy | Job logs (`.app/logs/jobs/`) keep prompts and responses as today but are redacted of the key; retention from `log_retention_days`. |
| Scale (Phase 1) | ≤ 50 registered users, ≤ 10 active at once, on 2 vCPU / 4 GB / 40 GB disk. |
| Per-user storage | Soft limit per user (default 500 MB) shown on Settings; imports and jobs refused above it. |
| Build | Still `CGO_ENABLED=0`, `modernc.org/sqlite`, one binary. |
| Languages | Persian and English UI, as today; login and key pages translated in both. |

## 7. User flows

1. **First sign-in:** invite link → set password → privacy notice → *AI service* page (empty) → paste key → models listed → save → `/topics` with the sample roadmap offer.
2. **Daily use:** sign in → `/review` or `/topics` → generate lesson → generate exercises → write answers in the editor → *Evaluate* → report.
3. **Bad key:** a job fails with 401 → banner "Your API key was rejected" → user replaces key → *Retry* on the failed job.
4. **Leaving:** user downloads full backup → operator runs `hub user delete` → folder and key are gone.

## 8. Acceptance criteria

- **AC-1** Two users A and B: B cannot open any of A's topic, file, job, report or backup URLs (404, not 403), including by guessing numeric IDs. Automated test over every route in `server.go`.
- **AC-2** A's key is never used for B's job: a test with two fake keys and a fake provider checks the key on each request.
- **AC-3** The key does not appear in any HTTP response, log file, job log, backup ZIP or `accounts.db` in plain text (grep test).
- **AC-4** Signed-out requests to every non-public route get 303/401; a session from before a password change no longer works.
- **AC-5** A learner can finish the whole loop (import → lesson → exercises → answer in the editor → evaluate → report) with only the browser.
- **AC-6** Saving an answer twice keeps the first content in history; evaluation uses the latest.
- **AC-7** Features in §5.4 are not reachable: hidden in the UI and refused (404) by the server.
- **AC-8** With 3 users each starting a batch, no more than `server.max_concurrent_jobs` AI calls run at once and every user's jobs progress.
- **AC-9** Restarting the server during a job leaves it `interrupted` and retryable, per user, as today.
- **AC-10** The same binary without `--server` passes the whole existing test suite unchanged.

## 9. Milestones (proposed task list)

| Task | Content | Size |
|---|---|---|
| S1 | Branch, `mode = "server"` switch, `public_origin`, trusted proxy, refuse §5.4 features | S |
| S2 | `internal/accounts`: `accounts.db`, users, argon2id, sessions, login/logout pages, throttling, `hub user …` CLI | M |
| S3 | `internal/tenant`: per-user folder, DB handle, runner lifecycle, request → tenant middleware; isolation test (AC-1) | L |
| S4 | Encrypted key store, *AI service* settings page, per-job key injection in `anthropicapi`, invalid-key handling | M |
| S5 | In-browser answer editor with history, for exercises and project | M |
| S6 | Global/per-user job limits, queue position, per-user token budget and storage quota | M |
| S7 | Privacy notice, backups, deployment guide (systemd + Caddy), operator runbook | S |
| S8 | Acceptance run on the local computer with a real key ([server-local.md](server-local.md)), desktop and 390 px. The run on a staging server (AC-1 … AC-10) is deferred until there is a host (decision 2026-12-25, T23.12) | S |

## 10. Risks

| Risk | Mitigation |
|---|---|
| Stored keys leak (server breach, backup leak) | Encryption with a master key kept outside data and backups; key never in logs; users can delete keys; document the risk in the privacy notice. |
| Prompt injection in a roadmap or answer tries to make the model reveal another user's data | The model never sees another user's data: each job's input comes only from that user's folder (existing sandbox design). |
| `server` branch drifts from `main` | Server code in new packages; small hooks; merge `main` into `server` at least every phase. |
| One heavy user starves others | Global and per-user job limits; storage quota; batch limit (`batch_max`). |
| Many SQLite files and open handles | Close idle tenants' DB handles and runners; Phase 1 scale is small. |
| AI-only grading is weaker without `run_tests` | Stated in the UI; secure code execution is a later phase. |

## 11. Open questions (answered)

**Answers:** 1 → Anthropic only in Phase 1; a second provider is planned for Phase 2 (S16). 2 → invite-only. 3 → encrypted on the server. 4 → an invited group, not the public (2026-12-22). 5 → yes, built in Phase 2 (S15). The original questions:

1. **Providers:** which AI services must Phase 1 support? Anthropic exists today; OpenAI, Gemini or an OpenAI-compatible endpoint each need a new adapter and output-schema testing.
2. **Sign-up:** invite-only (recommended), or open sign-up?
3. **Key storage:** encrypted on the server (recommended; needed for background jobs), or only for the browser session (then jobs stop when the user closes the tab)?
4. **Who operates it:** an internal team only, or public users? This decides the privacy text, terms of use and whether email (verification, password reset) is needed in Phase 1.
5. **Migration:** should a local user be able to upload a `hub backup` ZIP to start their server account? (Easy with D1, but adds an upload-validation surface.)

## 12. Later phases (not in Phase 1)

Phase 2 is specified in [prd-server-edition-phase-2.md](prd-server-edition-phase-2.md). The original list:

Email verification and reset, OAuth sign-in, more providers, sandboxed code execution for `run_tests`/drills, a code editor component, admin web UI, usage dashboard, sharing roadmaps between users, Postgres/multi-node if scale needs it.

[warn]: icons/triangle-alert.svg
