-- T17.5: which step hints of an exercise were revealed. The hint text stays in rubric-vN.json on disk;
-- this table lives only in the DB and hub rebuild does not restore it (like flashcards and drill_answers).
CREATE TABLE hint_reveals (
  id          INTEGER PRIMARY KEY,
  exercise_id INTEGER NOT NULL REFERENCES exercises(id),
  level       INTEGER NOT NULL CHECK (level BETWEEN 1 AND 3),
  created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  UNIQUE (exercise_id, level)
);
