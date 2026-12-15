# Learning Hub — Product audit

| Item | Value |
|---|---|
| Review date | 2026-12-15 |
| Reviewed commit | `e291da165fe3cbc1678ec434796efc6323739d78` (branch `main`) |
| Scope | Code, tests, 29 migrations, 11 skills, templates, planning documents |
| Result | 17 confirmed defects, 16 proposals, 24 tasks (Phase 22, waiting for approval) |

**How it was checked.** All handlers, services and templates were read. The app was run from a copy of the commit in Chrome with empty data and a stub AI tool; the user's own data and real AI tools were not touched. Throwaway tests in that copy confirmed the backend defects. `go test ./cmd/... ./internal/... ./skills/...` passed.

**Not checked.** Real output of any AI tool (so lesson and grading *quality* is not judged), Windows and macOS at runtime, screen readers, large data sets, `staticcheck`, `govulncheck`, the race detector. There is no user research: user value is a judgement.

**Labels.** *Confirmed* = seen running or proven by a test. *Read* = follows from the code. *Hypothesis* = needs the evidence named beside it.

## 1. Executive summary

Learning Hub is a mature local product. The loop roadmap → lesson → exercises → graded answers → review works end to end, the safety rules of `AGENTS.md` hold, and tasks T20.1–T21.9 are all present in the code. Nothing found needs a redesign.

Three things hold it back:

1. **The learner's work can still be lost.** Text being typed disappears when a job finishes (CR-76), long Persian notes are refused (CR-77), edited import titles are dropped (CR-81), and only the database is backed up, on the same disk (F-18).
2. **The app measures but does not guide.** After a score of 50 it says "next chapter" (F-19). Lessons ignore past results (F-22). A forgotten card waits until tomorrow (F-21).
3. **Starting is harder than using.** The first page is empty, import can lock up while the AI works, and the README describes an older product (F-23, F-24, F-31).

Recommendation: do T22.1–T22.9 first. They remove the data risks and add the most valuable learning change for the least work.

## 2. Product health

| Area | Rating | Why |
|---|---|---|
| Core journey | Good | Works from import to review; the status is wrong after a new exercise set (CR-80) |
| Learning effectiveness | Fair | Spaced review, hints, recall, mixed sets and mistake cards exist, but nothing connects a low score to them |
| AI reliability | Good, with gaps | Schemas, retry and quality flags; API retry is blind (CR-82), AI-written tests are not tried (F-20) |
| Data safety | Fair | Files are never overwritten; no full backup, and rebuild loses more than documented (CR-78, CR-79) |
| Security and privacy | Good | Section 8 |
| UX and accessibility | Fair | Clear pages and a full second language; feedback is off-screen and phones scroll sideways |
| Architecture | Good | Clear packages, no CGO, 531 test functions in 36 packages |
| Adoption | Weak | No guided start, no release tag in Git, outdated README |

**Who it fits:** a disciplined self-learner of Go who reads Persian, works on one computer and already has an AI tool. **Value proposition:** a private tutor that turns any outline into lessons and graded practice and keeps every file on the learner's disk. **Why someone would stop** (judgement, not data): no first lesson within minutes; lost text; unclear next step after a bad score; an endless review queue after a break; a non-Go subject that gets Go drills.

## 3. Current features

| Group | In the code today | In the README? |
|---|---|---|
| Import | Markdown upload, selection rules, AI chapter detection, re-import with differences and renames | Yes |
| Lessons | Generate, regenerate with a note, versions, print, search, questions | Partly (no note, no questions) |
| Practice | Exercise sets, focused and mixed sets, hints, broken-exercise flag, time estimates | Partly (sets only) |
| Grading | Full or incremental evaluation, rubric, reports, optional Go compile check and hidden tests | Partly |
| Memory | FSRS cards, cards from mistakes, output drills, blank-page recall, `/review`, activity calendar, Anki export | No |
| Projects | Chapter project with tests and grading | No |
| Overview | Mastery, `/insights`, target date and pace, suggestions | Suggestions only |
| Notes | Per-topic notes, searchable, used in questions | No |
| Operations | `/jobs`, batch jobs, daily token budget, backups, sync, rebuild, doctor, model choice, profile editor | Sync, rebuild, doctor |
| Tools and languages | `agy`, Claude Code, Codex, Anthropic API; Persian and English UI | Three tools; both UI languages |

**Earlier work.** T20.1–T20.8 and T21.1–T21.9 were confirmed in the code with their named tests. Their disclosed leftovers remain: evaluator calibration was not re-run (T20.7) and recall is not suggested automatically (T21.6). T18.7 is the only open older task; it waits for `codex` or an API key and is separate from Phase 22. Of CR-01 … CR-75, 28 were spot-checked and none had returned; 47 were not re-checked.

## 4. Main journeys

| Journey | Result | Problems |
|---|---|---|
| First start | Works | Empty page after the privacy form (F-23); address only in a log line (F-29) |
| Import a roadmap | Works | Cannot cancel or skip a running analysis (F-24); edited titles lost (CR-81) |
| Read and ask | Works | Status appears 872 px above the question box (F-25); typing lost (CR-76) |
| Practise and get graded | Works | Wrong exercise count accepted (CR-83); next step ignores the score (F-19) |
| Try again | Works | Topic still "evaluated" after a new set (CR-80) |
| Daily review | Works | Cards always first, no session end, no relearning (F-21); "done" is shown when there are no cards |
| Recover from a failure | Partly | Full backup missing (F-18); projects blocked after rebuild (CR-78) |

## 5. Confirmed bugs

Details, fixes and acceptance criteria: `CODE_REVIEW_TODO.md`, section "Phase 22".

| ID | Priority | Defect | Confirmed by |
|---|---|---|---|
| CR-76 | P1 | Typed text is lost when a job finishes | Browser |
| CR-77 | P2 | Persian notes and recalls over about 10,000 characters are refused | Browser, test |
| CR-78 | P2 | No chapter project can be generated again after a rebuild | Test |
| CR-79 | P2 | Rebuild drops quality flags and "broken exercise" marks | Test |
| CR-80 | P2 | A new exercise set leaves the topic "evaluated" | Browser, test |
| CR-81 | P2 | Edited import titles are dropped silently | Browser |
| CR-82 | P2 | The API retry is an identical request | Test with a fake server |
| CR-83 | P2 | The requested number of exercises is not explained or checked | Browser with stub AI |
| CR-84 | P3 | Search hides matches in a collapsed group | Browser |
| CR-85 | P3 | One card can be graded twice from two tabs | Browser, test |
| CR-86 | P3 | Saved notes appear as new files on `/sync` | Test |
| CR-87 | P3 | `/jobs` has no recall filter | Test |
| CR-88 | P3 | `go vet` warnings count as "does not compile" | Test |
| CR-89 | P3 | `text/template` lets sandboxed code read files | Test |
| CR-90 | P3 | API inputs can close their own delimiter | Test |
| CR-91 | P3 | Every page scrolls sideways on phones | Browser |
| CR-92 | P3 | Wrong or untranslated messages | Read |

There is no P0 defect.

## 6. UX and usability

| Problem | Evidence | Plan |
|---|---|---|
| Job feedback is far from the form | Browser; `topic.html:64,76,93,112,358` | F-25 |
| Import waits for the AI | Browser; `draft.html:15,85-92` | F-24 |
| Unfinished imports cannot be found again | Read; no page lists `import_drafts` | F-24 |
| Empty first page | Browser; `topics.html:4` | F-23 |
| Job list without topic names, raw phase words | Browser; `jobs.html:4,20,39` | F-28 |
| Review needs a mouse; calendar is colour only for sighted users | Read; `items.html:2-16`, `review.html` | F-30 |
| Content language not marked; trend runs right to left in English | Read | F-30 |
| Error pages are plain text without links | Read; `http.Error` in the handlers | No task; 413 is covered by CR-77 |

Findings of `BROWSER_TEST_REPORT.md` (2026-11-09): the fixes are in the code, except the browser's own English file picker, which the app cannot change. Its "no horizontal scroll" result is no longer true (CR-91). Its items 2, B3, B4 and B5 were not repeated in a browser.

## 7. Product gaps

Scores are value / learning impact, 1–5. Full designs: `docs/feature-proposals.md`, Phase 22.

| Gap | Proposal | Score | Effort |
|---|---|---|---|
| No next action after a low score | F-19 | 5 / 5 | S |
| No full backup or tested restore | F-18 | 5 / 1 | L |
| AI-written tests and projects are never tried | F-20 | 4 / 5 | M |
| Review has no relearning, mixing or end | F-21 | 4 / 5 | M |
| Lessons do not know the learner | F-22 | 4 / 4 | M |
| No guided start | F-23 | 4 / 2 | M |
| Import can block the learner | F-24 | 4 / 1 | M |
| Feedback is not where the action is | F-25 | 4 / 2 | M |
| Go-only features offered for every subject | F-26 | 3 / 3 | S |
| Weak proof for recall and drills | F-27 | 3 / 4 | M |
| Smaller items | F-28 – F-31 | 3 / 1–2 | S–M |

## 8. Architecture, security and technical risks

**Security claims checked.** Loopback only, Host, Origin and CSRF checks, CSP without inline scripts, sanitized Markdown, file access through `fsx.Root`, never-overwrite, and AI returning JSON only: confirmed in the code and its tests. Exceptions to the wording "no file access for sandboxed code": CR-89. Exceptions to "data, not instructions": CR-90, API only.

**Accepted risks, unchanged.** `agy` runs with skipped permissions (T8.9) and Codex can read the whole disk (CR-11). `INSTALL.md` says so; the README says "isolated sandboxes" instead (section 9).

| Risk | Status | Plan |
|---|---|---|
| Rebuild depends on each feature remembering it | Confirmed twice (CR-78, CR-79) | TDD §17.1; round-trip test in T22.2 |
| Status is a cache updated in several places | Confirmed (CR-80) | T22.3 |
| No memory limit for code the app runs | **Hypothesis**: the missing limit is read, the effect was not run | F-33, deferred; run it in a disposable VM first |
| Evaluator calibration is thin and old | Read: 5 samples of one Go exercise, not re-run for evaluator 1.6.0 | Needs paid runs; stays with T20.7 |
| API requests resend the whole chapter for each exercise | Read; cost not measured | No task until there is real API usage (T18.7) |
| The requested, not the actual, model is logged after an API fallback | Read; `anthropicapi/adapter.go` | Consider with T18.7 |
| Recall text is also kept in `jobs.params` | Read; `handlers_panel.go:370-371` | Name it in the privacy text (T22.24) |
| `CLAUDE.md` files of the user may influence the Claude tool | **Hypothesis**: needs one real run | Check with T18.7 |

## 9. Documentation inconsistencies

Planned as T22.24, except the pointer in `PROGRESS.md`, which is corrected now.

| Place | Says | Reality |
|---|---|---|
| `README.md:63` | 100% rebuild from files | Cards, reviews, questions, keywords, projects, recalls and jobs are lost (`rebuild.go:5-10`) |
| `README.md:40,112` | Isolated sandboxes, safely confined | Depends on the tool; see `INSTALL.md` |
| `README.md:198` | Syntax-highlighted code | No highlighter exists |
| `README.md:258` | Without a config file the current folder is the base folder | Only if it already holds `app.db` or `config.toml` (`cmd/hub/main.go:556-557`); line 261 is right |
| `README.md:258-320` | "the values below are the defaults" | `[adapter.anthropic]`, `[evaluation]` and `[review]` are missing |
| `README.md:77`, TDD line 1871 | Plain FIFO queue | Single jobs run before batch jobs (T20.1) |
| `README.md:130-136` | Ready binary recommended | The repository has no tag; the text itself says to build it. Whether a release exists elsewhere was not checked |
| `README.md` | Three AI tools | A fourth, the Anthropic API, exists |
| TDD §7.2–7.4 (lines 1214–1259) | 11 routes such as `/roadmaps/{id}` and `/api/v1/*` | Not in `internal/httpserver/server.go` |
| TDD lines 1356, 1590 | `docs/adr/` and `docs/feasibility-report.md` | Neither exists |
| TDD line 545 | Status is recomputed after every event | Only after sync and rebuild (CR-80) |
| TDD | — | Phases 20 and 21 have no section; the reference is `docs/feature-proposals.md` |
| `PROJECT_REVIEW.md`, `CODE_REVIEW_REPORT.md` §1–17 | Written in the present tense | Historical; the report now says so in §18 |
| `internal/store/migrations/0025_exercise_flags.sql:2` | Rebuild restores exclusions | It does not (CR-79) |
| `PROGRESS.md` pointer | Phase 19 active, CR up to 65 | Corrected in this audit |

## 10. Prioritized roadmap

| Step | Tasks | Result |
|---|---|---|
| 1. Stop losing work | T22.1 – T22.6 | One P1 and all P2 defects fixed |
| 2. Safe data | T22.7, T22.8 | Full backup and tested restore |
| 3. Better learning | T22.9 – T22.13 | Guidance, trusted tests, better review, personal lessons |
| 4. Easier start and feedback | T22.14 – T22.18 | First lesson quickly, no blocked import, visible feedback |
| 5. Polish | T22.19 – T22.23 | Small defects, jobs, start, keyboard |
| 6. Documentation | T22.24 | README and TDD match the product |

T22.9 is small and has the highest score; it can be done right after T22.3 if a quick visible gain is wanted. F-32 and F-33 have no task on purpose.

## 11. Dependencies and open decisions

**Dependencies:** T22.8 after T22.7 · T22.9 after T22.3 · T22.10 after T22.5 · T22.12 after T22.11 · T22.15 after T22.4 · T22.16 after T22.1 · T22.21 after T22.15 · T22.23 after T22.12 · T22.24 last. All others are independent.

**Decisions for the user:**

| Task | Question | Recommendation |
|---|---|---|
| Phase 22 | Approve the phase and its order? | Yes, at least steps 1 and 2 |
| T22.6 | Wrong number of exercises twice: fail or accept with a note? | Fail |
| T22.7 | Include `config.toml` in the backup? | No |
| T22.9 | Limit for "fix mistakes first": 85 or 70? | 85 (`mastery_at`) |
| T22.12 | Session size of 20? | Yes, as a setting |
| T22.13 | Send weak points to the AI by default? A few paid comparison runs? | Yes, with a checkbox; runs only with consent |
| T22.14 | Topic of the sample roadmap? | Five short Go topics |
| T22.22 | Build for macOS? | Only if someone will test it |
| T18.7 | Is `codex` or an API key available? | Still needed |

## 12. References

- Tasks: `PROGRESS.md`, phase 22 (T22.1–T22.24), and T18.7
- Designs: `docs/feature-proposals.md`, Phase 22 (F-18 – F-33)
- Cross-cutting contracts: `technical-design-document.md` §17
- Defects: `CODE_REVIEW_TODO.md` (CR-76 – CR-92), index in `CODE_REVIEW_REPORT.md` §18
- Main sources: `internal/httpserver/`, `internal/services/`, `internal/jobs/`, `internal/ai/`, `internal/ui/`, `internal/store/migrations/`, `skills/`
- Rules: `AGENTS.md`
