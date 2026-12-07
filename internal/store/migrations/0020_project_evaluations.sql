-- T19.3: jobs.kind 'project_evaluate' and project_evaluations (one row per grading of a project version;
-- the report is reports/project-vN/attempt-K.json). jobs is rebuilt as in 0019.
CREATE TABLE jobs_new (
  id                 INTEGER PRIMARY KEY,
  kind               TEXT NOT NULL CHECK (kind IN ('lesson','exercises','evaluate','roadmap_analyze','chapter_detect','qa','flashcards','drills','project','project_evaluate')),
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

-- tests_total NULL: the tests did not run (evaluation.run_tests off or skipped), the score is the AI's alone.
CREATE TABLE project_evaluations (
  id           INTEGER PRIMARY KEY,
  project_id   INTEGER NOT NULL REFERENCES projects(id),
  attempt      INTEGER NOT NULL CHECK (attempt >= 1),
  score        INTEGER NOT NULL CHECK (score BETWEEN 0 AND 100),
  tests_passed INTEGER,
  tests_total  INTEGER,
  report_file  INTEGER NOT NULL REFERENCES files(id),
  job_id       INTEGER NOT NULL REFERENCES jobs(id),
  created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  UNIQUE (project_id, attempt),
  CHECK ((tests_total IS NULL) = (tests_passed IS NULL) AND (tests_total IS NULL OR tests_passed BETWEEN 0 AND tests_total))
);
