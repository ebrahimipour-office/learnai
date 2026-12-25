package topics

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// What an admin sees of a learner's courses (T25.2, TDD §19.4). Nothing here writes: it runs on a
// database opened with mode=ro.

// Course is an imported roadmap. Its Items include archived topics; the counts cover the active ones only,
// so they equal those of the learner's own /topics page.
type Course struct {
	*Node
	Created    time.Time
	WithLesson int
	Last       time.Time // latest activity; zero = none
}

// TopicStat is what the course page shows of a topic besides its Node.
type TopicStat struct {
	Lesson   bool
	Attempts int // over all exercise sets; Node.Score is of the current one
	Last     time.Time
	Answers  []Exercise // of the current set; only AnswerRel and TemplateSHA are filled
}

// activity has a row (topic_id, at) per recorded event of a topic (FR-69).
const activity = `
		WITH activity AS (
		  SELECT id AS topic_id, last_opened_at AS at FROM topics
		  UNION ALL SELECT topic_id, created_at FROM lesson_versions
		  UNION ALL SELECT topic_id, created_at FROM exercise_sets
		  UNION ALL SELECT s.topic_id, a.finished_at FROM attempts a JOIN exercise_sets s ON s.id = a.set_id
		  UNION ALL SELECT c.topic_id, v.reviewed_at FROM card_reviews v JOIN flashcards c ON c.id = v.card_id
		  UNION ALL SELECT topic_id, created_at FROM lesson_qa
		  UNION ALL SELECT topic_id, created_at FROM recall_attempts
		  UNION ALL SELECT p.topic_id, e.created_at FROM project_evaluations e JOIN projects p ON p.id = e.project_id)`

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s) // "" or damaged = zero, shown as none
	return t
}

func (s *Service) HasCourse(ctx context.Context, id int64) (ok bool, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM roadmaps WHERE id = ?)`, id).Scan(&ok)
	return ok, err
}

// HasTopic tells whether the topic is one of the course's.
func (s *Service) HasTopic(ctx context.Context, course, topic int64) (ok bool, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM topics WHERE id = ? AND roadmap_id = ?)`, topic, course).Scan(&ok)
	return ok, err
}

// TopicRecall counts all card reviews of a topic, retired cards included and relearning steps not, as CardStats does.
func (s *Service) TopicRecall(ctx context.Context, topicID int64) (c CardStat, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(v.knew), 0) FROM card_reviews v
		JOIN flashcards f ON f.id = v.card_id WHERE f.topic_id = ? AND v.relearn = 0`, topicID).Scan(&c.Reviews, &c.Known)
	return c, err
}

// Courses lists the courses, newest activity first, then those without any by import date.
func (s *Service) Courses(ctx context.Context, masteryAt float64) ([]Course, error) {
	tree, _, _, err := s.List(ctx, Filter{Archived: true, MasteryAt: masteryAt})
	if err != nil {
		return nil, err
	}
	nodes := map[int64]*Node{}
	for _, n := range tree {
		nodes[n.ID] = n
	}
	rows, err := s.db.Reader().QueryContext(ctx, activity+`
		SELECT r.id, r.title, r.created_at,
		       (SELECT COUNT(*) FROM topics t JOIN lesson_versions v ON v.topic_id = t.id AND v.is_current = 1
		        WHERE t.roadmap_id = r.id AND t.state = 'active'),
		       COALESCE(l.at, '')
		FROM roadmaps r
		LEFT JOIN (SELECT t.roadmap_id, MAX(a.at) AS at FROM activity a JOIN topics t ON t.id = a.topic_id GROUP BY t.roadmap_id) l ON l.roadmap_id = r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Course
	for rows.Next() {
		n := &Node{Kind: "roadmap"}
		c := Course{}
		var created, last string
		if err := rows.Scan(&n.ID, &n.Title, &created, &c.WithLesson, &last); err != nil {
			return nil, err
		}
		c.Node = cmp.Or(nodes[n.ID], n) // List leaves out a roadmap without topics
		c.Created, c.Last = parseTime(created), parseTime(last)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Course) int {
		return cmp.Or(b.Last.Compare(a.Last), b.Created.Compare(a.Created), cmp.Compare(b.ID, a.ID))
	})
	return out, rows.Err()
}

// TopicStats returns the stats of a course's topics by topic id, archived ones too.
func (s *Service) TopicStats(ctx context.Context, roadmapID int64) (map[int64]*TopicStat, error) {
	rows, err := s.db.Reader().QueryContext(ctx, activity+`
		SELECT t.id, EXISTS (SELECT 1 FROM lesson_versions v WHERE v.topic_id = t.id AND v.is_current = 1),
		       (SELECT COUNT(*) FROM attempts a JOIN exercise_sets x ON x.id = a.set_id WHERE x.topic_id = t.id),
		       COALESCE(l.at, '')
		FROM topics t
		LEFT JOIN (SELECT topic_id, MAX(at) AS at FROM activity GROUP BY topic_id) l ON l.topic_id = t.id
		WHERE t.roadmap_id = ?`, roadmapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*TopicStat{}
	for rows.Next() {
		var id int64
		var last string
		st := &TopicStat{}
		if err := rows.Scan(&id, &st.Lesson, &st.Attempts, &last); err != nil {
			return nil, err
		}
		st.Last = parseTime(last)
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	ex, err := s.db.Reader().QueryContext(ctx, `
		SELECT t.id, f.rel_path, e.template_sha256
		FROM topics t JOIN exercise_sets x ON x.topic_id = t.id AND x.is_current = 1
		JOIN exercises e ON e.set_id = x.id JOIN files f ON f.id = e.answer_file_id
		WHERE t.roadmap_id = ?`, roadmapID)
	if err != nil {
		return nil, err
	}
	defer ex.Close()
	for ex.Next() {
		var id int64
		var x Exercise
		if err := ex.Scan(&id, &x.AnswerRel, &x.TemplateSHA); err != nil {
			return nil, err
		}
		if st := out[id]; st != nil {
			st.Answers = append(st.Answers, x)
		}
	}
	return out, ex.Err()
}
