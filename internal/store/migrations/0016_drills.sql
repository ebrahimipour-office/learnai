-- T16.2: jobs.kind 'drills' and the drills / drill_answers tables (predict-the-output drills; DB only, no file).
-- jobs is rebuilt as in 0012; idx_jobs_finished (0013) is recreated too since DROP TABLE removes it.
CREATE TABLE jobs_new (
  id                 INTEGER PRIMARY KEY,
  kind               TEXT NOT NULL CHECK (kind IN ('lesson','exercises','evaluate','roadmap_analyze','chapter_detect','qa','flashcards','drills')),
  scope_key          TEXT NOT NULL,
  topic_id           INTEGER REFERENCES topics(id),
  roadmap_id         INTEGER REFERENCES roadmaps(id),
  status             TEXT NOT NULL CHECK (status IN ('queued','running','succeeded','failed','canceled')),
  cancel_requested   INTEGER NOT NULL DEFAULT 0,
  params             TEXT NOT NULL DEFAULT '{}',
  inputs_fingerprint TEXT,
  retry_of           INTEGER REFERENCES jobs(id),
  phase              TEXT,
  progress_done      INTEGER NOT NULL DEFAULT 0,
  progress_total     INTEGER NOT NULL DEFAULT 0,
  error_code         TEXT,
  error_message      TEXT,
  commit_journal     TEXT,
  result_ref         TEXT,
  adapter TEXT, model TEXT, skill TEXT, skill_version TEXT,
  usage              TEXT,
  log_dir            TEXT,
  enqueued_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  started_at         TEXT,
  heartbeat_at       TEXT,
  finished_at        TEXT,
  not_before         TEXT,
  auto_attempt       INTEGER NOT NULL DEFAULT 0
);
INSERT INTO jobs_new SELECT * FROM jobs;
DROP TABLE jobs;
ALTER TABLE jobs_new RENAME TO jobs;
CREATE UNIQUE INDEX uq_jobs_active_scope ON jobs(scope_key) WHERE status IN ('queued','running');
CREATE INDEX idx_jobs_queue ON jobs(status, enqueued_at);
CREATE INDEX idx_jobs_topic ON jobs(topic_id, enqueued_at DESC);
CREATE INDEX idx_jobs_scope ON jobs(scope_key, id);
CREATE INDEX idx_jobs_finished ON jobs(finished_at);

-- kind and expected come from the software running the program (T16.1), never from the AI.
-- Leitner box 1..5; due_at is UTC text in the same format as created_at, so it compares as a string.
CREATE TABLE drills (
  id                INTEGER PRIMARY KEY,
  topic_id          INTEGER NOT NULL REFERENCES topics(id),
  lesson_version_id INTEGER NOT NULL REFERENCES lesson_versions(id),
  concept           TEXT NOT NULL,
  program           TEXT NOT NULL,
  kind              TEXT NOT NULL CHECK (kind IN ('output','nondeterministic','compile_error')),
  expected          TEXT NOT NULL,
  explanation_md    TEXT NOT NULL,
  box               INTEGER NOT NULL DEFAULT 1 CHECK (box BETWEEN 1 AND 5),
  due_at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  job_id            INTEGER NOT NULL REFERENCES jobs(id),
  created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX idx_drills_due ON drills(due_at);
CREATE INDEX idx_drills_topic ON drills(topic_id);

CREATE TABLE drill_answers (
  id         INTEGER PRIMARY KEY,
  drill_id   INTEGER NOT NULL REFERENCES drills(id),
  prediction TEXT NOT NULL DEFAULT '',
  choice     TEXT NOT NULL CHECK (choice IN ('output','nondeterministic','compile_error')),
  confidence INTEGER NOT NULL CHECK (confidence BETWEEN 1 AND 3),
  correct    INTEGER NOT NULL CHECK (correct IN (0,1)),
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX idx_drill_answers_drill ON drill_answers(drill_id);
