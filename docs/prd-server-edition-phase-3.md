# PRD — LearningHub Server Edition, Phase 3 (admin view of learners' work)

| | |
|---|---|
| Status | **Draft, collecting requirements.** Requirement 1 (admin view) is written; more will be added. No tasks in `PROGRESS.md` until this is approved. |
| Date | 2026-12-25 |
| Branch | `server` |
| Builds on | [Phase 1](prd-server-edition.md) and [Phase 2](prd-server-edition-phase-2.md). Numbering continues from them (G11, D15, FR-67, AC-24, S18). Everything there still holds unless this document says otherwise. |
| Changes | D12, G7, FR-49 and AC-13 of Phase 2: admins may now **read** learning content (D15). |

---

## 1. Summary

LearningHub is a hosted service: each user signs in, saves their own API key and has a private copy of the whole learning app. Today an admin can invite, disable and help users, but sees only account data and numbers.

Phase 3 lets an admin follow a learner's work: open a user from the list, see the courses they imported as a table, open a course, and read everything in it: lessons, exercises, the learner's answers, scores and feedback.

**Terms.** A **course** (درسنامه) is one roadmap that the user imported, with all its topics. A **topic** is one record of a course, with its own lesson, exercises, answers and reports. The "exam" of a topic is its exercise set and the evaluated attempts.

## 2. Requirement 1: goals and non-goals

### Goals
- **G11.** An admin can go from the user list to any single answer and its feedback in the browser, without a shell on the server.
- **G12.** Looking never changes anything: not the learner's data, their progress, their jobs or their API spending.
- **G13.** Learners know that admins can see their work.

### Non-goals
- Editing, grading, commenting on or deleting a learner's work.
- Generating lessons or running evaluations for a user, or signing in as them.
- Teachers who see only some users, groups or classes. An admin sees all users.
- Exporting a user's content from the admin pages.

## 3. What exists already

| Need | State |
|---|---|
| Admin account | Done: a normal account with the admin flag, `hub user admin <email>` (FR-43) |
| User list | Done: `/admin` with status, last seen, storage, key state, jobs and tokens (FR-44) |
| Open a user and see their courses | **Missing** (5.1) |
| Open a course and its topics | **Missing** (5.2) |
| Read lesson, exercises, answers and reports | **Missing** (5.3); forbidden until now by D12 and FR-49 |

## 4. Key decisions

Items marked **⚠ confirm** are in §10.

| # | Decision | Why |
|---|---|---|
| D15 | **Admins can read learning content, read-only.** Replaces "never content" in D12. Deleting another user's account stays CLI-only. | Product decision of 2026-12-25: the admin must be able to follow each learner's work. |
| D16 | **Secrets stay hidden:** API key (including its last digits), password hash, sessions, and the raw AI request and response logs. | None of them is needed to follow learning, and they raise the damage of a stolen admin session. |
| D17 | **Separate read-only pages under `/admin`**, not the learner's own pages opened as that user. | The learner's pages have forms, start jobs and record activity. Separate pages make G12 a matter of structure, and one gate covers them all (FR-49). |
| D18 | **Opening a learner's content is recorded** in the existing audit log. | The admin page now shows personal work; the log shows who looked at what. |
| D19 | **Users are told, and accept, before their content is visible.** **⚠ confirm** | Existing users accepted a notice that only says the operator can technically read stored data. |
| D20 | **Personal notes are not shown.** **⚠ confirm** | A learner writes them for themselves; they are not part of the lesson or the exam. |

## 5. Functional requirements

### 5.1 User page
- **FR-67** Each email in the `/admin` user list links to `/admin/users/{id}`.
- **FR-68** The top of the page shows the account data already in the list (status, created, last seen, storage, key state).
- **FR-69** Below it, a table has one row per course, newest activity first: title, import date, number of topics, topics with a lesson, evaluated topics, mastered topics, average score, last activity. The numbers are calculated as on the learner's own `/topics` page. The title links to the course.
- **FR-70** A user who never signed in or has no course gets a clear empty state. Disabled users can be opened too.

### 5.2 Course page
- **FR-71** `/admin/users/{id}/courses/{course}` shows the course title, import date, target date if set, and overall progress.
- **FR-72** A table lists the topics in course order, with their groups and nesting: title, status, lesson (yes or no), answered exercises of the total, number of attempts, latest score, last activity. Archived topics are marked. The title links to the topic.

### 5.3 Topic page
- **FR-73** The topic page shows everything the topic holds, in sections that are left out or marked empty when there is nothing:

| Section | Content |
|---|---|
| Description | The source text of the topic from the imported course |
| Lesson | The current lesson, and earlier versions |
| Exercises | Every exercise set: question, difficulty, starter code, hints and which of them the learner opened, "broken exercise" flags |
| Answers | The learner's current answer to each exercise, and its earlier versions from `history/` |
| Results | Every attempt: date, total score, and per exercise the score, criteria, feedback and quoted evidence |
| Chapter project | Task, the learner's files, evaluations |
| Questions | Questions asked about the lesson or feedback, with the AI's answers |
| Memory | Recall attempts with their results; number of cards, cards due, and retention |

- **FR-74** In Results, one exercise is readable in one place: question, the answer **as it was when it was graded**, score and feedback. If the answer changed later, the page says so.
- **FR-75** A file that is missing or cannot be read is reported in its own section; the rest of the page still works.
- **FR-76** Every page has breadcrumbs (Users → user → course → topic) and a fixed line saying whose data this is and that it is read-only.

### 5.4 Access rules
- **FR-77** The pages only read. They have no form that acts on the learner's data, and viewing does not change "last opened", "last seen", hint use, review dates or activity charts.
- **FR-78** Viewing does not start, resume or cancel the user's jobs and never uses anyone's API key.
- **FR-79** Non-admins get 404 on all these routes. So does an admin for a user, course or topic that does not exist, or a course or topic that belongs to a user other than the one in the address.
- **FR-80** D16 applies to every page. Files are reached only by their database ID through the read-only `fsx.Root` of that user; no page takes or shows a path on the server.
- **FR-81** Learner and AI text is untrusted: it goes through the same Markdown sanitizer and CSP as in the learner's app. This matters more here, because a script would run in an admin's session.

### 5.5 Audit and privacy
- **FR-82** Opening a user page, a course or a topic adds an audit row: who, which user, which page (IDs, no titles) and when. Repeated views of the same page by the same admin within one hour make one row. Kept for 1 year, as today.
- **FR-83** If the audit row cannot be written, the content is not shown.
- **FR-84** The privacy notice says in plain words that admins of this server can read the user's courses, lessons, answers, scores and questions, what they cannot see (D16, D20), and that every view is recorded.
- **FR-85** The accepted notice gets a version. Users who accepted the older one must accept the new one at their next visit. Until then an admin sees the account data and numbers of that user (as today), with a line saying why the rest is closed.

## 6. Non-functional requirements

| Area | Requirement |
|---|---|
| Isolation | Learners still cannot reach each other (AC-1). The admin pages are the only way across, and only for reading. |
| Speed | User, course and topic pages open in under 1 second for a user with 1,000 topics and 100 attempts. This is a starting target, to be measured in S21. |
| Local mode | Unchanged (AC-10): no admin pages, no new notice. |
| Languages | Persian (RTL) and English, usable at 390 px; tables turn into cards as on `/admin`. |
| Times | Shown in the **admin's** time zone once T24.10 is done. |

**Notes for the design.** The numbers on `/admin` are read today without opening the user's app instance, because opening it starts their job runner; these pages must do the same (FR-78). A disabled user's database may still have an older schema after an upgrade, because it is migrated only when it is opened; the pages must handle that without starting jobs. The audit table needs a new column, so `accounts.db` gets a third migration.

## 7. User flows

1. **Follow a learner:** `/admin` → click an email → table of courses → click a course → table of topics → click a topic → read the lesson, the answers and the feedback.
2. **Check a doubtful score:** topic page → Results → attempt → question, graded answer, criteria and feedback side by side.
3. **Existing user after the upgrade:** next visit → new privacy notice → accept → continues as before, and admins can now open their courses.

## 8. Acceptance criteria

- **AC-24** From `/admin`, an admin reaches any answer of any user and its feedback by clicking only, and the texts and scores equal those on the learner's own pages.
- **AC-25** Every new route gives 404 to a normal user and to an admin whose flag was just removed; a course or topic ID of user A under user B's address gives 404.
- **AC-26** After an admin has opened every page of a user, that user's database and files are unchanged, no job was started and no request was sent to the AI provider. Tested with a queued job in place.
- **AC-27** The key, its last digits, the password hash, session IDs, personal notes and server paths appear on none of the pages.
- **AC-28** Each view leaves exactly one audit row per hour and page, and with the audit table failing no content is shown.
- **AC-29** For a user who has not accepted the new notice, the content pages are closed and the numbers still show.
- **AC-30** A lesson, an answer and a question containing HTML and script show as harmless text on the admin pages.

## 9. Milestones (proposed task list)

| Task | Content | Depends on | Size |
|---|---|---|---|
| S18 | Audit of views, versioned privacy notice (FR-82 – FR-85) | — | M |
| S19 | Read-only access to a user's data, user page and course page (FR-67 – FR-72, FR-77 – FR-81) | S18 | M |
| S20 | Topic page (FR-73 – FR-76) | S19 | L |
| S21 | Deployment guide, acceptance AC-24 – AC-30 in a browser, desktop and 390 px | S20 | S |

S18 comes first so that content is never visible without the notice and the log.

## 10. Open questions (need a decision)

1. **Consent:** must existing users accept the new notice before admins see their content (D19, recommended), or is it enough to show it?
2. **Personal notes:** hidden from admins (D20, recommended), or shown with the rest?
3. **Should learners see when an admin opened their work**, as a list on their Account page? Recommended: not in the first version; the log is kept, so it can be added later.

## 11. Risks

| Risk | Mitigation |
|---|---|
| A stolen admin session now exposes every learner's work | Read-only, no secrets (D16), every view logged, the flag is granted only from the CLI and removing it works at once. Give the flag to few people. MFA for admins is worth doing before the service is opened to the public. |
| Learners write less freely when they are watched | Clear notice; notes stay private (D20). |
| Two sets of pages for the same content drift apart | Reuse the learner app's queries and rendering; only the page frame is new. |
