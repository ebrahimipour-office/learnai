package jobs_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
)

func TestUsage(t *testing.T) {
	r, db := newRunner(t)
	ctx := context.Background()
	now := time.Now().UTC()
	ts := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02T15:04:05.000Z") }
	for k, c := range []struct {
		adapter, usage, finished string
	}{
		{"claude", `{"input_tokens":100,"output_tokens":20}`, ts(time.Hour)},
		{"claude", `{"input_tokens":5,"output_tokens":1}`, ts(24 * time.Hour)},
		{"claude", `{"input_tokens":999,"output_tokens":999}`, ts(40 * 24 * time.Hour)}, // too old
		{"codex", ``, ts(time.Hour)},         // no usage reported
		{"codex", `not json`, ts(time.Hour)}, // malformed ⇒ 0, no error
		{"claude", `{"input_tokens":7}`, ""}, // unfinished: not counted
	} {
		id := enqueue(t, r, "s"+string(rune('a'+k)))
		var usage, fin any
		if c.usage != "" {
			usage = c.usage
		}
		if c.finished != "" {
			fin = c.finished
		}
		if _, err := db.Writer().ExecContext(ctx, `UPDATE jobs SET status = CASE WHEN ? IS NULL THEN status ELSE 'succeeded' END,
			adapter = ?, usage = ?, finished_at = ? WHERE id = ?`, fin, c.adapter, usage, fin, id); err != nil {
			t.Fatal(err)
		}
	}

	got, err := jobs.UsageSince(ctx, db.Reader(), now.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := []jobs.UsageRow{{"lesson", "claude", 2, 105, 21}, {"lesson", "codex", 2, 0, 0}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for k := range want {
		if got[k] != want[k] {
			t.Errorf("row %d = %+v, want %+v", k, got[k], want[k])
		}
	}

	i, err := r.Get(ctx, 1)
	if err != nil || i.InputTokens != 100 || i.OutputTokens != 20 {
		t.Errorf("Get(1) tokens = %d/%d, %v; want 100/20", i.InputTokens, i.OutputTokens, err)
	}
	if i, err := r.Get(ctx, 5); err != nil || i.InputTokens != 0 || i.OutputTokens != 0 {
		t.Errorf("Get(5) malformed usage = %+v, %v", i, err)
	}
}

func TestTokensSince(t *testing.T) {
	r, db := newRunner(t)
	ctx := context.Background()
	day := jobs.DayStart(time.Now())
	for k, c := range []struct {
		usage    any
		finished time.Time
	}{
		{`{"input_tokens":100,"output_tokens":20}`, day.Add(time.Minute)},
		{`{"output_tokens":3}`, day},                                        // at the boundary: counted
		{`{"input_tokens":500,"output_tokens":500}`, day.Add(-time.Minute)}, // yesterday
		{`not json`, day.Add(time.Minute)},                                  // malformed ⇒ 0
		{nil, day.Add(time.Minute)},                                         // no usage ⇒ 0
	} {
		id := enqueue(t, r, "s"+string(rune('a'+k)))
		if _, err := db.Writer().ExecContext(ctx, `UPDATE jobs SET status = 'succeeded', usage = ?, finished_at = ? WHERE id = ?`,
			c.usage, c.finished.UTC().Format("2006-01-02T15:04:05.000Z"), id); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := jobs.TokensSince(ctx, db.Reader(), day); err != nil || n != 123 {
		t.Errorf("TokensSince = %d, %v; want 123", n, err)
	}
	if jobs.DailyBudget(db.Reader(), 0, time.Local) != nil {
		t.Error("DailyBudget(0) must be nil (off)")
	}
	if !jobs.DailyBudget(db.Reader(), 123, time.Local)(ctx) || jobs.DailyBudget(db.Reader(), 124, time.Local)(ctx) {
		t.Error("DailyBudget: want over at 123, not over at 124")
	}
}

func TestOverBudgetKeepsJobsQueued(t *testing.T) {
	r, db := newRunner(t)
	ctx := context.Background()
	var over atomic.Bool
	over.Store(true)
	r.OverBudget = func(context.Context) bool { return over.Load() }
	r.Register(domain.JobKindLesson, func(context.Context, jobs.Job) error { return nil })
	start(t, r)
	id := enqueue(t, r, "topic:1")
	time.Sleep(10 * r.Poll)
	if got := get(t, db, id); got.status != string(domain.JobStatusQueued) || got.started {
		t.Fatalf("over budget: job is %+v, want queued and not started", got)
	}
	if i, err := r.Get(ctx, id); err != nil || !i.OverBudget {
		t.Errorf("Get over budget = %+v, %v; want OverBudget", i, err)
	}
	over.Store(false)
	waitStatus(t, db, id, domain.JobStatusSucceeded)
	if i, err := r.Get(ctx, id); err != nil || i.OverBudget {
		t.Errorf("finished job OverBudget = %+v, %v", i, err)
	}
}

// FR-28: a queued job counts the user's own jobs before it in claim order; ServerFull only when nothing of
// their own holds it back.
func TestQueuePosition(t *testing.T) {
	r, db := newRunner(t) // not started: nothing is claimed
	r.Global = make(chan struct{}, 1)
	ctx := context.Background()
	batch, err := r.Enqueue(ctx, jobs.Job{Kind: domain.JobKindLesson, Scope: "topic:1", Params: []byte(`{"batch":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	first, second := enqueue(t, r, "topic:2"), enqueue(t, r, "topic:3")
	check := func(id int64, ahead int, full bool) {
		t.Helper()
		if i, err := r.Get(ctx, id); err != nil || i.Ahead != ahead || i.ServerFull != full {
			t.Errorf("job %d: ahead %d full %v (%v), want %d %v", id, i.Ahead, i.ServerFull, err, ahead, full)
		}
	}
	check(first, 0, false)
	r.Global <- struct{}{} // another user's job
	check(first, 0, true)
	check(batch, 2, false) // single jobs go before a batch
	if _, err := db.Writer().Exec(`UPDATE jobs SET status = 'running' WHERE id = ?`, first); err != nil {
		t.Fatal(err)
	}
	check(first, 0, false)
	if _, err := db.Writer().Exec(`UPDATE jobs SET not_before = '2999-01-01T00:00:00.000Z' WHERE id = ?`, second); err != nil {
		t.Fatal(err)
	}
	check(batch, 1, false) // the running one; a retry that is not due does not count
}
