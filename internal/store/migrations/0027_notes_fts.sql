-- T21.5: searchable text of each topic's current learner note (topics/<dir>/notes/notes-NNNN.md);
-- rowid = topics.id, body = lessons.SearchFold(note), same trigram settings as lesson_fts after 0014/0015.
-- Filled on save and by topics.IndexNotes at startup.
CREATE VIRTUAL TABLE note_fts USING fts5(body, tokenize = 'trigram');
