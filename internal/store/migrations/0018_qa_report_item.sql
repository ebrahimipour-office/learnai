-- T18.4: a question about one exercise report. NULL = a question about the lesson (as before).
ALTER TABLE lesson_qa ADD COLUMN attempt_item_id INTEGER REFERENCES attempt_items(id);
CREATE INDEX idx_lesson_qa_item ON lesson_qa(attempt_item_id, id);
