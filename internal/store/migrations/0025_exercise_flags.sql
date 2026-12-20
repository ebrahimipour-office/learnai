-- T21.2: the user marked an exercise broken. DB only (like hint_reveals); the reason is never sent to the
-- evaluator (RK5). The next evaluation writes excluded:true into result.json, which rebuild restores; marks set after that evaluation are not restored (CR-79).
CREATE TABLE exercise_flags (
  exercise_id INTEGER PRIMARY KEY REFERENCES exercises(id),
  reason      TEXT NOT NULL DEFAULT '',
  created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
