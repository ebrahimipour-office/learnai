-- T20.2: cards and drills of an older lesson version stay in review; retired_at hides them on purpose (rows are kept).
ALTER TABLE flashcards ADD COLUMN retired_at TEXT;
ALTER TABLE drills ADD COLUMN retired_at TEXT;
