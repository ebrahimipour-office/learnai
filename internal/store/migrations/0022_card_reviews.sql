-- T20.4: one row per card grade; the scheduler is unchanged, this is the log retention stats (and later FSRS) read.
CREATE TABLE IF NOT EXISTS card_reviews (
  id          INTEGER PRIMARY KEY,
  card_id     INTEGER NOT NULL REFERENCES flashcards(id),
  knew        INTEGER NOT NULL,
  box_before  INTEGER NOT NULL,
  box_after   INTEGER NOT NULL,
  reviewed_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_card_reviews_at ON card_reviews(reviewed_at);
