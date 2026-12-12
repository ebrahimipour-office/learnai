-- T21.3: one row per rubric criterion of an evaluated attempt item, for /insights. Carried-over items
-- have none (their rows belong to the attempt that evaluated them), so nothing is counted twice.
-- Older attempts are filled from result.json + the rubric by evaluation.BackfillCriteria.
CREATE TABLE attempt_criteria (
  attempt_item_id INTEGER NOT NULL REFERENCES attempt_items(id),
  criterion_id    TEXT NOT NULL,
  category        TEXT NOT NULL,
  awarded         INTEGER NOT NULL,
  max             INTEGER NOT NULL,
  PRIMARY KEY (attempt_item_id, criterion_id)
) WITHOUT ROWID;
