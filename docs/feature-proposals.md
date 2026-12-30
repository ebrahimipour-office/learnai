# Feature proposals — Phase 20 and 21 (2026-12-09)

Design reference for tasks T20.1–T20.8 and T21.1–T21.9 in `PROGRESS.md`. Each card is grounded in
a repo path or a cited source. Accepted by the user on 2026-12-09 ("add these to Tasks").
Migration numbers are provisional: they follow the phase plan order.

## Summary (ranked by priority)

| ID | Title | Category | Impact | Effort | Task | Depends on |
|---|---|---|---|---|---|---|
| F-01 | Keep card and drill progress when a lesson is regenerated | Learning loop | 4 | S | T20.2 | — |
| F-02 | Steer lesson regeneration with a learner note | Content quality | 4 | S | T20.3 | — |
| F-03 | Run single jobs ahead of batch jobs | Operability | 3 | S | T20.1 | — |
| F-04 | Log every card review and show retention | Insight | 3 | S | T20.4 | — |
| F-05 | Show mastery per topic and per roadmap | Learning loop | 3 | S | T20.5 | — |
| F-06 | Build the job history pages | Operability | 4 | M | T20.6 | — |
| F-07 | Tie each awarded criterion to a quote from the answer | AI quality | 4 | M | T20.7 | — |
| F-08 | Make flashcards from an attempt's mistakes | Adaptation | 4 | M | T20.8 | F-01 |
| F-09 | Mixed (interleaved) practice set for a chapter | Learning loop | 4 | M | T21.4 | — |
| F-10 | Per-topic learner notes | UX | 3 | M | T21.5 | — |
| F-11 | Insights page for the weakest rubric categories | Insight | 3 | M | T21.3 | — |
| F-12 | Flag a broken exercise and drop it from the score | Content quality | 3 | M | T21.2 | — |
| F-13 | FSRS scheduling for cards and drills | Adaptation | 4 | L | T21.1 | F-04 |
| F-14 | Blank-page recall drill | Learning loop | 4 | L | T21.6 | F-07 |
| F-15 | Export flashcards as an Anki-importable TSV file | Operability | 2 | S | T21.8 | — |
| F-16 | Activity calendar on `/review` | Insight | 2 | S | T21.7 | F-04 |
| F-17 | Target date and pace for a roadmap | Learning loop | 2 | M | T21.9 | F-05 |

---

## F-01 — Keep card and drill progress when a lesson is regenerated
**Problem:** Cards and drills belong to one lesson version, and only the current version is shown or can be graded. After a regeneration, the learner's built-up Leitner boxes are no longer visible.
**Evidence:** `0012_flashcards.sql` and `0016_drills.sql` (`lesson_version_id NOT NULL`). `internal/services/topics/flashcards.go:83` (`JOIN lesson_versions lv … AND lv.is_current = 1`). `lessons.go:406` sets `is_current = 0` on the old version.
**Proposal:** Cards and drills from older lesson versions stay due and can be graded. Each shows a small "from lesson v1" label. A "Retire old cards" button per topic hides them on purpose.
**Out of scope:** Merging or deduplicating old and new cards automatically.
**Design sketch:**
- Packages and files: `services/topics/flashcards.go`, `drills.go`, `NextDue` (review), `topic.html` / `items.html`.
- DB: `0021_card_retire.sql`, adding `retired_at TEXT` to `flashcards` and `drills`. Queries filter on `retired_at IS NULL` instead of `lv.is_current = 1`.
- AI: the `flashcard-generator` and `output-predictor` skills get an optional input listing existing card fronts and drill concepts, so they don't repeat them. Minor skill version bump.
- UI: `POST /topics/{id}/cards/retire` (CSRF, `confirm=1`). New i18n keys `cards.from_version` and `cards.retire`.
- Jobs: none.

**Invariant check:** Retiring only sets a DB flag; no file is touched. Works with every adapter.
**Acceptance criteria:**
- Given a card in box 4 and a regenerated lesson, when I open `/review`, then the card is still due on its old date and keeps box 4.
- Given old cards, when I POST retire with `confirm=1`, then they disappear from `/review` and the topic page, and the rows are kept.
- Given a new flashcards job, then `task.json` lists the existing fronts.

**Tests:** `topics/flashcards_test.go`, `drills_test.go`, `httpserver/flashcards_test.go`, `review_test.go`.
**Effort:** S. One column, query changes and one button.
**Open questions:** Should old cards stay in review by default, or be retired automatically when new cards are generated? Not checked yet: whether a flashcards job is refused when cards for the current lesson already exist.

## F-02 — Steer lesson regeneration with a learner note
**Problem:** Regenerating a lesson is blind. `lessons.Params` carries only `ConfirmRegenerate`, so the learner can't say "simpler", "more examples" or "focus on X".
**Evidence:** `internal/services/lessons/lessons.go:29-31`.
**Proposal:** The regenerate form gets an optional textarea, "What should change?", limited to 500 characters. The note goes to the AI. The lesson version list shows the note next to the version it produced.
**Out of scope:** Editing individual sections. Notes for exercises (they already have `focus`).
**Design sketch:**
- Packages and files: `lessons.Params.Note`, `input()` (adds `"request"` to `task.json`), `topic.html`.
- DB: none. The note lives in `jobs.params`.
- AI: `skills/lesson-generator/SKILL.md` minor bump. `request` is data, under the existing anti-injection preamble.
- UI: the existing `POST /topics/{id}/jobs/lesson` accepts `note`. New i18n keys `lesson.note` and `lesson.note.hint`.
- Jobs: none. `inputs_fingerprint` already hashes `task.json`.

**Invariant check:** The AI still returns JSON only. The note is capped and validated as UTF-8. The old lesson is still copied to history (I1).
**Acceptance criteria:**
- Given no note, when I regenerate, then `task.json` is byte-for-byte the same as today.
- Given a note, then `task.json.request` equals the trimmed note.
- Given a note over 500 characters, then the response is 422.
- The version list shows the note for that version.

**Tests:** `lessons_test.go` (input), `httpserver/server_test.go` (form), `skills_test.go` (version).
**Effort:** S.
**Open questions:** Should notes also be offered for the exercises and flashcards jobs?

## F-03 — Run single jobs ahead of batch jobs
**Problem:** The queue is first-in, first-out. A lesson question asked behind a batch of 20 lessons waits for the whole batch.
**Evidence:** `internal/jobs/runner.go:397` (`ORDER BY id`). Accepted risk in TDD §15.3.
**Proposal:** Jobs without a `batch` key (Q&A, cards, drills, evaluations, single lessons) are claimed before queued batch jobs. Batch jobs keep their own order.
**Out of scope:** User-set priorities, pausing a running job.
**Design sketch:** `claim` orders by `CASE WHEN json_extract(params,'$.batch') IS NULL THEN 0 ELSE 1 END, id`. DB, AI: none. UI: batch preview text (i18n `batch.priority_note`).
**Invariant check:** The one-active-job-per-scope rule and the token-budget check in `claim` are unchanged.
**Acceptance criteria:**
- Given batch jobs 1–3 queued and then a `qa` job 4, then the next claim is 4.
- With no batch jobs, the order is unchanged.
- Given the token budget is spent, nothing is claimed.

**Tests:** `jobs/runner_test.go`.
**Effort:** S.

## F-04 — Log every card review and show retention
**Problem:** Grading a card overwrites `box` and `due_at` with no log. The app can't report recall rate, and a better scheduler can't be fitted later.
**Evidence:** `topics/flashcards.go:95` (an `UPDATE` only). Drills already keep a log (`drill_answers`, `0016`). FSRS fits its parameters from review logs ([FSRS history](https://www.lesswrong.com/posts/G7fpGCi8r7nCKXsQk/the-history-of-fsrs-for-anki)).
**Proposal:** Every card grade is stored. `/review` shows "last 30 days: N reviews, X% recalled", split by box.
**Out of scope:** Changing the scheduler (F-13).
**Design sketch:**
- DB: `0022_card_reviews.sql`: `card_reviews(id, card_id REFERENCES flashcards, knew INTEGER, box_before, box_after, reviewed_at)` + index on `reviewed_at`.
- `GradeCard` inserts a row in the same transaction; new `topics.CardStats(ctx, since)`.
- UI: `review.html` stats block, i18n `review.stats.*`.

**Invariant check:** DB only; `rebuild` does not restore it, like `flashcards` today (§15.4).
**Acceptance criteria:**
- Grading a card inserts exactly one `card_reviews` row in the same transaction as the update.
- Given 3 known and 1 unknown in 30 days, then 75% is shown.
- A failed update leaves no log row.

**Tests:** `topics/flashcards_test.go`, `httpserver/review_test.go`, `store/migrate_test.go`.
**Effort:** S.

## F-05 — Show mastery per topic and per roadmap
**Problem:** Topic status ends at `evaluated` whatever the score. Progress counts done topics, not learned ones.
**Evidence:** `config.go:56` `review.score_below` is used only for weak-topic marking; topic status values end at `evaluated` (TDD §15.6).
**Proposal:** A topic is **mastered** when its latest attempt on the current set is not partial, scores ≥ `review.mastery_at` (default 85), and has no `compile_failed`/`tests_failed` flag. `/topics` shows a "Mastered" badge and each roadmap card "X/Y mastered". The next-step link (T9.9) points to the first non-mastered topic.
**Out of scope:** Locking topics behind prerequisites.
**Design sketch:** Computed in `topics/list.go` from `attempts` and `attempt_items.flags`. Config `review.mastery_at` validated 1–100. DB: none. UI: `topics.html`, topic header, i18n `status.mastered`, `roadmap.mastered`.
**Invariant check:** Threshold checked in Go from stored scores; no AI.
**Acceptance criteria:**
- 90 with no flags ⇒ mastered; 90 partial ⇒ not; 90 with `tests_failed` ⇒ not; 84 with `mastery_at=85` ⇒ not.
- Roadmap card counts match.

**Tests:** `topics/list_test.go`, `config_test.go`, `httpserver/tree_ui_test.go`.
**Effort:** S.
**Open questions:** Default threshold (85?). Should mastery expire after `stale_days`?

## F-06 — Build the job history pages
**Problem:** Only the latest job per topic is visible. A failed batch job, its error and its log folder can't be found from the UI.
**Evidence:** TDD §7.2 lists `/jobs`, `/jobs/{id}`, `/topics/{id}/jobs`; `internal/httpserver/server.go:40-96` registers only `/jobs/{id}/card`. PROGRESS.md T3.8 note: "page `/jobs/{id}` and Jobs tab later".
**Proposal:** `GET /jobs` lists jobs with status/kind filters, 50 per page. `GET /jobs/{id}` shows params, phase, `job_steps`, localized error, adapter, model, skill version, tokens, duration, `retry_of` chain, the log folder path (copyable, not served), and Retry/Cancel. Each topic gets a "Jobs" tab filtered to it.
**Out of scope:** Serving raw logs, deleting jobs.
**Design sketch:** `jobs/view.go` `List(ctx, filter, page)` reusing `scanInfo`; `handlers_jobs.go`, `jobs.html`, nav link, i18n `jobs.*`. DB: none (indexes `0006`, `0013`).
**Invariant check:** Read-only on the reader connection; cancel/retry use existing CSRF POST routes.
**Acceptance criteria:**
- A failed evaluation with 2 failed steps ⇒ `/jobs/{id}` lists both with codes.
- `?status=failed` shows only failed jobs.
- A topic's Jobs tab shows only that topic's jobs.
- Unknown id ⇒ 404.

**Tests:** `httpserver/jobs_test.go` (new), `jobs/runner_test.go`.
**Effort:** M.
**Open questions:** Keep old jobs forever? Today the `jobs` table is never pruned.

## F-07 — Tie each awarded criterion to a quote from the answer
**Problem:** Scoring depends on AI judgment (RK4). Guards catch injection, unchanged templates and score mismatches, but not points given for something absent from the answer.
**Evidence:** `ai-evaluation-output` `criteria_scores` has only `{criterion_id, awarded, comment}`; flags in `evaluation/guard.go:12-16` have no evidence check.
**Proposal:** The evaluator returns an optional `evidence` quote (≤300 chars) for each criterion it awards points to. Go checks each quote appears in the answer after whitespace normalization; if not, the item gets flag `evidence_unmatched` ("check this grade"). The score is not changed.
**Out of scope:** Automatic score changes, second-model grading.
**Design sketch:** Optional `evidence` in `ai-evaluation-output.schema.json`; `FlagEvidenceUnmatched` in `guard.go`; report shows the quote under each criterion; `answer-evaluator` 1.5.0 → 1.6.0; i18n `flag.evidence_unmatched`. The matcher is a reusable function (F-14 uses it).
**Invariant check:** Go computes scores; check is deterministic; schema change is optional, so older outputs and all adapters keep working.
**Acceptance criteria:**
- Evidence present apart from spacing ⇒ no flag.
- Fabricated evidence on a criterion with points ⇒ flag.
- `awarded=0` without evidence ⇒ no flag.
- Old output without `evidence` validates.

**Tests:** `evaluation/guard_test.go`, `schema_test.go`, fake-adapter evaluation test; rerun T5.8 calibration samples.
**Effort:** M.
**Open questions:** Flag a missing quote on a criterion with points too?

## F-08 — Make flashcards from an attempt's mistakes
**Problem:** Cards come only from the lesson and keywords; the learner's actual mistakes never become recall items.
**Evidence:** `skills/flashcard-generator/SKILL.md:4-7` (inputs: `task.json`, `lesson.md`, `keywords.json`). Reports exist on disk (`attempt_items.report_file`).
**Proposal:** On an attempt report page, "Cards from my mistakes" makes 3–8 cards from reports of items scoring below `score_below`, marked "from mistakes".
**Out of scope:** Automatic generation after every evaluation.
**Design sketch:** `flashcards.Params.AttemptID`; inputs ≤5 `reports/qNN.md` via `prompt.ReadSource` capped by `MaxSource`; `0023_card_source.sql` adds `flashcards.source TEXT NOT NULL DEFAULT 'lesson'` and `attempt_id`; `flashcard-generator` minor bump (reports as data, rubric not sent, as §16.3); `POST /topics/{id}/jobs/flashcards` with `attempt_id`.
**Invariant check:** Same job kind and JSON schema; all adapters work.
**Acceptance criteria:**
- No item below threshold ⇒ 422 "no mistakes".
- Attempt from another topic ⇒ 404.
- Without `attempt_id`, inputs are unchanged.
- Cards get `source='mistake'`.

**Tests:** `flashcards_test.go`, `httpserver/flashcards_test.go`.
**Effort:** M.
**Open questions:** Should these cards survive "retire old cards" (F-01)?

## F-09 — Mixed (interleaved) practice set for a chapter
**Problem:** Exercises drill one topic at a time; the chapter project tests building, not choosing the right concept.
**Evidence:** `projects.go:75` already gathers a group's active child topics. Interleaving roughly doubled scores on a next-day test, and beat blocked practice 72% vs 38% ([Taylor & Rohrer 2010](https://digitalcommons.usf.edu/psy_facpub/1760/); [Rohrer et al. 2014](https://link.springer.com/article/10.3758/s13423-014-0588-3)).
**Proposal:** On a chapter (group topic), "Mixed practice" creates a normal exercise set whose exercises each come from a different child lesson, order shuffled by Go. Answer/evaluate/report flow is reused unchanged.
**Out of scope:** Mixing across roadmaps.
**Design sketch:** `exercises.Params.Mixed`; inputs = child `lesson.md` (≤8, within a total `MaxSource` budget); Go assigns `q01…` after a seeded shuffle; `exercise-generator` minor bump with optional `source_topic` per exercise (manifest only).
**Invariant check:** Go creates files/IDs and computes score; all adapters.
**Acceptance criteria:**
- Group with <2 child lessons ⇒ 422.
- Exercises cover ≥2 children.
- Order differs from child order (fixed seed in tests).
- Evaluation works unchanged.

**Tests:** `exercises_test.go`, `httpserver/exercises_test.go`.
**Effort:** M.
**Open questions:** A group may already have its own set: new version of it, or a separate kind?

## F-10 — Per-topic learner notes
**Problem:** No place in the app for the learner's own explanation of a topic; notes live outside and aren't searchable.
**Evidence:** No notes table or file exists. Save-with-conflict pattern exists in `POST /settings/profile` (TDD §16.4).
**Proposal:** A Notes panel on the lesson tab. Saving writes a new numbered note file. Search covers notes; lesson Q&A gets notes as optional context.
**Out of scope:** Rich text, attachments.
**Design sketch:** `<topic>/notes/notes-NNNN.md` via `fsx.WriteNew` (newest is current); `0027_notes_fts.sql` with the fold settings of `0014`/`0015`; `POST /topics/{id}/notes` (CSRF, size cap, `sha` conflict ⇒ 409); `lesson-qa` optional `inputs/notes.md`; i18n `notes.*`.
**Invariant check:** `WriteNew` only; all I/O via `fsx.Root`.
**Acceptance criteria:**
- Saving twice ⇒ `notes-0001` and `notes-0002`.
- Stale `sha` ⇒ 409, nothing written.
- A word from the notes finds the topic in search.
- Q&A input includes notes when present.

**Tests:** `topics/notes_test.go`, `httpserver/notes_test.go`, `lessons/search_test.go`.
**Effort:** M.
**Open questions:** Register note files in `files` so sync tracks them? (Recommended: yes.)

## F-11 — Insights page for the weakest rubric categories
**Problem:** Weakness is shown only as 5 coarse error types. Rubric criteria have a `category` and `result.json` stores per-criterion points, but neither is aggregated.
**Evidence:** `topics/review.go:22` (`ErrorCount`); `rubric.schema.json` criterion `category` enum (`correctness`, `completeness`, `concept`, `code_quality`, `reasoning`); `result.schema.json` `criteria_scores`.
**Proposal:** `GET /insights`: share of points earned per category over the latest attempt of each topic, and error-type counts per week for 12 weeks; filter by roadmap.
**Out of scope:** JS chart libraries (CSS bars like T9.13).
**Design sketch:** `0026_attempt_criteria.sql`: `attempt_criteria(attempt_item_id, criterion_id, category, awarded, max)`, written in the evaluation commit; backfill via `rebuild` and a one-time pass reading `result.json` + rubric through `fsx`; `insights.html`, nav link, i18n `insights.*`.
**Invariant check:** Derived data computed by Go.
**Acceptance criteria:**
- After an evaluation, one row per criterion.
- Carried-over items are not double-counted.
- Backfill is idempotent.
- Page renders with no data.

**Tests:** `evaluation/commit_test.go`, `rebuild_test.go`, `httpserver/insights_test.go`.
**Effort:** M.
**Open questions:** Backfill at startup or as `hub backfill`?

## F-12 — Flag a broken exercise and drop it from the score
**Problem:** AI exercises are sometimes unsolvable or wrong (RK13 says "manual user review") but no UI exists; a broken exercise still lowers the topic score.
**Evidence:** RK13 in TDD §10; no flag table or route (`server.go:40-96`).
**Proposal:** Mark an exercise "broken" with a reason. The next evaluation excludes it from the topic score; the report says "excluded by you". The next new set gets these titles as `focus.avoid`.
**Out of scope:** Sending the reason to the evaluator (reopens RK5).
**Design sketch:** `0025_exercise_flags.sql`: `exercise_flags(exercise_id UNIQUE, reason, created_at)` + `audit_log` entry; `scoring` takes an excluded set; `exercises.Weaknesses` adds `avoid`; `POST /topics/{id}/exercises/{q}/flag` and `/unflag` (CSRF); `exercise-generator` minor bump.
**Invariant check:** Score computed in `internal/scoring`; no file changes.
**Acceptance criteria:**
- q02 flagged, q01=80, q03=60 equal weight ⇒ topic score 70.
- Unflag restores q02 on the next evaluation.
- Past attempts keep their stored score.
- Next set's `task.json` lists q02's title under `avoid`.

**Tests:** `scoring_test.go`, `exercises/focus_test.go`, `httpserver/exercises_test.go`.
**Effort:** M.

## F-13 — FSRS scheduling for cards and drills
**Problem:** Leitner has 5 boxes (1, 2, 4, 8, 16 days) and a binary grade; cards never pass 16 days and one miss resets to box 1.
**Evidence:** `topics/flashcards.go:21-27` (`NextBox`); TDD §15.8. Anki ships FSRS and reports fewer reviews for the same retention ([Anki FAQ](https://docs.ankiweb.net/faqs/what-spaced-repetition-algorithm), [fsrs4anki](https://github.com/open-spaced-repetition/fsrs4anki)).
**Proposal:** Cards get four grades (Again/Hard/Good/Easy). Drills map automatically: wrong ⇒ Again, right ⇒ Hard/Good/Easy by confidence 1/2/3. Target retention in config (`review.retention`, default 0.9).
**Out of scope:** The parameter optimizer; use default parameters and revisit when F-04 has months of logs.
**Design sketch:** Pure functions (`topics/fsrs.go`), ~100 lines of standard Go, no dependency; `0024_fsrs.sql` adds `stability REAL`, `difficulty REAL`, `last_review_at` to `flashcards` and `drills`, seeding stability from the box interval; 4 buttons in `items.html`, i18n `card.grade.*`.
**Invariant check:** Pure Go, no CGO; `box` kept for display and rollback.
**Acceptance criteria:**
- Reference inputs give the published FSRS example intervals.
- Again always yields a short interval.
- A migrated box-5 card starts at 16-day stability.
- Correct drill at confidence 3 gets a longer interval than at confidence 1.

**Tests:** `fsrs_test.go` (table-driven), `flashcards_test.go`, `drills_test.go`.
**Effort:** L.
**Open questions:** Which FSRS version's defaults? Confirm formulas and values against the open-spaced-repetition wiki before starting (not fetched yet).

## F-14 — Blank-page recall drill
**Problem:** Lessons are read, then tested only through exercises; there is no free-recall step.
**Evidence:** No recall job kind (job kinds in `0020`). Repeated testing beat restudying at 2-day and 1-week tests ([Roediger & Karpicke 2006](https://pubmed.ncbi.nlm.nih.gov/16507066/)).
**Proposal:** "Recall" on the lesson tab opens a textarea: write everything you remember. The text is saved; the AI marks for each lesson keyword whether it was covered (with a quote) and lists misconceptions. Go computes coverage = covered ÷ total and shows missed keywords.
**Out of scope:** Grading writing style.
**Design sketch:** `<topic>/recall/recall-NNN.md` via `WriteNew`; `0028_recall.sql` rebuilds `jobs` to add kind `recall` (pattern of `0019`/`0020`) and creates `recall_attempts(id, topic_id, lesson_version_id, file_id, covered, total, misconceptions JSON, job_id)`; new skill `skills/recall-checker` + `ai-recall-output.schema.json` (`{keywords:[{term,covered,evidence}], misconceptions:[…]}`); `POST /topics/{id}/jobs/recall`; i18n `recall.*`.
**Invariant check:** AI returns JSON only; Go computes the percentage and writes the file; the learner's text is never overwritten; all adapters.
**Acceptance criteria:**
- Coverage counts only keywords in `lesson_versions.keywords`; invented ones are ignored.
- Evidence not in the text counts as not covered (F-07 matcher).
- A second recall creates `recall-002.md`.
- Empty text ⇒ 422.

**Tests:** `services/recall/recall_test.go`, `schema_test.go`, `skills_test.go`, httpserver test.
**Effort:** L.
**Open questions:** Suggest a recall automatically N days after reading (`last_opened_at`)?

## F-15 — Export flashcards as an Anki-importable TSV file
**Problem:** Cards leave the app only inside the DB backup; the topic ZIP holds files and cards live in the DB.
**Evidence:** `handlers_exercises.go:472-494` (`exportTopic` zips the topic dir); `flashcards` is DB-only (TDD §15.4).
**Proposal:** `GET /topics/{id}/cards.tsv` and `GET /roadmaps/{id}/cards.tsv`: front⇥back as HTML rendered from Markdown, tabs and newlines escaped.
**Out of scope:** `.apkg`, two-way sync.
**Design sketch:** Reuses `render.Markdown`; i18n `cards.export`.
**Acceptance criteria:** A tab inside a card is escaped; retired cards (F-01) excluded; unknown id ⇒ 404.
**Tests:** `httpserver/export_test.go`.
**Effort:** S.

## F-16 — Activity calendar on `/review`
**Problem:** No view of practice habits; TDD §16.2 left "session stats" out of scope.
**Evidence:** Dates exist in `drill_answers.created_at`, `attempts.finished_at`, `lesson_qa.created_at`, plus `card_reviews` (F-04).
**Proposal:** 12-week CSS-only day grid on `/review` (no inline JS, CSP-safe), server-rendered tooltips.
**Out of scope:** Streaks, XP, notifications.
**Design sketch:** One `UNION ALL` count query by local day; i18n `review.activity.*`.
**Acceptance criteria:** Selected calendar (Jalali/Gregorian) and digits used; empty days shown empty; day boundaries at local midnight (`jobs.DayStart`).
**Tests:** `httpserver/review_test.go`.
**Effort:** S.

## F-17 — Target date and pace for a roadmap
**Problem:** No way to tell whether a roadmap will be finished by a date. Each exercise's `estimated_minutes` is generated and never shown.
**Evidence:** `internal/schema/models.go:38` (`EstimatedMinutes`) has no reader in `internal`. (Found in T21.9: the AI output schema did not have the field either, so it was never generated.)
**Proposal:** Optional target date on a roadmap card: "N topics left · need X/week · your last 4 weeks: Y/week" (using F-05 mastery). Exercises tab shows per-exercise and per-set estimated time.
**Out of scope:** Calendar export, reminders.
**Design sketch:** `0029_roadmap_target.sql` adds `roadmaps.target_date TEXT`; `POST /roadmaps/{id}/target` (CSRF); i18n `roadmap.target.*`, `exercise.minutes`.
**Acceptance criteria:** Past date ⇒ "overdue"; no date ⇒ nothing shown; pace counts topics mastered within the window.
**Tests:** `topics/list_test.go`, httpserver test.
**Effort:** M.

---

## Considered and rejected
- Second code-execution language: rejected in TDD §15.7 (T17.8).
- Cloud sync or multi-device: breaks local-only (127.0.0.1).
- XP, leaderboards: single user; F-16 covers the useful part.
- Fitting FSRS parameters: needs months of logs first (F-04).
- Dollar cost per job: CLI adapters report no prices; tokens already shown (T10.19, T17.2).
- Grading every answer twice: doubles cost; F-07 is cheaper.
- Free-text grade disputes sent to the evaluator: reopens RK5; F-12 instead.
- `audit_log` viewer: low value (`maintenance.go:29`); F-06 covers operations.
- In-browser answer editor: XSS/CSP surface; learner uses own editor (T6.6).
- Full priority queue: F-03 solves the §15.3 risk.

Sources: [Anki FAQ](https://docs.ankiweb.net/faqs/what-spaced-repetition-algorithm) · [fsrs4anki](https://github.com/open-spaced-repetition/fsrs4anki) · [History of FSRS](https://www.lesswrong.com/posts/G7fpGCi8r7nCKXsQk/the-history-of-fsrs-for-anki) · [Roediger & Karpicke 2006](https://pubmed.ncbi.nlm.nih.gov/16507066/) · [Taylor & Rohrer 2010](https://digitalcommons.usf.edu/psy_facpub/1760/) · [Rohrer et al. 2014](https://link.springer.com/article/10.3758/s13423-014-0588-3)

---

# Phase 22 — Product Improvements and Evolution (2026-12-15)

Status: **proposed, not yet approved by the user**. Source: `docs/product-audit.md` (commit `e291da1`). Defects are not here; they are CR-76 … CR-92 in `CODE_REVIEW_TODO.md`. Tasks are T22.x in `PROGRESS.md`. Migration numbers start at 0030 and are provisional: use the next free number when the task starts.

Scores: value and learning impact 1–5 (5 = most), effort S/M/L, confidence H/M/L that the problem is real and the fix works. They are judgements from the audit, not user research.

**Persona for every card:** one person learning a technical subject alone on their own computer, mostly in Persian, with an AI subscription they pay for.

| ID | Title | Category | Value | Learning | Effort | Confidence | Task | Depends on |
|---|---|---|---|---|---|---|---|---|
| F-18 | Full backup and tested restore | New Feature | 5 | 1 | L | H | T22.7, T22.8 | — |
| F-19 | Next step that respects the score | Feature Enhancement | 5 | 5 | S | H | T22.9 | T22.3 |
| F-20 | Check AI-written Go tests and projects before saving | Feature Enhancement | 4 | 5 | M | M | T22.10 | T22.5 |
| F-21 | Better review session: relearn, mix, size | Feature Enhancement | 4 | 5 | M | H | T22.11, T22.12 | — |
| F-22 | Lessons that know the learner | Feature Enhancement | 4 | 4 | M | M | T22.13 | — |
| F-23 | Guided first run | UX Improvement | 4 | 2 | M | H | T22.14 | — |
| F-24 | Import that never blocks the learner | UX Improvement | 4 | 1 | M | H | T22.15 | T22.4 |
| F-25 | Job feedback next to the form | UX Improvement | 4 | 2 | M | H | T22.16 | T22.1 |
| F-26 | Offer Go-only features only for Go topics | UX Improvement | 3 | 3 | S | H | T22.17 | — |
| F-27 | Stricter proof for recall and drills | Feature Enhancement | 3 | 4 | M | M | T22.18 | — |
| F-28 | Job pages a learner can read | UX Improvement | 3 | 1 | S | H | T22.21 | T22.15 |
| F-29 | Friendlier start of `hub serve` | UX Improvement | 3 | 1 | S | H | T22.22 | — |
| F-30 | Review by keyboard and screen reader | UX Improvement | 3 | 2 | S | H | T22.23 | T22.12 |
| F-31 | Documentation that matches the product | Documentation | 3 | 1 | M | H | T22.24 | last |
| F-32 | Rebuild projects, recalls and keywords | Feature Enhancement | 2 | 2 | M | H | none (deferred) | T22.2 |
| F-33 | Memory limit for code the app runs | Technical Debt | 2 | 1 | M | L | none (deferred) | — |

## F-18 — Full backup and tested restore
**Problem:** Only `app.db` is backed up, and the copies sit in the same folder. Answers, lessons, reports and notes have no backup. The restore instruction is a Unix command, while Windows is a release target, and nothing checks that a restore works.
**Evidence:** `internal/services/maintenance/maintenance.go:26,149` (`.app/backup`, database only); `internal/ui/templates/settings.html:105-106` (`rm -f … && cp …`); `internal/services/rebuild/rebuild.go:5-10` (cards, reviews and questions cannot be rebuilt from files).
**Job and outcome:** "When my disk fails or I change computers, I want my whole history back, so that months of practice are not lost." Success: a restored copy opens with the same topics, scores, due cards and files.
**Proposal:**
- `hub backup [--out file.zip]`, and a "Download full backup" button in Settings.
- `hub restore file.zip --into <folder>`, which only writes into a new or empty folder.

**Out of scope:** cloud upload, scheduled full backups, merging two histories, encryption, restore from the web page.
**UX:** Settings → Backups shows the button, the estimated size and the date of the last full backup. While it is being prepared the button is disabled; a failure shows the reason and leaves no partial file. The page explains restore with one command that is the same on Windows and Linux. The privacy line says the ZIP holds all answers in readable form.
**Technical design:**
- New `internal/services/archive`: `Write(w io.Writer)` takes a database snapshot the way `maintenance.backup` does (`VACUUM INTO`, then `store.QuickCheck`) and streams it with `topics/`, `roadmaps/`, `profile.md`, `AGENTS.md` and `skills/` through `fsx.Root`. `.app/work`, staging, logs and old backups are left out. `config.toml` is left out because it may lie elsewhere and can hold private settings.
- `manifest.json` in the ZIP: format version, app version, schema version, and SHA-256 and size of each file.
- Restore checks the manifest first, rejects absolute paths, `..`, links and unknown entries, writes with `WriteNew`, then runs `QuickCheck` and compares the hashes. An older schema is migrated on the next start; a newer one is refused.
- Routes: `POST /settings/export` (CSRF) streams the ZIP. No table and no migration; rollback is removing the code.
- Files that change during the copy: hash what was written, so the manifest always matches the ZIP. Writing waits for a running job's commit, or the export is refused while one is in its commit phase.

**Invariant check:** never overwrites; all file access through `fsx.Root`; loopback only; no CGO; no adapter involved.
**Acceptance criteria:**
- Given data with notes, reports, projects and reviewed cards, when I back up and restore into an empty folder, then every file hash matches and topic scores, card due dates and review counts are the same.
- Given a non-empty target folder, then restore stops before writing anything.
- Given a ZIP with `../x`, an absolute path, a link or a changed byte, then restore fails, names the entry and removes only what it created.
- Given a newer schema version, then restore refuses with a clear message.
- Given a full disk during backup, then no file with the final name is left.
- The same test passes on the Windows CI job, with Persian folder names.

**Tests:** `archive_test.go` (round trip, hostile ZIPs, changed file), `cmd/hub/main_test.go`, `settings_test.go`, one Playwright download.
**Risk:** large folders take time and disk; stream, do not buffer.
**Effort:** L, split into backup (T22.7) and restore (T22.8).
**Open questions:** Should `config.toml` be included? Recommendation: no.

## F-19 — Next step that respects the score
**Problem:** After any evaluation the lesson page sends the learner to the next chapter, also after a low score. The app knows the weak points but does not turn them into a next action.
**Evidence:** `internal/ui/templates/topic.html:156` (`evaluated` ⇒ next chapter). Seen in the browser: score 50, "Next step: next chapter". The tools already exist: cards from mistakes (T20.8) and a focused new set (`internal/services/exercises/focus.go:24`).
**Job and outcome:** "When I did badly, I want to know what to do before moving on." Success: more topics reach the mastery score on a later attempt (visible locally in `/insights` and the roadmap count; no telemetry).
**Proposal:** For an evaluated topic the next step depends on the last attempt:
1. mastered ⇒ next chapter, as today;
2. partial ⇒ answer the rest;
3. below `review.mastery_at` ⇒ "Fix your mistakes first": read the weakest report, make cards from mistakes if there are none, then make a focused set. "Go on anyway" stays visible.

**Out of scope:** locking chapters, automatic AI jobs, a new mastery formula.
**UX:** the same block on the lesson and reports tabs and in "Continue" on `/topics`. One main button, up to two small links. No AI job starts without a click. Excluded exercises do not count. Broken or missing report file ⇒ link to the reports tab.
**Technical design:** one function in `internal/services/topics` returns the next action from data it already loads (`Panel`, `latestAttempt`, `masteredSQL`), used by `topic.html` and `resume.go`, so the pages cannot disagree. No migration, no AI change. New i18n keys `step.fix.*`.
**Invariant check:** read-only; works with every adapter.
**Acceptance criteria:**
- Given score 50 and no mistake cards, then the main action is the weakest report and "cards from mistakes" is offered.
- Given score 90 without flags, then the main action is the next chapter.
- Given a partial attempt, then the action is the answers tab.
- Given score 90 with `tests_failed`, then it is not treated as mastered.
- Given the last chapter and mastery, then the block says the roadmap is complete.
- `/topics` and the topic page always show the same action.

**Tests:** table test of the function, `panel_test.go`, `review_test.go`, Playwright for scores 50 and 90.
**Effort:** S.
**Open questions:** Use `mastery_at` (85) or `score_below` (70) as the limit? Recommendation: `mastery_at`, because the roadmap counts with it.

## F-20 — Check AI-written Go tests and projects before saving
**Problem:** Hidden tests and chapter projects are saved without being run. A wrong test or a starter that does not compile is found only after the learner has worked on it, and the learner is told they failed.
**Evidence:** `TestCheck`, `ProjectTests` and `RunProgram` are called only at evaluation or for drills (`internal/services/evaluation/evaluation.go:383`, `internal/services/projects/evaluate.go:116`, `internal/services/drills/drills.go:164`). `schema.ValidateAIProjectOutput` (`internal/schema/project.go:40`) only parses the files. The SKILLs require that the reference answer passes and the project compiles, but nothing checks it. How often the AI breaks this rule was not measured.
**Job and outcome:** "When a test says I am wrong, I want to trust it." Success: no saved set whose own reference answer fails its test.
**Proposal:** With `evaluation.run_tests` on:
- Exercises: run `go_test` against `reference_answer`. If it fails, the output is invalid and the single retry gets the reason.
- Projects: the starter files and tests must build, and the tests must be listed.
- With `run_tests` off nothing is run; the set is marked "tests not checked".

**Out of scope:** other languages, running code when the setting is off, proving that a project can be solved.
**UX:** the job card shows the phase "Checking the tests". On failure after the retry, the job error names the exercise. The exercises tab shows "tests checked" or "not checked" for each exercise with a hidden test.
**Technical design:** call the existing sandbox functions inside the validation step, after the schema checks. Fields `tests_checked` in the rubric file (locked, private) and, for display, in the manifest: both optional, so old files stay valid. `skipped` (no Go installed, timeout of the tool) never fails the job. `exercise-generator` and `project-generator` get a minor bump that asks for `reference_answer` as a complete Go file when `go_test` exists. No migration.
**Invariant check:** AI returns JSON only; runs only with the existing opt-in, imports limits and time limits; all adapters.
**Acceptance criteria:**
- Given a test that its reference answer fails, when the retry is correct, then the correct set is saved.
- Given two wrong outputs, then the job fails, names the exercise, and no file is left.
- Given `run_tests=false`, then no process starts and the set is saved as "not checked".
- Given a project whose starter does not compile, then it is rejected; one whose tests fail on the starter is accepted.
- Given a machine without Go, then the set is saved as "not checked".

**Tests:** `exercises_test.go`, `projects_test.go`, `compile_test.go` with real Go (skipped if absent), schema tests for old files.
**Risk:** a longer job and some extra retries; reference answers that are only snippets must count as "not checked", not as failed.
**Effort:** M.
**Open questions:** none blocking.

## F-21 — Better review session: relearn, mix, size
**Problem:** A forgotten card comes back tomorrow at the earliest, so the learner leaves without recalling it once. All cards come before all drills. A long absence gives one endless queue with no stopping point.
**Evidence:** `internal/services/topics/fsrs.go:10,41-45` (minimum one day, no same-day step, marked as a shortcut); `internal/services/topics/flashcards.go:196-225` (cards, then drills, oldest first; no size limit).
**Job and outcome:** "When I have 10 minutes, I want a session I can finish, and I want to leave knowing what I had forgotten." Success: share of "Again" cards recalled before the session ends; sessions finished.
**Proposal:**
- T22.11 — relearn: "Again" brings the card back after 10 minutes, until it is graded Hard or better; then it follows the FSRS date.
- T22.12 — mix and size: drills are spread between cards, neighbouring items come from different topics where possible, and the session stops after `review.session_size` items (default 20) with "Continue" and "Enough for today".

**Out of scope:** notifications, streaks, tuned FSRS parameters, limits on new cards.
**UX:** `/review` shows "7 of 20 · 43 due in all". If only relearning cards are left and none is due yet, the page says when the next one comes and lets the learner take it now. End page: number reviewed, share recalled, and both buttons. With no cards at all (today it wrongly says "done") the page explains how to make cards and links to a topic. Drills are unchanged when `run_tests` is off.
**Technical design:**
- `flashcards.relearn_at TEXT NULL` (migration 0030). "Again" stores the FSRS state as today and sets `relearn_at = now + 10 min`; the due query uses `COALESCE(relearn_at, due_at)`. A passing grade clears it. Relearn grades are logged in `card_reviews` with `relearn = 1` and are left out of the retention figure and do not change stability.
- Order: a pure function in Go over due ids (seeded by the local day), so a refresh does not reshuffle.
- The session counter is the number of reviews since the session start, kept in the query string; no session table.
- Rollback: the column can stay unused. Anki export is unchanged.

**Invariant check:** pure Go; single-user; no file touched.
**Acceptance criteria:**
- Given "Again" at 10:00, then the card is due at 10:10, and after "Good" its next date is the FSRS date from the first grade.
- Given three "Again" grades in one session, then stability is reduced once.
- Given 10 cards and 5 drills due, then no more than 3 cards stand between two drills.
- Given 50 due items, then the session ends after 20 and "Continue" starts a new one.
- Given no cards in the app, then "done" is not shown.
- FSRS reference values in `fsrs_test.go` are unchanged.

**Tests:** `fsrs_test.go`, `nextdue_test.go`, `cardreviews_test.go`, httpserver `review_test.go`, migration test, Playwright session.
**Risk:** retention statistics must not count relearn steps.
**Effort:** M, two tasks.
**Open questions:** Is 20 the right default? It is a setting.

## F-22 — Lessons that know the learner
**Problem:** Every lesson is written as if it were the first. The AI does not see what was taught before or where the learner is weak. "Make it simpler" is sent without the lesson that should become simpler.
**Evidence:** `internal/services/lessons/lessons.go:209-250` sends titles, the excerpt, the chapter text and the request only. `Weaknesses` is used for exercises and drills, and only from the current set (`internal/services/exercises/focus.go:35-36`).
**Job and outcome:** "I want the next lesson to build on what I know and repeat what I keep getting wrong." Success: fewer repeated error types per week in `/insights`.
**Proposal:** Add to the lesson input:
1. the current lesson, when regenerating with a note;
2. keywords of up to 10 earlier lessons in the roadmap, as "already taught";
3. up to 5 frequent error types and 5 weakest exercise titles from evaluated topics of the same roadmap, as "known difficulties".

**Out of scope:** sending answers or notes, long-term learner profiles, regenerating old lessons automatically.
**UX:** a checkbox "Use my results from this roadmap", on by default, with a list of what is sent. The lesson list shows whether it was used. With no history the checkbox is hidden.
**Technical design:** `task.json` gets optional `known_terms` and `difficulties`; `previous_lesson.md` joins the whitelist `inputNames` (`internal/ai/prompt/composer.go:34`), cut to `max_source_bytes`. New query beside `Weaknesses` for a roadmap. `lesson-generator` 1.4.0: build on known terms, one short paragraph for relevant difficulties, never mention scores. `jobs.params` records the choice. No migration.
**Privacy:** exercise titles and error types go to the chosen AI tool, as they already do for exercises; the privacy text in Settings is extended.
**Invariant check:** JSON only; data marked as data, not instructions; all adapters.
**Acceptance criteria:**
- Given no evaluated topics and no note, then `task.json` is byte-for-byte as today.
- Given a regeneration with a note, then `previous_lesson.md` is the current file on disk.
- Given the checkbox off, then no difficulties are sent.
- Given an archived topic or an excluded exercise, then it is not used.
- Given 50 earlier lessons, then at most 10 are used and the limit holds.

**Tests:** `lessons_test.go` (golden inputs), composer whitelist, `skills_test.go`, handler test for the checkbox.
**Risk:** better lessons cannot be proven without real AI runs; compare a few lessons by hand with the user's approval.
**Effort:** M.
**Open questions:** Is sending difficulties on by default acceptable? Recommendation: yes, with the visible checkbox.

## F-23 — Guided first run
**Problem:** A new user is sent to a privacy form, then sees an empty page with an import button. Nothing explains that an AI tool must be ready, what a roadmap file looks like, or what happens next.
**Evidence:** `internal/ui/templates/topics.html:4` (one sentence and one link); `internal/ui/templates/new.html` (file field only). Seen in the browser on an empty data folder.
**Job and outcome:** "When I open the app for the first time, I want my first lesson within minutes." Success: a new folder reaches a first lesson without reading the README.
**Proposal:** On an empty `/topics`, show three steps with their real state: (1) AI tool ready, (2) roadmap imported, (3) first lesson made. Offer a small built-in sample roadmap, a short example of the Markdown format, and a "paste text" box beside the file field.
**Out of scope:** a product tour, accounts, AI-written roadmaps, video.
**UX:** step 1 uses the existing doctor check and shows its hint when it fails; the check starts by a click, shows progress and cannot be started twice. The sample is imported through the normal preview. Once a lesson exists the list disappears.
**Technical design:** state is computed, not stored. The sample is an embedded file, one for each UI language, passed to `createDraft` (`internal/services/roadmaps/drafts.go:103`). `POST /roadmaps/drafts` accepts `text` as an alternative to the file with the same size and UTF-8 checks. No migration.
**Invariant check:** nothing is created before the normal confirm; the privacy acknowledgement still comes first.
**Acceptance criteria:**
- Given an empty folder, then three steps are shown and only step 1 is the main action.
- Given a failed check, then its hint is shown and import is still possible.
- Given the sample, then it opens in the preview and nothing is recorded before confirm.
- Given pasted text over the limit or not UTF-8, then the same error as for a file.
- Given both a file and text, then 422.
- Given one finished lesson, then the list is gone.

**Tests:** `drafts_test.go`, `server_test.go`, `i18n_test.go`, Playwright from an empty folder in both languages and at 390 px.
**Effort:** M.
**Open questions:** Topic of the sample? Recommendation: five short Go topics, since Go has the most features.

## F-24 — Import that never blocks the learner
**Problem:** After an upload the AI analysis starts by itself. While it runs, confirm is disabled, "Continue without AI" is missing and there is no cancel. With the 15-minute limit allowed in settings this can take long. If the learner leaves, no page lists the unfinished import.
**Evidence:** `internal/ui/templates/draft.html:15,85-92`; `internal/httpserver/handlers_panel.go:501-504` (`loadJob` refuses jobs without a topic, so `POST /jobs/{id}/cancel` gives 404); `internal/ui/templates/jobs.html:22` (no buttons without a topic). No list of drafts exists.
**Job and outcome:** "When I know how my file is divided, I want to import it now." Success: an import can be completed within seconds, with or without AI.
**Proposal:** "Cancel analysis" and "Continue without AI" are always available. `/roadmaps/new` lists unfinished imports with name, time left and "Continue" or "Discard".
**Out of scope:** pausing jobs, several analyses at once, longer draft life.
**UX:** "Continue without AI" during analysis cancels it and confirms in one step. If the analysis finishes at that moment, the learner's choice wins. A cancelled analysis can be started again. Discard asks for confirmation.
**Technical design:** allow `loadJob` for draft jobs and answer with the draft fragment; `confirmDraft` with `no_ai=1` calls `runner.Cancel` first and then confirms (`handlers_roadmaps.go:483`). `drafts.List` reads `import_drafts`; `POST /roadmaps/drafts/{id}/discard` (CSRF, `confirm=1`) removes the row, as expiry does today (`drafts.go:277`). No migration.
**Invariant check:** no file is deleted; one active job per scope is kept.
**Acceptance criteria:**
- Given a running analysis, when I cancel, then it ends as `canceled` and the confirm buttons work.
- Given a running analysis, when I continue without AI, then the roadmap is created once and a late AI result changes nothing.
- Given two unfinished imports, then both are listed and expired ones are not.
- Given a discard without `confirm=1`, then nothing is removed.

**Tests:** `drafts_test.go`, `autodetect_test.go`, `jobs_test.go` (race between cancel and commit, with the race detector), Playwright.
**Effort:** M.
**Open questions:** none.

## F-25 — Job feedback next to the form
**Problem:** Questions, recall, cards and drills are far down the lesson page, but their status appears at the top. After a click nothing visible happens.
**Evidence:** the forms target `#job-area` (`internal/ui/templates/topic.html:64,76,93,112`), which is at the top (`topic.html:358`). Measured in the browser: the status was 872 px above the visible area.
**Job and outcome:** "When I press a button, I want to see that it worked." Success: no repeated submits; the result appears where the learner asked for it.
**Proposal:** Each section has its own short status line beside its button: queued, running, done or failed, with cancel and retry. When done, that section is updated in place.
**Out of scope:** WebSockets, push messages, several jobs at once for one topic.
**UX:** while another job on the topic runs, the buttons are disabled and the reason is shown. Only one live region announces the change. On failure the typed question or recall stays in the box. Without JavaScript the page returns to the section by its anchor.
**Technical design:** the poll route `GET /jobs/{id}/card` learns the section from the job kind and returns the card with `hx-swap-oob` for that section, replacing the page reload of CR-76 in these four cases. Section fragments are split out of `topic.html`; their data functions already exist. Plain-form answers redirect to `#qa`, `#recall`, `#cards`, `#drills`. No migration.
**Invariant check:** CSP unchanged (no inline script); CSRF as today.
**Acceptance criteria:**
- Given a question sent from the bottom of the page, then its status is visible without scrolling at 1280×800 and 390×780.
- Given the job ends, then only that section changes, and text typed in other sections and the scroll position stay.
- Given a failure, then the message, its hint and retry are in the section.
- Given no JavaScript, then the page opens at the section.

**Tests:** `poll_test.go`, `qa_test.go`, `recall_test.go`, Playwright with scroll checks.
**Effort:** M.
**Open questions:** none.

## F-26 — Offer Go-only features only for Go topics
**Problem:** Output drills and chapter projects always produce Go code, but are offered for every topic. A Python or SQL learner gets Go programs.
**Evidence:** `internal/httpserver/handlers_drills.go:75-82` checks only the setting and the lesson; `internal/httpserver/handlers_project.go:39-46` checks only that sub-topics exist; `internal/services/evaluation/run.go:38` builds `package main`.
**Job and outcome:** "I want to be offered only what fits my subject."
**Proposal:** Show and accept the two features only if the topic, or one of its sub-topics for a project, has a current exercise with a `.go` answer file. Otherwise show one line that explains why.
**Out of scope:** running other languages (rejected in TDD §15.7), guessing the language from text.
**UX:** before the first exercise set exists, the line says "Make exercises first; drills are available for Go". Existing drills and projects stay visible and usable.
**Technical design:** one query in `internal/services/topics` over `exercises` and the answer file extension, used by the page and both handlers (422 if not met). No migration, no AI change.
**Acceptance criteria:**
- Given only `.py` answers, then the buttons are absent and a direct POST gives 422 without an AI call.
- Given one `.go` answer, then both work as today.
- Given existing drills in a non-Go topic, then they are still shown and reviewed.

**Tests:** `drills_test.go`, `project_test.go`, `panel_test.go`.
**Effort:** S.
**Open questions:** none.

## F-27 — Stricter proof for recall and drills
**Problem:** Recall and grading accept an AI claim if its quote appears in the learner's text. The comparison ignores only spaces, so a Persian quote with another form of ی, ک or a half-space is "not found" and the learner loses coverage. A quote of one letter is always found. For drills, the program's real output becomes the answer even if the AI expected something else, so the explanation can contradict it.
**Evidence:** `internal/services/evaluation/guard.go:54-57`; run in a probe: the quote `a` matched, and a quote differing only in half-space and ي was not found. `internal/services/drills/drills.go:162-178` stores any non-empty result.
**Job and outcome:** "I want feedback I can believe."
**Proposal:**
- Compare after folding letter forms, digits, half-spaces and case, with the existing `SearchFold`. Require at least 8 letters, or the whole keyword when it is shorter.
- The drill output gets `expected_kind` and `expected_output`. A drill is dropped when the real kind or output differs.

**Out of scope:** judging meaning, a second AI call.
**UX:** no new element. Dropped drills are counted in the job result, as today.
**Technical design:** `QuoteInAnswer` uses the folding function; move it to a neutral package if importing `lessons` creates a cycle. `ai-drills-output.schema.json` gets two required fields; `output-predictor` 1.2.0. Stored scores are not recomputed. No migration.
**Acceptance criteria:**
- Given "برش‌ها" in the text and "برشها" in the quote, then it is found.
- Given a one-letter quote, then it is not proof, unless the keyword itself is that short.
- Given a program that prints something else than `expected_output`, then that drill is dropped and the others are kept.
- Given a nondeterministic program declared as such, then it is kept.

**Tests:** `guard_test.go`, `recall_test.go`, `drills_test.go`, `schema_test.go`, `skills_test.go`.
**Risk:** more drills are dropped; measure with real runs only with the user's approval.
**Effort:** M.
**Open questions:** none.

## F-28 — Job pages a learner can read
**Problem:** The job list does not say which topic a job belongs to, the detail page shows internal words, and the phone layout has no labels.
**Evidence:** `internal/ui/templates/jobs.html:4,20` (raw `Phase` and step status), `:39` (number, kind, status and time only). Seen at 390 px.
**Proposal:** topic or roadmap name in each row with a link; translated phases and step states; `data-label` on phones; cancel and retry for import jobs (uses F-24); technical details in a closed section.
**Out of scope:** charts, deleting history, raw AI logs on the page.
**UX:** a deleted or missing topic shows "—". Empty list: one sentence and a link to topics.
**Technical design:** one `LEFT JOIN` in `internal/jobs` list query; i18n keys `job.phase.*` with the raw value as fallback. No migration.
**Acceptance criteria:**
- Given jobs of two topics, then each row names its topic.
- Given each known phase and kind, then no untranslated word is shown in either language; an unknown phase is shown as it is.
- Given 390 px, then each value has a visible label.

**Tests:** `jobs_test.go`, `i18n_test.go`, Playwright at 390 px.
**Effort:** S.

## F-29 — Friendlier start of `hub serve`
**Problem:** After start the address is only inside a JSON log line. A busy port gives a JSON error. There is no macOS binary, although the code builds without CGO.
**Evidence:** `cmd/hub/main.go:530-535`; `Makefile` target `release` builds Windows and Linux only.
**Proposal:** print one plain line with the address; `--open` opens the browser; a busy port gets a plain sentence with the fix; `make release` adds `darwin/arm64` and `darwin/amd64`.
**Out of scope:** installers, signing, autostart, a tray icon.
**UX:** logs stay JSON on stderr as today; the plain line goes to stdout. If the browser cannot be opened, only a note is printed.
**Technical design:** bind with `net.Listen` first, so the line appears only when the port is really ours; `exec.Command` with fixed arguments (`xdg-open`, `open`, `rundll32`), never through a shell. No config key.
**Acceptance criteria:**
- Given a free port, then stdout has the URL once and only after the port is bound.
- Given a busy port, then the exit code is 1 and the message names the port and `listen`.
- Given no display, then `--open` does not stop the server.
- macOS binaries are built; whether they run is stated as "not tested" until someone runs them.

**Tests:** `cmd/hub/main_test.go`, CI build for darwin.
**Effort:** S.
**Open questions:** Is macOS wanted at all?

## F-30 — Review by keyboard and screen reader
**Problem:** Each card needs several mouse moves or tab stops. The activity calendar relies on colour. Content in another language than the page is not marked, so a screen reader uses the wrong voice.
**Evidence:** `internal/ui/templates/items.html:2-16` (no keys); `internal/ui/templates/review.html` (`act-grid`); `internal/ui/templates/insights.html:5` (`<meter>` without a name); no `lang` on `.md` containers.
**Proposal:** Space shows the answer, 1–4 grade; the keys are shown on the buttons. A text summary above the calendar. `lang` on lesson, card and report containers. Names for meters. The trend runs left to right in the English UI.
**Out of scope:** custom keys, shortcuts on other pages, a full WCAG audit.
**UX:** keys do nothing while the focus is in a field or before the answer is shown. After a grade the focus moves to the next question.
**Technical design:** about 15 lines in `app.js`; `contentLang` beside the existing `contentDir` template function. No migration.
**Acceptance criteria:**
- Given a card, then Space and 3 grade it as Good, once, also when the key is held down.
- Given focus in a text field, then the same keys type text.
- Given a Persian lesson in the English UI, then its container has `lang="fa"`.

**Tests:** node stub test in `server_test.go`, template tests, Playwright with the keyboard only.
**Effort:** S.

## F-31 — Documentation that matches the product
**Problem:** The README leaves out many shipped features and makes promises that are not true, which matters for the public release decided in T18.9.
**Evidence:** section 9 of `docs/product-audit.md` (each item with its line).
**Proposal:** correct the false statements, describe the missing features briefly, replace old design sections by links or a "historical" note, and add the AI read-access warning of `INSTALL.md` to the README.
**Out of scope:** a website, screenshots in two languages, rewriting the design document.
**Technical design:** text only. A test compares the keys of the README `toml` block with `config.example.toml`.
**Acceptance criteria:**
- Every item of audit section 9 is fixed or marked as historical.
- Every job kind, every top-level page and every config section is named in the README.
- The rebuild and backup text says exactly what is lost and what is kept.

**Tests:** the config test; a check of relative links.
**Effort:** M. Do it last, so it describes the result of Phase 22.

## F-32 — Rebuild projects, recalls and keywords (deferred)
**Problem:** After `hub rebuild` the projects, project gradings, recalls and lesson keywords are missing, although their files exist. Cards and recall then stay unavailable until the lesson is regenerated.
**Evidence:** `internal/services/rebuild/rebuild.go:5-10,509-510`.
**Why deferred:** F-18 makes rebuild a last resort, and CR-78 removes the permanent failure. Reconsider if rebuild is still needed after F-18.
**Sketch:** register `project-vN.json`, `reports/project-vN/attempt-K.json` and `recall/recall-NNN.md`; store future keywords beside the lesson in a small JSON file. **Value 2, effort M.**

## F-33 — Memory limit for code the app runs (deferred)
**Problem (hypothesis):** The sandbox limits time, output and imports, but not memory. A program that allocates without end could slow down the computer for up to a minute.
**Evidence:** no limit in `internal/services/evaluation/compile.go:100-112`; the Windows job object sets only kill-on-close (`internal/ai/procgroup/procgroup_windows.go:29`). The effect was **not** run.
**Evidence still needed:** run a runaway allocation in a disposable virtual machine and record memory use.
**Why deferred:** off by default, needs the learner's own opt-in, and the effect is unproven. **Value 2, effort M.**

## Considered and rejected in this audit
- Cloud sync, accounts and telemetry: against the local-only design, and no evidence that they are needed. F-18 covers moving to another computer.
- A configurable order of chapters or locked chapters: F-19 guides without blocking.
- Mastery that fades with time: `review.stale_days` already lists old evaluations, and F-21 brings old cards back. Reconsider after both are in use.
- Generating a roadmap from a goal with AI: useful, but the import path must be reliable first (F-23, F-24).
- Automatic recall reminder after N days: still the open question of T21.6; no new evidence.
- More calibration samples for the evaluator: needs paid runs; the missing re-run of T20.7 stays recorded there.
- Syntax highlighting: the README promises it, but it adds a dependency for a visual gain. Correct the README (F-31).

---

# Phase 26 — Better answer editor and shared courses (2026-12-30)

Status: **accepted by the user on 2026-12-30** ("ok design that and add to tasks"). F-34, F-35 and F-36 are built (T26.1, T26.2 and T26.3, 2026-12-30). Of F-42 the package is built (T26.4, 2026-12-30), the pages are not yet (T26.5). Tasks are T26.1 – T26.5 in `PROGRESS.md`. No task needs a real API key, a host or a database migration.

**Persona for every card:** an invited learner on the server (`mode = "server"`): works only in the browser, pays for AI with their own key, and cannot reach the server's disk.

Evidence comes from reading the code. The value and effort are judgements, not user research. The Go formatter facts in F-34 were tried on Go 1.26.12.

| ID | Title | Category | Value | Effort | Task | Depends on |
|---|---|---|---|---|---|---|
| F-34 | Go syntax check and Format button in the editor | Feature Enhancement | 4 | S | T26.1 | — |
| F-35 | Tab key and auto-indent in the editor | UX Improvement | 3 | S | T26.2 | — |
| F-36 | See and restore earlier answers | Feature Enhancement | 4 | S | T26.3 | F-35 (one shared function) |
| F-42 | Shared course library | New Feature | 5 | L | T26.4, T26.5 | — |

The same list of 2026-12-30 also named these ideas, which are **not designed**: F-37 edit a course in the browser, F-38 follow-up questions, F-39 cards from recall gaps, F-40 "job finished" notice, F-41 add, edit or pause a single card, F-43 create a course from a goal, F-44 progress overview for admins, F-45 review reminder emails, F-46 quick quiz graded without AI, F-47 practice links on Insights, F-48 admin comments on learners' work, F-49 two-step sign-in for admins, F-50 token use by course and job type.

## F-34 — Go syntax check and Format button in the editor
**Problem:** On the server nothing looks at a Go answer before the AI grades it, so a missing brace costs a paid evaluation.
**Evidence:** server mode forces `CompileCheck` and `RunTests` off (`internal/config/config.go:341`); `saveEditor` checks only UTF-8 and size (`internal/httpserver/handlers_editor.go:206-213`).
**Job and outcome:** "When I made a typing mistake, I want to know before I pay for grading." Success: no Go answer is graded with a syntax error the learner was not told about.
**Proposal:**
1. A saved `.go` answer with a syntax error gets a "Syntax error" badge in the answers table and in the project's file list. The badge links to the editor.
2. The editor lists the first three errors above the text box: line number, the text of that line, and the parser's message.
3. A "Format" button for `.go` files puts the `gofmt` result in the text box. Nothing is stored until Save.

**Out of scope:** type errors, unused imports and `go vet` (they need the go tool, T24.6); other languages; formatting on every save.
**UX:** a syntax error never blocks Save or Evaluate, because unfinished work must be savable. The parser names where it stopped, which can be one line after the mistake, so the text says "near line 12". A click on an error selects that line; without JavaScript the quoted line is enough to find it. Parser messages stay in English inside `<bdi dir="ltr">`; the labels are translated.
**Technical design:**
- One helper around `go/format.Source` (standard library) does both jobs: its error is the syntax check, its result is the formatted text. `go/parser` alone would be wrong: it refuses code without a `package` line, which grading accepts as a snippet (`packageName` in `internal/services/evaluation/compile.go`).
- Tried: whole files, functions only, statements only, comments only and an empty answer are accepted; 64 KB takes about 35 ms; 200,000 nested brackets give an error, not a crash. `limits.max_answer_bytes` is 200 KB.
- Only the learner's part (`editable`) is checked, so line numbers match the text box. For snippets the reported line can be past the end (line 6 of a 3-line text was seen), so it is limited to the last line.
- `showEditor` checks the text it shows. `saveEditor` gets `action=format`: after the UTF-8 and size checks and before the lock it answers with `editorPage(…, 200, "", &formatted)`, which already marks the text as unsaved and keeps the sent `base`. A chosen upload is formatted and shown the same way. Save stays the first submit button, so it stays the default.
- The badge is computed for `.go` rows whose status is `answered` or `changed`. Files over the size limit already have their own status and are not read.

**Invariant check:** parses only, runs nothing and calls no go tool; the answer file changes only through Save and its `history/` copy; no new dependency; works in both modes and the existing tests stay as they are (AC-10).
**Acceptance criteria:**
- Given a Go answer without its last brace, when I save, then it is saved, its row has the badge, and the editor names the line.
- Given valid Go code without a `package` line, then no error is shown.
- Given an unanswered `.go` file, or a `.py` or `.md` answer, then there is no badge; for the last two there is no Format button.
- Given Format on valid code, then the box holds the `gofmt` result and the file and `history/` are unchanged until Save. If another tab saved meanwhile, Save still reports the conflict.
- Given Format on broken code, then my text is unchanged and the errors are listed.

**Tests:** `TestGoCheck` (table), `TestAnswerEditorSyntax`, `TestAnswerEditorFormat`, and the badge in the answers and project tabs.
**Effort:** S.
**Open questions:** none.

## F-35 — Tab key and auto-indent in the editor
**Problem:** Tab leaves the text box and Enter always starts at column 0, so indenting code means typing spaces by hand.
**Evidence:** `internal/ui/static/app.js` has no key handling for text boxes (its two `keydown` handlers skip them, lines 110 and 128). `.code-editor` already has `tab-size: 4` (`app.css:320`).
**Job and outcome:** "I want to write code here as I do in a simple code editor."
**Proposal:** in code files only:
- Tab adds one indent, or indents every selected line. Shift+Tab removes one.
- Enter keeps the indent of the current line and adds one after `{`, `(`, `[` or `:`.
- Esc, then Tab, moves to the next control as before.

**Out of scope:** a code editor component, syntax colours, closing brackets, line numbers (non-goals of the server PRDs).
**UX:** the Esc rule is shown under the box and tied to it with `aria-describedby`, so keyboard and screen reader users are never trapped (WCAG 2.1.2). In `.md` and `.txt` answers nothing changes: Tab moves on, and Enter after a colon must not make a Markdown code block.
**Technical design:**
- The server puts `data-indent` on the text box: a tab for `.go`, four spaces for other code files, absent for prose (`prose()` in `handlers_admintopic.go` already decides that).
- One delegated `keydown` listener in `app.js`. It ignores Ctrl, Alt, Meta and `isComposing`.
- Text is changed with `document.execCommand("insertText")`, so Ctrl+Z undoes it and the `input` event that keeps the draft (CR-145) still fires. Where that returns false: `setRangeText` and a dispatched `input` event. This small function is reused by F-36.
- As built: Enter is handled on `input`, after the browser's own new line, because Chrome does not scroll to the caret after `execCommand`.

**Invariant check:** no inline script (CSP), no dependency, no server write.
**Acceptance criteria:**
- Given three selected lines, when I press Tab and then Shift+Tab, then the text is as before.
- Given the caret after `func main() {`, when I press Enter, then the new line starts with one tab.
- Given Esc and then Tab, then the focus leaves the box; the next visit to the box indents again.
- Given an indent, when I press Ctrl+Z, then it is undone, and the draft in this tab has the current text.
- Given a `.md` answer, then Tab moves the focus.

**Tests:** `TestEditorKeys`, run with node like `TestAnswerDraft`; undo and focus in real Chrome and Firefox, and typing at 390 px.
**Effort:** S.
**Open questions:** none.

## F-36 — See and restore earlier answers
**Problem:** Every save keeps the previous version, but the learner cannot open it. Only an admin can.
**Evidence:** `answerHistory` (`handlers_editor.go:246`) is called only by the admin page (`handlers_admintopic.go:210`). The editor says that the old version is in the history folder (`editor.hint`), which on the server can be reached only through the backup ZIP.
**Job and outcome:** "When my new attempt got worse, I want my earlier text back."
**Proposal:** the editor lists "Earlier versions", newest first, with number and the time each was replaced. Opening one shows it read-only below the list. "Put in the editor" copies it into the text box; Save stores it.
**Out of scope:** line-by-line comparison, deleting or naming versions, versions of notes.
**UX:** opening a version never changes the text box, so unsaved text is safe. "Put in the editor" is one step for Ctrl+Z. Without JavaScript the version opens on the same page and can be copied by hand. The hint text is changed to name the list instead of the folder.
**Technical design:**
- `GET /files/{id}/edit?old=N`, by htmx into the list's own area or as a full page. `N` must be in `answerHistory` for this file, otherwise 404. `historyRel`, `histDir` and `a.text` already do the rest, for exercises and project files, without the file header.
- No new write path: restoring is an ordinary Save, so the current text goes to `history/` first, and the conflict (CR-146) and quota checks apply.
- The time is the modification time of the history file. `archive.extract` does not set times, so after a backup import every version would show the time of the import. One line fixes that: `root.Chtimes(rel, f.Modified, f.Modified)`; the ZIP already carries the time.

**Invariant check:** read-only; an answer is still never lost or overwritten without a copy.
**Acceptance criteria:**
- Given three saves, then three versions are listed, newest first, and each shows exactly its text.
- Given unsaved text in the box, when I open a version, then the box is unchanged. After "Put in the editor", Ctrl+Z brings my text back.
- Given version 1 is put back and saved, then the answer has that text, and the text it replaced is the newest version.
- Given `?old=99`, or a file of another user, then the answer is 404.
- Given an imported backup, then the versions show their original times.
- A project file works the same way.

**Tests:** `TestAnswerVersions` (list, order, 404, project file, restore through Save), a time check in `TestRestoreWithUntrusted`, the button with node.
**Effort:** S.
**Open questions:** none.

## F-42 — Shared course library
**Problem:** Two learners of the same course each pay to generate the same lessons and exercises. A new user without a key sees no lesson at all, because the built-in sample is only an outline.
**Evidence:** each user has a separate folder and database (TDD §18.3); a backup can be imported only into an empty account (`ensureEmpty`, `cmd/hub/import.go:173`); the sample is Markdown only (`internal/ui/samples/`).
**Job and outcome:** "When my group learns the same subject, I want to start from lessons that are ready." Success: a new user opens a complete lesson within a minute, without a key and without using a token.

**Decisions:**
1. **Admins publish, and only courses of their own account.** One trusted person reads the content first, so no moderation is needed. *This is the recommended default; opening it to all users would need a report and review step.*
2. **A shared course is a copy, not a link.** Later changes on either side stay there.
3. **Only listed content is copied:** outline text and topic selection, title, and for each active topic the current lesson with its keywords and the current exercise set (questions, manifest, rubric, empty answer files).
4. **Never copied:** answers and their history, attempts, reports, scores, notes, questions, recall, cards, drills, projects, profile, target date, jobs.
5. This replaces the non-goal "sharing roadmaps between users" of the server PRDs, phases 1 and 2.

**Out of scope:** updating copies that were already added, ratings and comments, sharing with chosen people, cards, drills and projects (their rows need a job of the same user; each learner can make cards from the lesson), local mode.
**UX:**
- `/library`, "Shared courses", for every signed-in user: title, description, language, number of topics, lessons and exercise sets, date, and "Add to my courses". It is linked from `/topics` and from step 2 of the first run, only while something is shared. There is no new menu item, because the menu is already long on a phone.
- Adding needs no key and no AI. It ends on `/topics` with the new course. If the user already has a course with the same outline text, the page asks first.
- An admin sees "Share with the group" on each own course. A preview lists what will be copied, with a link to every lesson, and what is missing: topics without a lesson, sets that cannot be copied, exercises marked as broken, and topics added from suggestions, which are not part of the outline.
- The admin enters a title and a description and ticks "I have read the lessons and they contain nothing private". That matters because a lesson may have been written with the admin's profile or results.
- "Remove" (with a confirmation) takes a course off the list. Copies that users added stay. Sharing a course again makes a new entry.

**Technical design:**
- **Storage:** `<base_dir>/shared/<n>/content.json`, then `course.json` (title, description, language, numbers, publisher id, date), both with `WriteNew` through an `fsx.Root` of that folder. `course.json` is last: a folder without it is an unfinished publish, is not listed, and is removed at the next start. No table and no migration, and the host's copy of `base_dir` covers it. The limit is 32 MB per course; a larger one is refused with a clear message.
- **Package `internal/services/library`:** `Collect` (reads one course), `Store` (`Put`, `List`, `Get`, `Remove`) and `Add`. The manager opens one `Store` and passes it to each user's handler as `Settings.Library`; it is nil in local mode.
- **Collect:** the latest revision file and `roadmaps.select_rule` give the same topics again. Every selected topic that is not active in the database (unticked, or archived by hand) goes to `excluded`. A set whose manifest has another stable key (the topic was renamed in a re-import) is left out, because `hub rebuild` could not match it in a copy.
- **Empty answer files:** the database keeps only their hash (`exercises.template_sha256`). The bytes are the answer file itself while it is untouched, otherwise the first version in `history/`, as `handlers_admintopic.go:222` already does. Only bytes with exactly that hash are copied, so an answer can never be shared by mistake. If none match, the topic is shared without its exercises and the preview says so.
- **Add** reuses the import: `CreateDraft`, `SetChoice`, `SetTitle`, then `ConfirmLinked` with one new optional hook. The hook runs in the same transaction once the topics have ids, finds each topic by stable key, writes its files through Confirm's own undo list, and inserts the lesson (version 1, with keywords), the set and its exercises with `job_id` NULL, the topic status and the search text. So a course is added completely or not at all.
- The set keeps its version number, because the manifest, the rubric and the header of each answer file name it. The row inserts move out of `exercises.commit` and `lessons.commit` into functions used by both, not a third copy.
- If a stable key is not found, because the outline parser changed since publishing, nothing is created and the message asks for the course to be shared again.
- **Checks when publishing and again when adding:** manifest and rubric schemas and their cross-checks, `CheckHeadings`, sizes and valid UTF-8. The content is treated like an imported backup: untrusted, and shown only through the normal Markdown renderer. `Admit` gets the full size before anything is written.
- **Routes** (server mode only, otherwise unregistered): `GET /library`, `POST /library/{n}/add`; for admins `GET /library/share?course=ID`, `POST /library`, `POST /library/{n}/remove`. Others get 404 on the last three.
- **Audit:** `share` and `unshare` rows in the existing `audit` table, with the admin as both actor and target. `course` stays 0, because the audit page reads it as a view.
- **Documents:** TDD §18.2 and rule 2 of §18.3 (published courses become the one kind of learning content outside a user's folder), the non-goals of both PRDs, `docs/server-deploy.md` §7, `docs/server-local.md`.

**Invariant check:** Go creates all files and rows; `WriteNew` only; every path through `fsx.Root`; no CGO; no key and no AI call; a user's folder is still read only by its owner and by the admin pages.
**Acceptance criteria:**
- Given a user without a key, when they add a shared course, then they can read every lesson and exercise, all answers are "unanswered", there is no score, and no job and no token was used.
- Given an added course, then its topics, order, groups and texts equal the original; an answer can be written and graded, and a new lesson version and a new set can be made.
- Given a course whose answers, history, reports, notes, questions, recall and profile each hold a marker word, when it is shared and added, then no marker is in `shared/` or in the other user's folder.
- Given an answer file that was changed outside the browser before its first save, then that set is left out and the preview says so.
- Given a full quota, damaged content or a failure in the middle, then the user has no new course, topic or file.
- Given a removed course, then it is off the list and copies that were added still work.
- Given a user who is not an admin, then sharing and removing answer 404. In local mode every `/library` address is 404 and no page mentions it.
- Adding 200 topics with lessons and five exercises each takes under 10 seconds on the development computer. *Measured on 2026-12-30: 2.1 to 2.6 seconds on Linux (`BenchmarkAdd200`), with eight files written at once; 7.5 to 14 one by one.*

**Tests:** `library_test.go` (round trip, marker words, left-out set, rollback at each step, changed parser key), `TestLibraryPages`, `TestLibraryNeedsAdmin`, `TestLibraryLocalMode`, an audit row test, and a browser run in Persian and English at 1200 and 390 px.
**Risk:** a mistake in a shared lesson reaches the whole group; the preview is the only check. Text from a book in the outline is copied too, so the admin must be allowed to share it.
**Effort:** L, split into the package with its import hook (T26.4) and the pages, audit and documents (T26.5).
**Open questions:** Should every user be able to publish? Recommendation: no, admins only; decide before T26.5.

**Rejected for this card:** links to the publisher's data (breaks the folder boundary and makes one user's edits change another's work); a table in `accounts.db` (large texts in the account database, and a migration); copying whole backups (they hold private data); a job for adding (nothing slow enough is known; measure first).
