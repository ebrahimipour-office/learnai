-- T13.14: lesson search text now drops Arabic diacritics (lessons.SearchFold). Emptying the index
-- makes lessons.IndexMissing re-index every current lesson at the next startup.
DELETE FROM lesson_fts;
