-- T21.1: FSRS state. NULL stability = never reviewed. Existing rows start at their Leitner interval
-- (box b = 2^(b-1) days), reviewed that long before they fall due; difficulty 5 is a middling start.
ALTER TABLE flashcards ADD COLUMN stability REAL;
ALTER TABLE flashcards ADD COLUMN difficulty REAL;
ALTER TABLE flashcards ADD COLUMN last_review_at TEXT;
ALTER TABLE drills ADD COLUMN stability REAL;
ALTER TABLE drills ADD COLUMN difficulty REAL;
ALTER TABLE drills ADD COLUMN last_review_at TEXT;
ALTER TABLE card_reviews ADD COLUMN grade INTEGER;
ALTER TABLE drill_answers ADD COLUMN grade INTEGER;
UPDATE flashcards SET stability = 1 << (box - 1), difficulty = 5,
  last_review_at = strftime('%Y-%m-%dT%H:%M:%fZ', due_at, '-' || (1 << (box - 1)) || ' days') WHERE box > 1;
UPDATE drills SET stability = 1 << (box - 1), difficulty = 5,
  last_review_at = strftime('%Y-%m-%dT%H:%M:%fZ', due_at, '-' || (1 << (box - 1)) || ' days') WHERE box > 1;
