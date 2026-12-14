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
