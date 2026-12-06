package jobs

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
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
	AttemptItemID                     int64  // T18.4: params.attempt_item_id (a question about that report); 0 = none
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
	CASE WHEN json_valid(params) THEN COALESCE(json_extract(params, '$.attempt_item_id'), 0) ELSE 0 END FROM jobs `

// tokensIn/tokensOut read tokens from jobs.usage (ai.Usage JSON); NULL or malformed ⇒ 0.
const (
	tokensIn  = `CASE WHEN json_valid(usage) THEN COALESCE(json_extract(usage, '$.input_tokens'), 0) ELSE 0 END`
	tokensOut = `CASE WHEN json_valid(usage) THEN COALESCE(json_extract(usage, '$.output_tokens'), 0) ELSE 0 END`
)

func (r *Runner) scanInfo(ctx context.Context, where string, args ...any) (*Info, error) {
	var i Info
	// T13.10: the read pool, so job card polls never queue behind the writer.
	err := r.db.Reader().QueryRowContext(ctx, infoCols+where, args...).Scan(&i.ID, &i.TopicID, &i.Kind, &i.Status,
		&i.Phase, &i.Done, &i.Total, &i.ErrorCode, &i.ErrorMessage, &i.CancelRequested, &i.EnqueuedAt, &i.StartedAt, &i.FinishedAt,
		&i.AutoAttempt, &i.NotBefore, &i.InputTokens, &i.OutputTokens, &i.AttemptItemID)
	i.AutoMax = r.AutoRetry
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err == nil && i.Status == string(domain.JobStatusQueued) && r.OverBudget != nil {
		i.OverBudget = r.OverBudget(ctx)
	}
	if err == nil && i.Status == string(domain.JobStatusRunning) {
		r.mu.Lock()
		if f, ok := r.finals[i.ID]; ok { // CR-38: the result is known but could not be written
			i.Status, i.ErrorCode, i.ErrorMessage, i.FinishedAt = f.Status, f.ErrorCode, f.ErrorMessage, f.FinishedAt
		}
		r.mu.Unlock()
	}
	return &i, err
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

// AvgTokens is the mean input+output tokens of the last 10 succeeded kind jobs that reported usage;
// ok is false when none did (T17.3 batch estimate).
func AvgTokens(ctx context.Context, db *sql.DB, kind domain.JobKind) (avg int64, ok bool, err error) {
	var a sql.NullFloat64
	err = db.QueryRowContext(ctx, `SELECT AVG(n) FROM (SELECT `+tokensIn+` + `+tokensOut+` AS n FROM jobs
		WHERE kind = ? AND status = 'succeeded' AND `+tokensIn+` + `+tokensOut+` > 0 ORDER BY id DESC LIMIT 10)`, string(kind)).Scan(&a)
	return int64(a.Float64 + 0.5), a.Valid, err
}

// DayStart is local midnight of t: the daily token budget resets then (T17.2).
func DayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// DailyBudget returns a Runner.OverBudget that reports today's usage at or over limit; limit <= 0 ⇒ nil (off).
func DailyBudget(db *sql.DB, limit int64) func(context.Context) bool {
	if limit <= 0 {
		return nil
	}
	return func(ctx context.Context) bool {
		n, err := TokensSince(ctx, db, DayStart(time.Now()))
		if err != nil {
			slog.Error("Summing today's token usage failed", "error", err)
			return false // a failed check must not stop every job
		}
		return n >= limit
	}
}
