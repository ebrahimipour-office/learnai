-- T14.1: lesson search text now drops all whitespace too (lessons.SearchFold), so ZWNJ, space and
-- no space match each other. Emptying the index makes lessons.IndexMissing re-index at startup.
DELETE FROM lesson_fts;
