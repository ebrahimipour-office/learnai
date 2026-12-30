// Package library copies a course from one user's folder to another's through a shared store (F-42, T26.4):
// Collect reads it, Store keeps it, Add imports it. Only the outline, the topic selection, the current lessons
// and the current exercise sets with empty answer files are ever copied; nothing the publisher wrote or scored is.
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/roadmap"
	"learninghub/internal/services/exercises"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/store"
)

var (
	// ErrStale: the topics cannot be found in the outline again, because the parser changed since the course was
	// imported (Collect: re-import it) or shared (Add: share it again).
	ErrStale = errors.New("course topics do not match its outline")
	// ErrDamaged: a shared course that fails its checks.
	ErrDamaged = errors.New("shared course is damaged")
)

// Content is everything that is copied. It is stored as JSON, so every text must be valid UTF-8.
type Content struct {
	Outline  string       `json:"outline"`
	Rule     roadmap.Rule `json:"rule"`
	Excluded []string     `json:"excluded,omitempty"` // stable keys of topics that are not part of the course
	Topics   []Topic      `json:"topics"`             // all others, in outline order
}

type Topic struct {
	ID     int64   `json:"-"` // in the publisher's database, for the preview; set by Collect
	Key    string  `json:"key"`
	Title  string  `json:"title"`
	Lesson *Lesson `json:"lesson,omitempty"`
	Set    *Set    `json:"set,omitempty"`
}

type Lesson struct {
	Markdown string            `json:"markdown"`
	Keywords []lessons.Keyword `json:"keywords"`
}

// Set holds the files of an exercise set; Answers are the empty templates in manifest order.
type Set struct {
	Exercises string   `json:"exercises"`
	Manifest  string   `json:"manifest"`
	Rubric    string   `json:"rubric"`
	Answers   []string `json:"answers"`
}

// Gaps is what the publisher should know before sharing; each entry is a title.
type Gaps struct {
	NoLesson  []string // topics without a lesson
	LeftOut   []string // topics whose exercise set cannot be copied
	Broken    []string // copied exercises that the publisher marked as broken
	Suggested []string // topics added from suggestions: not in the outline, so not copied
}

// load checks the set of topic t and returns it in the form exercises.Record takes.
func (t *Topic) load() (*exercises.Set, error) {
	answers := make([][]byte, len(t.Set.Answers))
	for i, a := range t.Set.Answers {
		answers[i] = []byte(a)
	}
	for _, s := range append([]string{t.Set.Exercises, t.Set.Manifest, t.Set.Rubric}, t.Set.Answers...) {
		if !utf8.ValidString(s) {
			return nil, errors.New("exercise set is not valid UTF-8")
		}
	}
	set, err := exercises.Load([]byte(t.Set.Exercises), []byte(t.Set.Manifest), []byte(t.Set.Rubric), answers)
	if err != nil {
		return nil, err
	}
	// A renamed topic keeps its older sets under the old key; hub rebuild could not match them in a copy.
	if k := set.Manifest.Topic.StableKey; k != t.Key {
		return nil, fmt.Errorf("exercise set belongs to topic %s, not %s", k, t.Key)
	}
	return set, nil
}

// check validates c and returns the parsed exercise sets by topic key, and the bytes an import writes.
func (c *Content) check() (sets map[string]*exercises.Set, size int64, err error) {
	if !utf8.ValidString(c.Outline) || len(c.Topics) == 0 {
		return nil, 0, fmt.Errorf("%w: bad outline or no topics", ErrDamaged)
	}
	sets, seen := map[string]*exercises.Set{}, map[string]bool{}
	size = 2 * int64(len(c.Outline)) // the revision file, and its parts as source.md
	for i := range c.Topics {
		t := &c.Topics[i]
		if seen[t.Key] {
			return nil, 0, fmt.Errorf("%w: topic %s twice", ErrDamaged, t.Key)
		}
		seen[t.Key] = true
		if t.Lesson != nil {
			if !utf8.ValidString(t.Lesson.Markdown) || strings.TrimSpace(t.Lesson.Markdown) == "" {
				return nil, 0, fmt.Errorf("%w: lesson of %q", ErrDamaged, t.Title)
			}
			size += int64(len(t.Lesson.Markdown))
		}
		if t.Set != nil {
			set, err := t.load()
			if err != nil {
				return nil, 0, fmt.Errorf("%w: exercises of %q: %v", ErrDamaged, t.Title, err)
			}
			sets[t.Key] = set
			for _, f := range set.Files("") {
				size += int64(len(f.Data))
			}
		}
	}
	return sets, size, nil
}

type row struct {
	id               int64
	title, dir       string
	lesson, keywords string // rel path of the current lesson; "" = none
	exercises        string // rel paths of the current set; "" = none
	manifest, rubric string
	setID            int64
}

// Collect reads the course roadmapID of one user. The result holds none of the user's own data.
func Collect(ctx context.Context, db *store.DB, root *fsx.Root, roadmapID int64) (*Content, *Gaps, error) {
	var rel, rule string
	err := db.Reader().QueryRowContext(ctx, `SELECT v.rel_path, r.select_rule FROM roadmaps r JOIN roadmap_revisions v ON v.roadmap_id = r.id
		WHERE r.id = ? ORDER BY v.rev_no DESC LIMIT 1`, roadmapID).Scan(&rel, &rule)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("%w: roadmap %d", domain.ErrNotFound, roadmapID)
	}
	if err != nil {
		return nil, nil, err
	}
	outline, err := root.ReadFile(rel)
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	c, gaps := &Content{Outline: string(outline)}, &Gaps{}
	if err := json.Unmarshal([]byte(rule), &c.Rule); err != nil {
		return nil, nil, fmt.Errorf("decoding roadmap rule: %w", err)
	}
	sel, err := (&roadmaps.Draft{Content: outline}).Preview(roadmaps.Choice{Rule: c.Rule})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrStale, err)
	}
	rows, err := activeTopics(ctx, db, roadmapID, gaps)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range sel.Topics {
		r, ok := rows[t.StableKey]
		key := t.StableKey
		if !ok && t.LegacyKey != "" {
			r, ok = rows[t.LegacyKey]
			key = t.LegacyKey
		}
		if !ok { // unticked in the preview or archived by hand
			c.Excluded = append(c.Excluded, t.StableKey)
			continue
		}
		delete(rows, key)
		out := Topic{ID: r.id, Key: t.StableKey, Title: r.title}
		if out.Lesson, err = r.readLesson(root); err != nil {
			return nil, nil, err
		}
		if out.Lesson == nil {
			gaps.NoLesson = append(gaps.NoLesson, r.title)
		}
		if r.setID != 0 {
			var broken []string
			if out.Set, broken, err = r.readSet(ctx, db, root); err != nil {
				return nil, nil, err
			}
			if out.Set != nil {
				if _, err := out.load(); err != nil {
					out.Set = nil
				}
			}
			if out.Set == nil {
				gaps.LeftOut = append(gaps.LeftOut, r.title)
			} else {
				gaps.Broken = append(gaps.Broken, broken...)
			}
		}
		c.Topics = append(c.Topics, out)
	}
	if len(rows) > 0 {
		return nil, nil, fmt.Errorf("%w: %d topics not found", ErrStale, len(rows))
	}
	if _, _, err := c.check(); err != nil {
		return nil, nil, err
	}
	return c, gaps, nil
}

// activeTopics reads the outline's active topics by stable key and lists the suggested ones in gaps.
func activeTopics(ctx context.Context, db *store.DB, roadmapID int64, gaps *Gaps) (map[string]row, error) {
	q, err := db.Reader().QueryContext(ctx, `SELECT t.id, t.stable_key, t.title, t.dir_name, t.origin, COALESCE(lf.rel_path, ''), COALESCE(v.keywords, '[]'),
		COALESCE(s.id, 0), COALESCE(ef.rel_path, ''), COALESCE(mf.rel_path, ''), COALESCE(rf.rel_path, '')
		FROM topics t LEFT JOIN lesson_versions v ON v.topic_id = t.id AND v.is_current = 1 LEFT JOIN files lf ON lf.id = v.file_id
		LEFT JOIN exercise_sets s ON s.topic_id = t.id AND s.is_current = 1 LEFT JOIN files ef ON ef.id = s.exercises_file
		LEFT JOIN files mf ON mf.id = s.manifest_file LEFT JOIN files rf ON rf.id = s.rubric_file
		WHERE t.roadmap_id = ? AND t.state = 'active' ORDER BY t.ord`, roadmapID)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	rows := map[string]row{}
	for q.Next() {
		var r row
		var key, origin string
		if err := q.Scan(&r.id, &key, &r.title, &r.dir, &origin, &r.lesson, &r.keywords, &r.setID, &r.exercises, &r.manifest, &r.rubric); err != nil {
			return nil, err
		}
		if origin == "suggested" {
			gaps.Suggested = append(gaps.Suggested, r.title)
			continue
		}
		rows[key] = r
	}
	return rows, q.Err()
}

// readLesson returns nil when the topic has no lesson or its file is gone, empty or not text.
func (r *row) readLesson(root *fsx.Root) (*Lesson, error) {
	if r.lesson == "" {
		return nil, nil
	}
	md, err := root.ReadFile(r.lesson)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading %s: %w", r.lesson, err)
	}
	if !utf8.Valid(md) || strings.TrimSpace(string(md)) == "" {
		return nil, nil
	}
	l := &Lesson{Markdown: string(md)}
	if err := json.Unmarshal([]byte(r.keywords), &l.Keywords); err != nil || l.Keywords == nil {
		l.Keywords = []lessons.Keyword{}
	}
	return l, nil
}

// readSet returns nil when a file of the set is gone or an empty answer file cannot be found.
func (r *row) readSet(ctx context.Context, db *store.DB, root *fsx.Root) (set *Set, broken []string, err error) {
	set = &Set{}
	for _, f := range []struct {
		rel string
		to  *string
	}{{r.exercises, &set.Exercises}, {r.manifest, &set.Manifest}, {r.rubric, &set.Rubric}} {
		b, err := root.ReadFile(f.rel)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading %s: %w", f.rel, err)
		}
		*f.to = string(b)
	}
	q, err := db.Reader().QueryContext(ctx, `SELECT x.title, x.template_sha256, f.rel_path, g.exercise_id IS NOT NULL FROM exercises x
		JOIN files f ON f.id = x.answer_file_id LEFT JOIN exercise_flags g ON g.exercise_id = x.id WHERE x.set_id = ? ORDER BY x.ord`, r.setID)
	if err != nil {
		return nil, nil, err
	}
	defer q.Close()
	for q.Next() {
		var title, sha, rel string
		var flagged bool
		if err := q.Scan(&title, &sha, &rel, &flagged); err != nil {
			return nil, nil, err
		}
		b, err := template(root, rel, sha)
		if b == nil || err != nil {
			return nil, nil, err
		}
		set.Answers = append(set.Answers, string(b))
		if flagged {
			broken = append(broken, r.title+": "+title)
		}
	}
	return set, broken, q.Err()
}

// template finds the empty answer file with hash sha: rel itself while it is untouched, or the first version the
// browser editor moved to history/. Anything else may hold the user's answer and is never returned.
func template(root *fsx.Root, rel, sha string) ([]byte, error) {
	ext := path.Ext(rel)
	first := path.Join(path.Dir(rel), "history", strings.TrimSuffix(path.Base(rel), ext)+".0001"+ext)
	for _, p := range []string{rel, first} {
		b, err := root.ReadFile(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("reading %s: %w", p, err)
		}
		if err == nil && fsx.HashBytes(b) == sha {
			return b, nil
		}
	}
	return nil, nil
}

// Add imports c as a new course titled title, completely or not at all, without a job or an AI call.
// admit, if any, is the disk quota gate and gets the full size before anything is written.
func Add(ctx context.Context, drafts *roadmaps.Service, admit func(extra int64) error, title string, c *Content) (roadmapID int64, err error) {
	sets, size, err := c.check()
	if err != nil {
		return 0, err
	}
	if admit != nil {
		if err := admit(size); err != nil {
			return 0, err
		}
	}
	slug, _ := roadmaps.TopicDir(1, title) // the file name becomes the folder roadmaps/<slug>
	id, err := drafts.CreateDraft(ctx, slug+".md", []byte(c.Outline))
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = drafts.Discard(context.WithoutCancel(ctx), id) // else it expires by itself
		}
	}()
	d, err := drafts.Draft(ctx, id)
	if err != nil {
		return 0, err
	}
	if err := drafts.SetChoice(ctx, d, roadmaps.Choice{Rule: c.Rule, Excluded: c.Excluded}); err != nil {
		if errors.Is(err, roadmaps.ErrInvalidSource) {
			err = fmt.Errorf("%w: %v", ErrStale, err)
		}
		return 0, err
	}
	if err := drafts.SetTitle(ctx, d, title); err != nil {
		return 0, err
	}
	roadmapID, _, err = drafts.ConfirmFilled(ctx, id, nil, func(ctx context.Context, tx *sql.Tx, roadmapID int64, write func([]roadmaps.NewFile) error) error {
		return c.fill(ctx, tx, roadmapID, sets, write)
	})
	if errors.Is(err, roadmaps.ErrNothingSelected) {
		err = fmt.Errorf("%w: %v", ErrStale, err)
	}
	return roadmapID, err
}

// fill writes and records the lessons and sets of the topics Confirm has just created.
func (c *Content) fill(ctx context.Context, tx *sql.Tx, roadmapID int64, sets map[string]*exercises.Set, write func([]roadmaps.NewFile) error) error {
	type target struct {
		id  int64
		dir string
	}
	topics := map[string]target{}
	q, err := tx.QueryContext(ctx, `SELECT id, stable_key, dir_name FROM topics WHERE roadmap_id = ?`, roadmapID)
	if err != nil {
		return err
	}
	defer q.Close()
	for q.Next() {
		var key string
		var t target
		if err := q.Scan(&t.id, &key, &t.dir); err != nil {
			return err
		}
		topics[key] = t
	}
	if err := errors.Join(q.Err(), q.Close()); err != nil {
		return err
	}
	if len(topics) != len(c.Topics) {
		return fmt.Errorf("%w: %d topics, the shared course has %d", ErrStale, len(topics), len(c.Topics))
	}
	var files []roadmaps.NewFile
	for _, t := range c.Topics {
		to, ok := topics[t.Key]
		if !ok {
			return fmt.Errorf("%w: %q not found", ErrStale, t.Title)
		}
		if t.Lesson != nil {
			files = append(files, roadmaps.NewFile{Rel: lessons.FileRel(to.dir), Data: []byte(t.Lesson.Markdown)})
		}
		if set := sets[t.Key]; set != nil {
			for _, f := range set.Files(to.dir) {
				files = append(files, roadmaps.NewFile{Rel: f.Rel, Data: f.Data})
			}
		}
	}
	if err := write(files); err != nil {
		return err
	}
	for _, t := range c.Topics {
		to := topics[t.Key]
		if t.Lesson != nil {
			md := []byte(t.Lesson.Markdown)
			kw := append([]lessons.Keyword{}, t.Lesson.Keywords...)
			if _, err := lessons.Record(ctx, tx, lessons.Version{TopicID: to.id, Dir: to.dir, MD: md, Keywords: kw}); err != nil {
				return fmt.Errorf("recording lesson of %q: %w", t.Title, err)
			}
		}
		if set := sets[t.Key]; set != nil {
			if _, err := exercises.Record(ctx, tx, to.id, to.dir, sql.NullInt64{}, set); err != nil {
				return fmt.Errorf("recording exercises of %q: %w", t.Title, err)
			}
		}
	}
	return nil
}
