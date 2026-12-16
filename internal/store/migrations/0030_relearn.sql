-- T22.11: a card graded Again comes back after 10 minutes (relearn_at); NULL = follows due_at.
-- card_reviews.relearn marks those repeat grades, which do not count as recall in the statistics.
ALTER TABLE flashcards ADD COLUMN relearn_at TEXT;
ALTER TABLE card_reviews ADD COLUMN relearn INTEGER NOT NULL DEFAULT 0;
