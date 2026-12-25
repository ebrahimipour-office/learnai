package jobs

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"learninghub/internal/domain"
)

// Info is a job as the UI shows it (job card, TDD §7.5).
type Info struct {
	ID, TopicID                       int64
	Kind, Status, Phase               string
	Done, Total                       int
	ErrorCode, ErrorMessage           string
	CancelRequested                   bool
	EnqueuedAt, StartedAt, FinishedAt string
	AutoAttempt, AutoMax              int    // T10.8: automatic retry n of AutoMax; 0 = started by the user
	NotBefore                         string // a queued automatic retry waits until then
	InputTokens, OutputTokens         int64  // T10.19: from jobs.usage; both 0 = the tool reported nothing
	OverBudget                        bool   // T17.2: queued while today's token budget is spent
	Ahead                             int    // FR-28: the user's own running jobs and queued ones that start before this queued job
	ServerFull                        bool   // FR-28: only the server-wide job limit holds this queued job back
	AttemptItemID                     int64  // T18.4: params.attempt_item_id (a question about that report); 0 = none
	Subject                           string // T22.21: topic title, else roadmap title, else import file name; "" = gone
	DraftID                           string // T22.21: the import draft of a draft job, "" once the draft is gone
}

// SubjectURL is the page of the job's topic or import draft; "" when it has none.
func (i *Info) SubjectURL() string {
	switch {
	case i.Subject == "":
		return ""
	case i.TopicID > 0:
		return "/topics/" + strconv.FormatInt(i.TopicID, 10)
	case i.DraftID != "":
		return "/roadmaps/drafts/" + i.DraftID
	}
	return ""
}

// Waiting is how long a queued automatic retry still waits, rounded to seconds; 0 if it may run now.
func (i *Info) Waiting() time.Duration {
	t, err := time.Parse(time.RFC3339Nano, i.NotBefore)
	if err != nil || i.Status != string(domain.JobStatusQueued) {
		return 0
	}
	return max(time.Until(t).Round(time.Second), 0)
}

// Active reports a queued or running job: polling continues and the scope's buttons stay disabled.
func (i *Info) Active() bool {
	return i.Status == string(domain.JobStatusQueued) || i.Status == string(domain.JobStatusRunning)
}

// cardTTL is how long a finished, non-failed job's card stays on its panel.
const cardTTL = 10 * time.Minute

// ShowCard reports whether the panel shows this job's card: active or failed jobs
// always, others only shortly after they finish (so a just-finished one is seen).
func (i *Info) ShowCard() bool {
	if i.Active() || i.Status == string(domain.JobStatusFailed) {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, i.FinishedAt)
	return err == nil && time.Since(t) < cardTTL
}

// Duration is the run time so far (or in total once finished), rounded to seconds; 0 if not started.
func (i *Info) Duration() time.Duration {
	start, err := time.Parse(time.RFC3339Nano, i.StartedAt)
	if err != nil {
		return 0
	}
	end := time.Now()
	if t, err := time.Parse(time.RFC3339Nano, i.FinishedAt); err == nil {
		end = t
	}
	return end.Sub(start).Round(time.Second)
}

const infoCols = `SELECT id, COALESCE(topic_id, 0), kind, status, COALESCE(phase, ''), progress_done, progress_total,
	COALESCE(error_code, ''), COALESCE(error_message, ''), cancel_requested, enqueued_at,
	COALESCE(started_at, ''), COALESCE(finished_at, ''), auto_attempt, COALESCE(not_before, ''),
	` + tokensIn + `, ` + tokensOut + `,
	CASE WHEN status = 'queued' THEN (SELECT COUNT(*) FROM jobs o WHERE o.status = 'running' OR (o.status = 'queued'
		AND (o.not_before IS NULL OR o.not_before <= ` + nowSQL + `)
		AND (json_extract(o.params, '$.batch') IS NOT NULL, o.id) < (json_extract(jobs.params, '$.batch') IS NOT NULL, jobs.id))) ELSE 0 END,
	CASE WHEN json_valid(params) THEN COALESCE(json_extract(params, '$.attempt_item_id'), 0) ELSE 0 END,
	COALESCE((SELECT title FROM topics WHERE id = jobs.topic_id), (SELECT title FROM roadmaps WHERE id = jobs.roadmap_id),
		(SELECT source_name FROM import_drafts WHERE id = substr(jobs.scope_key, 7) AND jobs.scope_key LIKE 'draft:%'), ''),
	COALESCE((SELECT id FROM import_drafts WHERE id = substr(jobs.scope_key, 7) AND jobs.scope_key LIKE 'draft:%'), '') FROM jobs `

// tokensIn/tokensOut read tokens from jobs.usage (ai.Usage JSON); NULL or malformed ⇒ 0.
const (
	tokensIn  = `CASE WHEN json_valid(usage) THEN COALESCE(json_extract(usage, '$.input_tokens'), 0) ELSE 0 END`
	tokensOut = `CASE WHEN json_valid(usage) THEN COALESCE(json_extract(usage, '$.output_tokens'), 0) ELSE 0 END`
)

type rowScanner interface{ Scan(...any) error }

func (r *Runner) scanRow(ctx context.Context, row rowScanner) (*Info, error) {
	var i Info
	err := row.Scan(&i.ID, &i.TopicID, &i.Kind, &i.Status,
		&i.Phase, &i.Done, &i.Total, &i.ErrorCode, &i.ErrorMessage, &i.CancelRequested, &i.EnqueuedAt, &i.StartedAt, &i.FinishedAt,
		&i.AutoAttempt, &i.NotBefore, &i.InputTokens, &i.OutputTokens, &i.Ahead, &i.AttemptItemID, &i.Subject, &i.DraftID)
	i.AutoMax = r.AutoRetry
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err == nil && i.Status == string(domain.JobStatusQueued) && r.OverBudget != nil {
		i.OverBudget = r.OverBudget(ctx)
	}
	i.ServerFull = i.Status == string(domain.JobStatusQueued) && i.Waiting() == 0 && i.Ahead < r.max && r.Global != nil && len(r.Global) == cap(r.Global)
	if err == nil && i.Status == string(domain.JobStatusRunning) {
		r.mu.Lock()
		if f, ok := r.finals[i.ID]; ok { // CR-38: the result is known but could not be written
			i.Status, i.ErrorCode, i.ErrorMessage, i.FinishedAt = f.Status, f.ErrorCode, f.ErrorMessage, f.FinishedAt
		}
		r.mu.Unlock()
	}
	return &i, err
}

func (r *Runner) scanInfo(ctx context.Context, where string, args ...any) (*Info, error) {
	// T13.10: the read pool, so job card polls never queue behind the writer.
	return r.scanRow(ctx, r.db.Reader().QueryRowContext(ctx, infoCols+where, args...))
}

// Get returns job id or domain.ErrNotFound.
func (r *Runner) Get(ctx context.Context, id int64) (*Info, error) {
	return r.scanInfo(ctx, `WHERE id = ?`, id)
}

// Latest returns the newest job of kind ("" = any kind) in scope, or nil if it never had one.
func (r *Runner) Latest(ctx context.Context, scope string, kind domain.JobKind) (*Info, error) {
	i, err := r.scanInfo(ctx, `WHERE scope_key = ? AND (? = '' OR kind = ?) ORDER BY id DESC LIMIT 1`, scope, kind, kind)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return i, err
}

// UsageRow is the token total of one job kind and AI tool (settings page, T10.19).
type UsageRow struct {
	Kind, Adapter             string
	Jobs                      int
	InputTokens, OutputTokens int64 // both 0 = no job of the group reported usage
}

// UsageSince sums token usage of jobs finished at or after since, by kind and tool.
func UsageSince(ctx context.Context, db *sql.DB, since time.Time) ([]UsageRow, error) {
	rows, err := db.QueryContext(ctx, `SELECT kind, COALESCE(adapter, '') AS a, COUNT(*), SUM(`+tokensIn+`), SUM(`+tokensOut+`)
		FROM jobs WHERE finished_at >= ? GROUP BY kind, a ORDER BY kind, a`, since.UTC().Format("2006-01-02T15:04:05.000Z"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var u UsageRow
		if err := rows.Scan(&u.Kind, &u.Adapter, &u.Jobs, &u.InputTokens, &u.OutputTokens); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// TokensSince sums input and output tokens of jobs finished at or after since; missing usage counts 0 (T17.2).
func TokensSince(ctx context.Context, db *sql.DB, since time.Time) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, `SELECT COALESCE(SUM(`+tokensIn+` + `+tokensOut+`), 0) FROM jobs WHERE finished_at >= ?`,
		since.UTC().Format(sqlTime)).Scan(&n)
	return n, err
}

// Load is one user's job numbers for the admin page (FR-44, FR-48).
type Load struct {
	Recent, Running, Queued int   // Recent: enqueued in the last 7 days
	Tokens                  int64 // input and output, last 30 days
}

func LoadOf(ctx context.Context, db *sql.DB, now time.Time) (l Load, err error) {
	err = db.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN enqueued_at >= ? THEN 1 END), COUNT(CASE status WHEN 'running' THEN 1 END),
		COUNT(CASE status WHEN 'queued' THEN 1 END) FROM jobs`, now.AddDate(0, 0, -7).UTC().Format(sqlTime)).Scan(&l.Recent, &l.Running, &l.Queued)
	if err == nil {
		l.Tokens, err = TokensSince(ctx, db, now.AddDate(0, 0, -30))
	}
	return l, err
}

// AvgTokens is the mean input+output tokens of the last 10 succeeded kind jobs that reported usage;
// ok is false when none did (T17.3 batch estimate).
func AvgTokens(ctx context.Context, db *sql.DB, kind domain.JobKind) (avg int64, ok bool, err error) {
	var a sql.NullFloat64
	err = db.QueryRowContext(ctx, `SELECT AVG(n) FROM (SELECT `+tokensIn+` + `+tokensOut+` AS n FROM jobs
		WHERE kind = ? AND status = 'succeeded' AND `+tokensIn+` + `+tokensOut+` > 0 ORDER BY id DESC LIMIT 10)`, string(kind)).Scan(&a)
	return int64(a.Float64 + 0.5), a.Valid, err
}

// DayStart is midnight of t in t's zone: the daily token budget resets then (T17.2).
func DayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// DailyBudget returns a Runner.OverBudget that reports today's usage, in loc, at or over limit; limit <= 0 ⇒ nil (off).
func DailyBudget(db *sql.DB, limit int64, loc *time.Location) func(context.Context) bool {
	if limit <= 0 {
		return nil
	}
	return func(ctx context.Context) bool {
		n, err := TokensSince(ctx, db, DayStart(time.Now().In(loc)))
		if err != nil {
			slog.Error("Summing today's token usage failed", "error", err)
			return false // a failed check must not stop every job
		}
		return n >= limit
	}
}

// PageSize is how many jobs /jobs shows per page (T20.6).
const PageSize = 50

// Filter narrows List; zero fields match everything.
type Filter struct {
	Status, Kind string
	TopicID      int64
	Page         int // 0-based
}

// List returns one page of jobs, newest first, and whether a further page exists.
func (r *Runner) List(ctx context.Context, f Filter) ([]*Info, bool, error) {
	rows, err := r.db.Reader().QueryContext(ctx, infoCols+`WHERE (? = '' OR status = ?) AND (? = '' OR kind = ?) AND (? = 0 OR topic_id = ?)
		ORDER BY id DESC LIMIT ? OFFSET ?`, f.Status, f.Status, f.Kind, f.Kind, f.TopicID, f.TopicID, PageSize+1, max(f.Page, 0)*PageSize)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []*Info
	for rows.Next() {
		i, err := r.scanRow(ctx, rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > PageSize
	return out[:min(len(out), PageSize)], more, nil
}

// Step is one job_steps checkpoint.
type Step struct{ Key, Status, ErrorCode, ErrorMessage string }

// Detail is a job with everything /jobs/{id} shows (T20.6). LogDir is a path to copy; it is never served.
type Detail struct {
	*Info
	Params, Adapter, Model, Skill, SkillVersion, LogDir string
	RetryOf                                             int64
	RetriedBy                                           []int64
	Steps                                               []Step
}

// GetDetail returns job id with its steps and retry chain, or domain.ErrNotFound.
func (r *Runner) GetDetail(ctx context.Context, id int64) (*Detail, error) {
	i, err := r.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &Detail{Info: i}
	db := r.db.Reader()
	if err := db.QueryRowContext(ctx, `SELECT params, COALESCE(adapter, ''), COALESCE(model, ''), COALESCE(skill, ''),
		COALESCE(skill_version, ''), COALESCE(log_dir, ''), COALESCE(retry_of, 0) FROM jobs WHERE id = ?`, id).
		Scan(&d.Params, &d.Adapter, &d.Model, &d.Skill, &d.SkillVersion, &d.LogDir, &d.RetryOf); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT step_key, status, COALESCE(error_code, ''), COALESCE(error_message, '')
		FROM job_steps WHERE job_id = ? ORDER BY step_key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Step
		if err := rows.Scan(&s.Key, &s.Status, &s.ErrorCode, &s.ErrorMessage); err != nil {
			return nil, err
		}
		d.Steps = append(d.Steps, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rb, err := db.QueryContext(ctx, `SELECT id FROM jobs WHERE retry_of = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rb.Close()
	for rb.Next() {
		var n int64
		if err := rb.Scan(&n); err != nil {
			return nil, err
		}
		d.RetriedBy = append(d.RetriedBy, n)
	}
	return d, rb.Err()
}
