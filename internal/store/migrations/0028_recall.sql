-- T21.6: jobs.kind 'recall' and recall_attempts (one row per blank-page recall; the learner's text is
-- topics/<dir>/recall/recall-NNN.md, registered in files as kind 'answer'). jobs is rebuilt as in 0020.
CREATE TABLE jobs_new (
  id                 INTEGER PRIMARY KEY,
  kind               TEXT NOT NULL CHECK (kind IN ('lesson','exercises','evaluate','roadmap_analyze','chapter_detect','qa','flashcards','drills','project','project_evaluate','recall')),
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

-- covered/total: lesson keywords the text covers (counted in Go); missed and misconceptions are JSON arrays of strings.
CREATE TABLE recall_attempts (
  id                INTEGER PRIMARY KEY,
  topic_id          INTEGER NOT NULL REFERENCES topics(id),
  lesson_version_id INTEGER NOT NULL REFERENCES lesson_versions(id),
  file_id           INTEGER NOT NULL REFERENCES files(id),
  covered           INTEGER NOT NULL,
  total             INTEGER NOT NULL CHECK (total >= 1),
  missed            TEXT NOT NULL DEFAULT '[]',
  misconceptions    TEXT NOT NULL DEFAULT '[]',
  job_id            INTEGER NOT NULL REFERENCES jobs(id),
  created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  CHECK (covered BETWEEN 0 AND total)
);
CREATE INDEX idx_recall_topic ON recall_attempts(topic_id, id DESC);
