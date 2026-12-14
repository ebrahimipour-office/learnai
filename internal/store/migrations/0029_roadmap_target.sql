-- T21.9: optional target date of a roadmap, a local calendar date YYYY-MM-DD; NULL = none.
ALTER TABLE roadmaps ADD COLUMN target_date TEXT;
