# PRD — LearningHub Server Edition, Phase 2 (self-service accounts, admin pages, safe code execution)

| | |
|---|---|
| Status | Approved 2026-12-22; tasks T24.1 – T24.9 (S9 – S17) in `PROGRESS.md`. Done as of 2026-12-25: S9, S10, S11, S12, S15 and the local part of S17. Open: S13 and S14 (waiting for a host), S16 (provider not chosen), and the load check on a real host (T23.12). |
| Date | 2026-12-22 |
| Branch | `server` |
| Builds on | [Phase 1 PRD](prd-server-edition.md). Numbering continues from it (D8, FR-27, AC-11, S9, …). Everything in Phase 1 still holds unless this document says otherwise. |
| Entry condition | The Phase 1 acceptance run on the local computer (T23.8) has passed; work can start earlier. There is no host yet (decision 2026-12-25), so for now the server edition is used locally, see [server-local.md](server-local.md). Nothing is opened to other people before the staging run (T23.12). |

---

## 1. Summary

Phase 1 put the app on a server: invited users sign in, save their own Anthropic key and work in isolation. Three things still hold it back:

1. **The operator is in the loop for everything.** A forgotten password, an invite or a "why is my job waiting" question all need someone with a shell on the server.
2. **Learning is weaker than in the local app.** Answers are graded by the AI alone: compile checks, hidden Go tests and output-prediction drills are off, because running learner code next to other users' data is unsafe.
3. **Phase 1 left known gaps**: a shared token budget, no queue position, no visible quota, and backups that miss inactive users (§5.1).

Phase 2 fixes these three. It also lets a local user bring their data along and, if needed, adds one more AI provider.

## 2. Goals and non-goals

### Goals
- **G6.** A user can recover a forgotten password and close their account without the operator.
- **G7.** The operator can do daily user management in the browser, without seeing any learning content. *(Last part replaced by D15 in [Phase 3](prd-server-edition-phase-3.md).)*
- **G8.** Go answers are compiled and tested on the server as in the local app, and that code cannot reach users' data, keys or the network.
- **G9.** A local user can move to the server with their full history.
- **G10.** Every Phase 1 requirement that shipped partially is complete.

### Non-goals (Phase 2)
- Billing, plans, teams, public profiles, sharing roadmaps between users. *(The last one was added later, for admins to publish: F-42 in [feature proposals](feature-proposals.md).)*
- OAuth/SSO and MFA.
- Running languages other than Go (the Go-only decision of 2026-12-06 stands).
- A full code editor component. The textarea editor stays.
- Postgres, multiple app servers, mobile apps.
- User-entered provider URLs: they would let a user make the server call internal addresses.

## 3. Users

| Persona | New need in Phase 2 |
|---|---|
| **Learner** | Reset a password alone, see queue position and storage use, get tested feedback on Go code. |
| **Local user moving over** | Upload a full backup and continue where they stopped. |
| **Admin** (new) | A normal account with an admin flag: invites, disables and helps users from the browser. |
| **Operator** | Still owns the host: deployment, SMTP, sandbox, master key, restore, deleting other users' accounts. |

## 4. Key decisions (recommended defaults)

Items marked **![warn] confirm** are in §11.

| # | Decision | Why |
|---|---|---|
| D8 | **Sign-up stays invite-only.** Invites can be sent by email. **![warn] confirm** | An emailed invite already proves the address, so no separate verification flow is needed. Open sign-up would also need abuse protection and terms of use. |
| D9 | **Email through an operator-supplied SMTP server**, optional. Without it the app works as in Phase 1. **![warn] confirm** | Keeps the app free of a mail vendor. Go's standard library can send it, so no dependency is added. |
| D10 | **Learner code runs outside the hub process**, in a one-shot sandbox under a different Unix user. systemd starts it for each run through a Unix socket and runs the same `hub` binary. **![warn] confirm** | Today's guard (import allowlist, closed environment, timeout) runs code as the hub's own user. That is acceptable on the learner's computer, but on the server one bypass would expose every user's data and the master key. Resource limits and cleanup come from systemd, with no container runtime to operate. |
| D11 | **If the sandbox is missing or broken, code is not run.** Never fall back to running it in the hub. | A silent fallback would undo D10. |
| D12 | **Admin pages show accounts and numbers, never content.** Deleting another user's account stays CLI-only. | Limits what a stolen admin session can do and keeps the privacy promise simple. **Replaced by D15 in [Phase 3](prd-server-edition-phase-3.md):** admins may read content, read-only. |
| D13 | **Import replaces an empty account only**, never merges. | Merging two histories is ambiguous and could lose data. |
| D14 | **At most one new AI provider**, one active provider per user. **![warn] confirm which, or none** | Each provider needs an adapter and testing of structured output for every job kind. |

## 5. Functional requirements

### 5.1 Finish Phase 1

Gaps recorded in `PROGRESS.md` when T23.4–T23.7 were closed.

- **FR-27** (completes FR-13) `daily_token_budget` is per user: each user sets their own on Settings. The config value is the default and does not cap the user's choice, because users pay for their own tokens.
- **FR-28** (completes FR-20) A queued job shows how many of the user's own jobs are ahead of it. When only the global limit holds it back, it says "waiting for a free slot on the server", without revealing anything about other users.
- **FR-29** (storage quota, Phase 1 §6) Settings shows storage used and the limit. At 80% a notice links to the backup download. How a user can free space is open question 6.
- **FR-30** (completes FR-25) The nightly backup covers every user's `app.db`, including users who were not active that day. A database unchanged since its last backup is skipped.
- **FR-31** (completes FR-11) Without a valid key, AI buttons are shown disabled with a link to the key page. The server-side redirect stays as the real check.
- **FR-32** (completes FR-15) The answer editor accepts a file upload as well as pasted text, with the same size and text checks. The previous version goes to history as today.
- **FR-33** The `[server]` keys are documented in `config.example.toml` and the README.

### 5.2 Email and self-service accounts
- **FR-34** SMTP settings in `[server.smtp]`: host, port, user, sender, and a password file (or environment variable) outside `base_dir`. TLS is required. `hub mail test <address>` sends a test message.
- **FR-35** "Forgot password" on the sign-in page. The answer is the same, and takes the same time, whether or not the address exists. The link is single-use and valid for 1 hour.
- **FR-36** Asking for a reset changes nothing by itself: the current password and sessions keep working until the link is used. (The operator's `reset-password` ends them at once, so it cannot simply be reused.) Using the link ends all sessions.
- **FR-37** Reset requests are limited to 3 per address per hour, plus a per-IP limit. Disabled users get no email.
- **FR-38** The user is emailed when their password changes, when their API key is replaced or marked invalid, and when their account is closed. Emails never contain a password, a key or learning content.
- **FR-39** *Account* lists active sessions (created, last used) with "sign out everywhere else". IP and browser are not stored.
- **FR-40** *Account → Close account*: offers the full backup, asks for the password, then uses the existing deletion path (jobs stopped, folder removed, id never reused). The page and the privacy notice say how long older server backups may still hold the data.
- **FR-41** Links in emails are built only from `server.public_origin`, never from request headers. Emails are in the user's UI language.
- **FR-42** Without SMTP, "Forgot password" says to contact the operator, and invites and resets print a link as today.

### 5.3 Admin pages
- **FR-43** `hub user admin <email> [--remove]` grants or removes the flag. It cannot be changed from the browser.
- **FR-44** `/admin` lists users: email, status (invited, active, disabled), created, last seen, storage used, key state (none, valid, invalid), jobs in the last 7 days and tokens in the last 30 days.
- **FR-45** Actions: invite, resend invite, send reset link, disable, enable. An admin cannot disable themselves.
- **FR-46** With SMTP on, invite and reset links go only to the user and are never shown to the admin. Without it the link is shown once, and that is recorded.
- **FR-47** Every admin action is stored in an audit table (who, what, which user, when) for 1 year and shown on `/admin/audit`.
- **FR-48** A server status block shows free disk, open users, running and queued jobs, the last backup time, and sandbox and mail status.
- **FR-49** Non-admins get 404 on every `/admin` route. Admins have no route to another user's topics, files, jobs, reports, notes or key digits. *(Second part replaced by D15 – D17 in [Phase 3](prd-server-edition-phase-3.md); key digits stay hidden.)*

### 5.4 Sandboxed Go execution
- **FR-50** With `server.sandbox_socket` set, the server offers the compile check, hidden tests (`run_tests`), chapter project tests and output-prediction drills. The existing rules on allowed imports and directives still apply first. Without the setting, everything behaves as in Phase 1.
- **FR-51** The hub sends the sandbox only the source files, the kind of run and the time limit. No user ID, path, key or database crosses the socket.
- **FR-52** Each run gets a fresh environment under its own Unix user, with no network, no view of `base_dir` or `/etc/learninghub`, a private temporary folder, and nothing left afterwards.
- **FR-53** Limits per run, set by the operator (starting values, to be tuned in S13): 512 MB memory, 1 CPU, 64 processes, 100 MB of disk, and the existing test timeout. At most 2 runs at once on the server.
- **FR-54** A wrong answer and a sandbox problem are never confused. If the sandbox is down, full or killed by a limit outside the learner's control, the check is recorded as *skipped* and grading continues with the AI only. If the learner's code hits the memory or time limit, the report says so.
- **FR-55** The user opts in on Settings, as in the local app, with a text that fits the server.
- **FR-56** At start and every hour the hub runs a known program through the sandbox, plus one that tries to open a network connection and to read `base_dir`. If the known program fails, or either attempt succeeds, code execution is turned off and the admin page and log say why.

### 5.5 Import a local backup
- **FR-57** An empty account (no topics) can upload the ZIP from *Settings → Full backup*. It goes through the existing `archive.Restore` checks (paths, sizes, hashes, database integrity, schema version).
- **FR-58** The upload limit is separate from the normal one and never above the storage quota. The unpacked size declared in the manifest is checked against quota and free disk before anything is written.
- **FR-59** The import unpacks into a new folder and is swapped in only after every check passes, with the user's jobs and database closed. On failure the account stays as it was.
- **FR-60** The uploaded database is untrusted. Files in it are reached only through `fsx.Root`; triggers and views that are not ours are refused; queued or running jobs are marked interrupted so nothing starts spending by itself; settings that only make sense locally (chosen CLI tool, its models) are dropped.
- **FR-61** AI skills in the ZIP are ignored and the server's own are used.
- **FR-62** `docs/server-deploy.md` documents the reverse-proxy body size and timeout for this upload.

### 5.6 Second AI provider (only if confirmed in §11)
- **FR-63** The AI service page offers the providers enabled in config. A user has one key and one active provider; changing provider replaces the key after a successful probe.
- **FR-64** The new adapter follows the same `ai.Adapter` contract: JSON only, no disk or tool access, token usage reported, and the same meaning for bad key, rate limit and timeout.
- **FR-65** A provider is enabled only after every job kind passes schema validation on the sample roadmap in Persian and English, with the results recorded in the repo.
- **FR-66** The privacy notice names the provider actually in use. Switching asks the user to accept it again.

## 6. Non-functional requirements

| Area | Requirement |
|---|---|
| Isolation | Phase 1 rules unchanged. The sandbox is a second boundary, tested from inside with hostile programs. |
| Security | SMTP password handled like the master key: outside `base_dir`, never logged. Reset tokens stored hashed, as invites are. |
| Listening | The hub still listens only on loopback. The sandbox uses a local Unix socket that only the hub's user can open. |
| Local mode | Without `mode = "server"`, behaviour and tests are unchanged (AC-10). |
| Database changes | `accounts.db` has no versioned migrations today, only `CREATE TABLE IF NOT EXISTS`. It gets them before any table changes, with a backup first and refusal to open a newer schema. |
| Scale | Target 200 registered users and 20 active at once on 4 vCPU / 8 GB. Measured in S17 on a Windows laptop limited to 4 CPUs: met (`server-deploy.md` §8). Still to do on the real host. |
| Build | `CGO_ENABLED=0`, one binary, no new Go dependency expected. The sandbox needs a Go toolchain and systemd on the host. |
| Languages | All new pages and emails in Persian (RTL) and English, usable at 390 px. |

## 7. User flows

1. **Forgotten password:** sign-in page → "Forgot password" → email → new password → all sessions ended → sign in.
2. **Invite:** admin enters an address → user gets the email → sets a password → continues with the Phase 1 first sign-in.
3. **Moving from local:** local app → Settings → Full backup → new server account → *Import a backup* → checks → `/topics` with full history → add API key.
4. **Tested answer:** learner turns on code checks → saves a Go answer → *Evaluate* → code runs in the sandbox → the report shows the test result next to the AI feedback.
5. **Leaving:** Account → Close account → download backup → password → confirmation email → folder and key are gone.

## 8. Acceptance criteria

- **AC-11** The reset page gives the same response for known, unknown and disabled addresses. A link works once, expires after 1 hour, and an unused request leaves the old password working.
- **AC-12** A request with a forged `Host` or `X-Forwarded-Host` never produces an email link to another origin.
- **AC-13** A non-admin gets 404 on every `/admin` route, and an admin gets 404 on another user's content (the AC-1 test extended to both). *(Second part replaced by AC-25 in [Phase 3](prd-server-edition-phase-3.md).)*
- **AC-14** Every admin action leaves exactly one audit row.
- **AC-15** Hostile programs run **with the import allowlist bypassed** cannot read `base_dir`, `/etc/learninghub` or another run's files, cannot open a network connection, and cannot leave a process or file behind.
- **AC-16** An endless loop, a fork bomb, unlimited allocation and unlimited output each end within the limits while the hub keeps answering `/healthz`.
- **AC-17** With the sandbox stopped, an evaluation still completes, its code check is *skipped*, and no learner code runs in the hub.
- **AC-18** Export locally, import on the server: topics, attempts, scores, cards, notes and reports match, and no job starts by itself.
- **AC-19** A tampered, oversized, newer-schema or truncated ZIP is refused and the account is unchanged. The same holds if the server is killed in the middle of an import.
- **AC-20** A user inactive for a week with changes since their last backup has a fresh one after the next nightly run.
- **AC-21** Two users with different token budgets: one reaching theirs does not affect the other.
- **AC-22** A Phase 1 data folder starts under Phase 2 with all users, sessions and keys intact.
- **AC-23** The key and the SMTP password appear in no response, log, job log, email, ZIP or plain-text database field. This also covers the parts of AC-3 that Phase 1 did not automate.

## 9. Milestones (proposed task list)

| Task | Content | Depends on | Size |
|---|---|---|---|
| S9 | Phase 1 gaps (FR-27 – FR-33) and the full AC-3 secret test | — | M |
| S10 | Versioned `accounts.db` migrations (AC-22) | — | S |
| S11 | SMTP, password reset, notices, sessions list, close account (FR-34 – FR-42) | S10 | M |
| S12 | Admin flag, pages and audit (FR-43 – FR-49) | S10; S11 for sending links | M |
| S13 | **Sandbox trial:** prove D10 on the real host with the AC-15 and AC-16 programs, and measure time per run | staging host | S |
| S14 | Sandbox in the product (FR-50 – FR-56) | S13 | L |
| S15 | Import a local backup (FR-57 – FR-62) | S9 (quota) | M |
| S16 | Second provider (FR-63 – FR-66), only if confirmed | §11 answer | L |
| S17 | Load check, runbook and privacy text update, acceptance (AC-11 – AC-23): locally first, the parts that need a real host with T23.12 | all | M |

**Recommended order:** S9 → S10 → S11 → S12, with S13 early because it can change the design of S14. S15 and S16 are independent. If Phase 2 must be cut, drop S16 first, then S15.

**Main unknown in S13:** Go's build cache. A cache shared by all runs could be poisoned by one user for the next, while an empty one makes every run compile the standard library. The trial should test a prebuilt read-only cache.

## 10. Risks

| Risk | Mitigation |
|---|---|
| Learner code escapes the sandbox | Import allowlist, then a separate user, no network and no view of data. Hostile tests (AC-15), hourly self-check (FR-56), off by default. A kernel flaw remains possible; if sign-up is ever opened to the public, move the sandbox to its own machine. |
| Sandbox runs are too slow or heavy for the host | Measured in S13 before S14 starts; at most 2 at once. |
| Reset emails land in spam or are abused | Operator documents SPF/DKIM for the sender domain; `hub mail test`; request limits. |
| A stolen admin session | No content access, no deletion, links go to the user, every action audited. |
| A crafted backup attacks the server | Treated as untrusted (FR-58 – FR-61), separate folder, swap only at the end. |
| The `server` branch drifts from `main` | Sandbox and import reuse the existing evaluation and archive code. Merge `main` before S9 and again before S17. |

## 11. Open questions (need a decision)

**Answered 2026-12-22:** 1 → an invited group. 5 → yes, build the import (S15). 6 → the operator raises the quota (`hub user quota <email> <MB>`, done in S9); learners cannot delete topics for good. 4 → a second provider is wanted (S16), but **which one is still open**. 2 (SMTP) and 3 (host) are still open.

1. **Audience:** an internal team or public users? This was Phase 1 question 4 and has no recorded answer. This PRD assumes **an invited group**. Public users would add open sign-up, address verification, abuse protection and terms of use, and would raise the bar for the sandbox. *Blocks the scope of S11 and S14.*
2. **SMTP:** is there a mail server and sender address to use? *Blocks releasing S11; without it only the no-SMTP path (FR-42) works.*
3. **Host:** will production be Linux with systemd, where we control the unit files? D10 depends on it; a container platform needs a different sandbox. *Blocks S13.*
4. **Second provider:** which one, or none? Recommended: none until users ask. *Decides S16.*
5. **Import:** is anyone moving from the local app? If not, S15 can wait. Phase 1 question 5 was deferred with "not in step 1".
6. **Freeing space:** the app never deletes learner files, so a user at the quota is stuck until the operator raises it. Is that acceptable, or should users be able to delete archived topics for good? Recommended: the operator raises the quota per user for now; that needs a small CLI option in S9.

## 12. Later phases (not in Phase 2)

[Phase 3](prd-server-edition-phase-3.md) added the admin view of learners' work. Still later:

Open sign-up, OAuth and MFA; sharing roadmaps between users; a code editor component; the sandbox on its own machine; more languages; billing; Postgres and multiple servers.

[warn]: icons/triangle-alert.svg
