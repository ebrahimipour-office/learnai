-- T27.7: answers to the questions inside a lesson (docs/lesson-visuals.md §7). Append-only. lesson_blocks is
-- rebuilt from the file, so an answer refers to the key and the hash of the question it was given to.
CREATE TABLE block_answers (
  id                INTEGER PRIMARY KEY,
  lesson_version_id INTEGER NOT NULL REFERENCES lesson_versions(id),
  block_key         TEXT NOT NULL,
  spec_sha256       TEXT NOT NULL,
  choice            INTEGER NOT NULL CHECK (choice >= 0),
  correct           INTEGER NOT NULL CHECK (correct IN (0,1)),
  created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX idx_block_answers ON block_answers(lesson_version_id, block_key);
