package topics

import (
	"context"
	"database/sql"
	"errors"

	"learninghub/internal/domain"
)

// Question is one answered lesson question (lesson_qa, T10.21).
type Question struct {
	Question, AnswerMD string
	Version            int64 // lesson version it was asked about
	CreatedAt          string
}

// Questions lists the newest limit answered questions, newest first; limit < 0 = all.
// itemID 0 = the topic's lesson questions; otherwise the questions about that attempt item's report (T18.4).
func (s *Service) Questions(ctx context.Context, topicID, itemID int64, limit int) ([]Question, error) {
	item := sql.NullInt64{Int64: itemID, Valid: itemID != 0}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT q.question, q.answer_md, v.version, q.created_at
		FROM lesson_qa q JOIN lesson_versions v ON v.id = q.lesson_version_id
		WHERE q.topic_id = ? AND q.attempt_item_id IS ? ORDER BY q.id DESC LIMIT ?`, topicID, item, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Question
	for rows.Next() {
		var q Question
		if err := rows.Scan(&q.Question, &q.AnswerMD, &q.Version, &q.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ReportQuestion is a question about an exercise's report, with where that report is.
type ReportQuestion struct {
	Question
	SetVersion, AttemptNo int64
	ExID                  string
}

// ReportQuestions lists the newest limit questions about any report of the topic, newest first; limit < 0 = all.
func (s *Service) ReportQuestions(ctx context.Context, topicID int64, limit int) ([]ReportQuestion, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT q.question, q.answer_md, v.version, q.created_at, es.version, a.attempt_no, e.ex_id
		FROM lesson_qa q JOIN lesson_versions v ON v.id = q.lesson_version_id
			JOIN attempt_items i ON i.id = q.attempt_item_id JOIN attempts a ON a.id = i.attempt_id
			JOIN exercises e ON e.id = i.exercise_id JOIN exercise_sets es ON es.id = e.set_id
		WHERE q.topic_id = ? ORDER BY q.id DESC LIMIT ?`, topicID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReportQuestion
	for rows.Next() {
		var q ReportQuestion
		if err := rows.Scan(&q.Question.Question, &q.AnswerMD, &q.Version, &q.CreatedAt, &q.SetVersion, &q.AttemptNo, &q.ExID); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ReportItem is an attempt item that has its own report file (T18.4).
type ReportItem struct {
	ID, SetVersion, AttemptNo int64
	ExID, Title, ReportRel    string
}

// ReportItemOf returns the topic's attempt item itemID; domain.ErrNotFound if it belongs to
// another topic or has no report file of its own (a carried_over item points at an older one).
func (s *Service) ReportItemOf(ctx context.Context, topicID, itemID int64) (*ReportItem, error) {
	x := ReportItem{ID: itemID}
	err := s.db.Reader().QueryRowContext(ctx, `SELECT es.version, a.attempt_no, e.ex_id, e.title, f.rel_path
		FROM attempt_items i JOIN attempts a ON a.id = i.attempt_id JOIN exercises e ON e.id = i.exercise_id
			JOIN exercise_sets es ON es.id = e.set_id JOIN files f ON f.id = i.report_file
		WHERE i.id = ? AND es.topic_id = ?`, itemID, topicID).Scan(&x.SetVersion, &x.AttemptNo, &x.ExID, &x.Title, &x.ReportRel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}
