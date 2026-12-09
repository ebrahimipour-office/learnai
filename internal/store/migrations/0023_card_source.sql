-- T20.8: where a card came from; 'mistake' cards are made from one attempt's weak reports and survive lesson retirement.
ALTER TABLE flashcards ADD COLUMN source TEXT NOT NULL DEFAULT 'lesson' CHECK (source IN ('lesson','mistake'));
ALTER TABLE flashcards ADD COLUMN attempt_id INTEGER REFERENCES attempts(id);
