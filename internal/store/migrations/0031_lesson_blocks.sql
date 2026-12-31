-- T27.3: the pictures of every lesson version (docs/lesson-visuals.md §5). Rebuilt from the version's
-- file by lessons.IndexBlocks, so nothing may be kept only here.
CREATE TABLE lesson_blocks (
  id                INTEGER PRIMARY KEY,
  lesson_version_id INTEGER NOT NULL REFERENCES lesson_versions(id),
  key               TEXT NOT NULL,             -- d1
  kind              TEXT NOT NULL CHECK (kind IN ('diagram','sequence','trace','explore','check')),
  ord               INTEGER NOT NULL,
  title             TEXT NOT NULL,
  alt_text          TEXT NOT NULL,
  spec              TEXT NOT NULL,             -- the whole JSON
  spec_sha256       TEXT NOT NULL,
  UNIQUE (lesson_version_id, key)
);
