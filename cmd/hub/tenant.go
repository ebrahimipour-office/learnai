package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/ai"
	"learninghub/internal/ai/anthropicapi"
	"learninghub/internal/ai/procgroup"
	"learninghub/internal/config"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/jobs"
	"learninghub/internal/services/drills"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/exercises"
	"learninghub/internal/services/flashcards"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/library"
	"learninghub/internal/services/maintenance"
	"learninghub/internal/services/projects"
	"learninghub/internal/services/qa"
	"learninghub/internal/services/recall"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/services/topics"
	"learninghub/internal/store"
	"learninghub/skills"
)

// tenant is one complete app instance over one data folder: its own files, database, job runner and
// handler (T23.3). Local mode has exactly one, over base_dir; server mode one per user.
type tenant struct {
	db       *store.DB
	root     *fsx.Root
	runner   *jobs.Runner
	h        *httpserver.Handler
	last     atomic.Int64 // unix nanos of the last request
	inflight atomic.Int64 // requests using the tenant; the idle sweep leaves it open while > 0 (CR-99)
	cancel   context.CancelFunc
	bg       sync.WaitGroup
	closeOne sync.Once
}

// upgradeSkills brings every outdated skill to the version of this program; the old file stays as .bak.md. A
// failure is only logged: the old skill still works.
func upgradeSkills(root *fsx.Root) {
	ups, err := skills.Outdated(root)
	if err != nil {
		slog.Error("Failed to check for outdated skills", "dir", root.BaseDir(), "error", err)
		return
	}
	for _, u := range ups {
		if err := skills.Upgrade(root, u.Name); err != nil {
			slog.Error("Failed to upgrade a skill", "dir", root.BaseDir(), "skill", u.Name, "error", err)
			continue
		}
		slog.Info("Upgraded a skill", "dir", root.BaseDir(), "skill", u.Name, "from", u.Installed, "to", u.Embedded)
	}
}

// openTenant wires everything under cfg.BaseDir. run=false builds the handler only (the signed-out guest
// instance, which renders the login pages and never runs a job). uid > 0 (server mode) gives the tenant
// the user's own AI key. lib holds the courses users share; nil = none (local mode, guest).
func openTenant(ctx context.Context, cfg config.Config, sm *httpserver.SecurityManager, run bool, uid int64, lib *library.Store) (*tenant, error) {
	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		return nil, err
	}
	t := &tenant{root: root}
	fail := func(err error) (*tenant, error) { t.close(); return nil, err }
	if err := root.MkdirAll(".app", 0o755); err != nil {
		return fail(err)
	}
	if n := procgroup.Sweep(filepath.Join(cfg.BaseDir, ".app", "work")); n > 0 {
		slog.Warn("Killed processes left by a previous run", "count", n, "dir", cfg.BaseDir)
	}
	dbPath := dbFile(cfg)
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		slog.Info("creating NEW database (no app.db found here)", "path", dbPath)
	}
	if t.db, err = store.Open(dbPath); err != nil {
		slog.Error("Failed to initialize database", "path", dbPath, "error", err)
		return fail(err)
	}
	db := t.db
	slog.Info("Database initialized successfully", "path", dbPath)

	drafts := roadmaps.NewService(db, root)
	drafts.DraftTTL, drafts.TreeCap, drafts.MaxBytes = cfg.DraftTTL, cfg.Limits.MaxTreeTopics, int(cfg.Limits.MaxRoadmapBytes)
	if n, err := skills.Install(root); err != nil {
		slog.Error("Failed to install default skills", "error", err)
		return fail(err)
	} else if n > 0 {
		slog.Info("Installed default AGENTS.md, profile and skills", "files", n)
	}
	if cfg.Mode == "server" { // users have no upgrade button and cannot reach these files (T27.4)
		upgradeSkills(root)
	}
	adapter := newAdapter(cfg, root, httpserver.SavedAdapter(ctx, db, cfg.Adapter.Kind))
	httpserver.ApplyModels(adapter, httpserver.SavedModels(ctx, db))
	server := cfg.Mode == "server"
	var sw *ai.Switch = adapter
	if server {
		sw = nil // no tool selector
	}
	runner := jobs.New(db, cfg.Jobs.MaxConcurrent)
	t.runner = runner
	if uid > 0 {
		runner.Log = slog.With("user", uid)
	}
	runner.Files = root
	var admit func(int64) error
	var storage func() (int64, int64)
	if uid > 0 {
		runner.Global = globalSlots(cfg.Server.MaxConcurrentJobs)
		q := &quota{dir: cfg.BaseDir, limit: func() int64 { return sm.Accounts.Quota(uid, cfg.Server.DiskQuotaMB) << 20 }}
		admit, storage = q.admit, q.usage
		job := func() error { return admit(0) }
		runner.Admit, drafts.Admit = job, job
	}
	runner.AutoRetry, runner.RetryDelay = cfg.Jobs.AutoRetry, cfg.Jobs.RetryDelay
	runner.OverBudget = jobs.DailyBudget(db.Reader(), cfg.Jobs.DailyTokenBudget, time.Local)
	var keys httpserver.KeyStore
	if uid > 0 {
		api, _ := adapter.Get(anthropicapi.Name).(*anthropicapi.Adapter)
		kr := newKeyring(sm, uid, api, runner)
		keys = kr
		runner.OverBudget = func(ctx context.Context) bool {
			if kr.missing(ctx) {
				return true
			}
			over := jobs.DailyBudget(db.Reader(), httpserver.SavedTokenBudget(ctx, db, cfg.Jobs.DailyTokenBudget), httpserver.SavedZone(ctx, db)) // the user's own (FR-27), in their day (T24.10)
			return over != nil && over(ctx)
		}
	}
	runner.Register(domain.JobKindLesson, (&lessons.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutLesson, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes,
		MaxBytes: cfg.Limits.MaxLessonBytes,
	}).Handle)
	runner.Register(domain.JobKindExercises, (&exercises.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutExercises, Stall: cfg.Jobs.StallTimeout, Config: cfg.Exercises,
		MaxSource: cfg.Limits.MaxSourceBytes, ScoreBelow: cfg.Review.ScoreBelow, CheckGoTest: goTestChecker(root, cfg.Evaluation),
	}).Handle)
	runner.Register(domain.JobKindEvaluate, (&evaluation.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutEvaluateItem, JobTimeout: cfg.Jobs.TimeoutEvaluate, Stall: cfg.Jobs.StallTimeout, Parallel: cfg.Jobs.EvaluateParallelism,
		MaxAnswerBytes: cfg.Limits.MaxAnswerBytes, MaxSource: cfg.Limits.MaxSourceBytes,
		CompileCheck: cfg.Evaluation.CompileCheck, CompileTimeout: cfg.Evaluation.CompileTimeout,
		RunTests: cfg.Evaluation.RunTests, TestTimeout: cfg.Evaluation.TestTimeout,
	}).Handle)
	runner.Register(domain.JobKindQA, (&qa.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutLesson, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes,
	}).Handle)
	runner.Register(domain.JobKindRecall, (&recall.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutLesson, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes,
	}).Handle)
	runner.Register(domain.JobKindFlashcards, (&flashcards.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutLesson, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes, ScoreBelow: cfg.Review.ScoreBelow,
	}).Handle)
	runner.Register(domain.JobKindDrills, (&drills.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutLesson, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes,
		RunTests: cfg.Evaluation.RunTests, RunTimeout: cfg.Evaluation.TestTimeout,
	}).Handle)
	projectSvc := &projects.Service{
		DB: db, Root: root, Adapter: adapter, Model: cfg.Adapter.Model, Language: cfg.Language,
		Timeout: cfg.Jobs.TimeoutExercises, Stall: cfg.Jobs.StallTimeout, MaxSource: cfg.Limits.MaxSourceBytes,
		RunTests: cfg.Evaluation.RunTests, TestTimeout: cfg.Evaluation.TestTimeout,
	}
	runner.Register(domain.JobKindProject, projectSvc.Handle)
	runner.Register(domain.JobKindProjectEvaluate, projectSvc.Evaluate)
	analyzer := &roadmaps.Analyzer{
		Drafts: drafts, Adapter: adapter, Model: cfg.Adapter.Model, Timeout: cfg.Jobs.TimeoutAnalyze, Stall: cfg.Jobs.StallTimeout,
	}
	runner.Register(domain.JobKindRoadmapAnalyze, analyzer.Handle)
	runner.Register(domain.JobKindChapterDetect, analyzer.DetectChapters)
	// Maintenance at startup and hourly: expired job dirs/logs, daily DB backup, expired import drafts.
	maint := &maintenance.Service{DB: db, Root: root, LogRetention: time.Duration(cfg.LogRetentionDays) * 24 * time.Hour, KeepBackups: cfg.BackupKeep, SkipUnchanged: server}
	topicsSvc := topics.NewService(db, root)
	topicsSvc.Retention = cfg.Review.Retention
	t.h = httpserver.NewHandler(sm, drafts, topicsSvc, runner, root,
		httpserver.Settings{DB: db, Server: server, Keys: keys, Adapter: adapter, Switch: sw, Model: cfg.Adapter.Model, SkipPermissions: cfg.Adapter.SkipPermissions, Exercises: cfg.Exercises, MaxAnswerBytes: cfg.Limits.MaxAnswerBytes, Admit: admit, Library: lib, Storage: storage, MaxViewBytes: cfg.Limits.MaxRoadmapBytes, Editor: cfg.Editor.Command, Review: cfg.Review, Maintenance: maint, CompileCheck: cfg.Evaluation.CompileCheck || cfg.Evaluation.RunTests, RunTests: cfg.Evaluation.RunTests, TokenBudget: cfg.Jobs.DailyTokenBudget, BatchMax: cfg.Jobs.BatchMax, BackupKeep: cfg.BackupKeep, UILanguage: cfg.UILanguage, ContentLanguage: cfg.Language})
	t.touch()
	if !run {
		return t, nil
	}

	ctx, t.cancel = context.WithCancel(ctx)
	t.bg.Add(2)
	go func() {
		defer t.bg.Done()
		// T9.15: lessons committed before the search index existed become searchable. Runs here, not
		// before ListenAndServe, so a large backfill does not delay startup (T10.5); close waits on it.
		if n, err := lessons.IndexMissing(ctx, db, root); err != nil {
			slog.Error("Failed to index lesson text for search", "error", err)
		} else if n > 0 {
			slog.Info("Indexed lesson text for search", "count", n)
		}
		// T21.5: notes of a rebuilt database become searchable again.
		if n, err := topics.IndexNotes(ctx, db, root); err != nil {
			slog.Error("Failed to index topic notes for search", "error", err)
		} else if n > 0 {
			slog.Info("Indexed topic notes for search", "count", n)
		}
		// T21.3: attempts evaluated before attempt_criteria existed (and rebuilt ones) get their rows.
		if n, err := evaluation.BackfillCriteria(ctx, db, root); err != nil {
			slog.Error("Failed to backfill attempt criteria", "error", err)
		} else if n > 0 {
			slog.Info("Backfilled attempt criteria", "items", n)
		}
		for tk := time.NewTicker(time.Hour); ; {
			if res, err := maint.Run(ctx, time.Now(), false); err != nil {
				slog.Error("Maintenance failed", "error", err)
			} else if len(res.Removed) > 0 || res.Backup != "" {
				slog.Info("Maintenance done", "removed", len(res.Removed), "backup", res.Backup)
			}
			if n, err := drafts.PurgeExpired(ctx); err != nil {
				slog.Error("Failed to purge expired import drafts", "error", err)
			} else if n > 0 {
				slog.Info("Purged expired import drafts", "count", n)
			}
			select {
			case <-ctx.Done():
				tk.Stop()
				return
			case <-tk.C:
			}
		}
	}()
	go func() {
		defer t.bg.Done()
		if err := runner.Run(ctx); err != nil {
			slog.Error("Job runner stopped", "error", err)
		}
	}()
	return t, nil
}

func (t *tenant) touch() { t.last.Store(time.Now().UnixNano()) }

// close cancels running jobs (process trees killed, recorded as interrupted), waits for the runner and
// maintenance loop, then closes the database and the folder (CR-I8). Safe to call twice.
func (t *tenant) close() {
	t.closeOne.Do(func() {
		if t.cancel != nil {
			t.cancel()
		}
		t.bg.Wait()
		if t.db != nil {
			t.db.Close()
		}
		t.root.Close()
	})
}

// manager (server mode) hands each signed-in user the tenant over <base>/users/<id>; ids come only from the session (T23.3).
var (
	slotsOnce sync.Once
	slots     chan struct{}
)

// globalSlots is the one job semaphore shared by all users' runners (server.max_concurrent_jobs, T23.6).
func globalSlots(n int) chan struct{} {
	slotsOnce.Do(func() { slots = make(chan struct{}, max(n, 1)) })
	return slots
}

type manager struct {
	cfg   config.Config
	sm    *httpserver.SecurityManager
	ctx   context.Context
	guest *tenant // serves /login, /invite and the other signed-out pages; never runs jobs
	idle  time.Duration

	library *library.Store // <base>/shared

	mu     sync.Mutex
	ts     map[int64]*tenant
	sizes  map[int64]*quota // what /admin shows of each user's storage; ids are never used twice
	busy   map[int64]bool   // users whose closed folder backupClosed or importBackup is using; get waits for it
	backed *sync.Cond       // on mu: busy changed
}

func newManager(ctx context.Context, cfg config.Config, sm *httpserver.SecurityManager) (*manager, error) {
	gc := cfg
	gc.BaseDir = filepath.Join(cfg.BaseDir, ".app", "guest")
	if err := os.MkdirAll(gc.BaseDir, 0o755); err != nil {
		return nil, err
	}
	g, err := openTenant(ctx, gc, sm, false, 0, nil)
	if err != nil {
		return nil, err
	}
	lib, err := library.OpenStore(filepath.Join(cfg.BaseDir, "shared"))
	if err != nil {
		g.close()
		return nil, fmt.Errorf("opening the shared courses: %w", err)
	}
	m := &manager{cfg: cfg, sm: sm, ctx: ctx, guest: g, library: lib, idle: 30 * time.Minute, ts: map[int64]*tenant{}, busy: map[int64]bool{}, sizes: map[int64]*quota{}}
	m.backed = sync.NewCond(&m.mu)
	sm.Admin = m
	sm.ImportLimit = m.importLimit
	sm.Import = m.importBackup
	// Set once, before serving: the 413 page comes from the sender's own data (CR-103).
	sm.TooLarge = func(w http.ResponseWriter, r *http.Request) {
		m.serve(w, r, func(h *httpserver.Handler) http.Handler { return h.TooLarge })
	}
	return m, nil
}

var errInUse = errors.New("tenant in use")

func (m *manager) dir(id int64) string {
	return filepath.Join(m.cfg.BaseDir, "users", strconv.FormatInt(id, 10))
}

// highestUserDir is the largest id with a folder under <base>/users; 0 when there is none.
func highestUserDir(base string) int64 {
	var hi int64
	for _, id := range userDirs(base) {
		hi = max(hi, id)
	}
	return hi
}

// get opens the user's tenant on first use; its runner then picks up whatever is queued in that folder.
// hold counts a request in flight (under m.mu, so the sweep cannot close the tenant in between); the
// caller then decrements t.inflight when done.
func (m *manager) get(id int64, hold bool) (*tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for m.busy[id] {
		m.backed.Wait()
	}
	if t := m.ts[id]; t != nil {
		if hold {
			t.inflight.Add(1)
		}
		return t, nil
	}
	if err := os.MkdirAll(m.dir(id), 0o700); err != nil {
		return nil, err
	}
	uc := m.cfg
	uc.BaseDir = m.dir(id)
	t, err := openTenant(m.ctx, uc, m.sm, true, id, m.library)
	if err != nil {
		return nil, fmt.Errorf("opening data of user %d: %w", id, err)
	}
	m.ts[id] = t
	if hold {
		t.inflight.Add(1)
	}
	return t, nil
}

func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.serve(w, r, func(h *httpserver.Handler) http.Handler { return h.Handler })
}

// serve answers r with the handler that pick takes from the signed-in user's tenant, or from the guest's.
func (m *manager) serve(w http.ResponseWriter, r *http.Request, pick func(*httpserver.Handler) http.Handler) {
	id := httpserver.UserID(r)
	if id == 0 { // the gate lets only public pages through without a session
		pick(m.guest.h).ServeHTTP(w, r)
		return
	}
	t, err := m.get(id, true)
	if err != nil {
		slog.Error("Opening user data failed", "error", err)
		http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
		return
	}
	defer t.inflight.Add(-1)
	t.touch()
	pick(t.h).ServeHTTP(w, r)
}

// sweep removes the folders of deleted users, closes the tenants of disabled ones, and closes tenants idle
// for m.idle (only when they have no running or queued job, so nothing can be enqueued between the check
// and the close).
func (m *manager) sweep(acc *accounts.Store) {
	if gone, err := acc.Deleted(); err == nil {
		m.dropDeleted(gone)
	} else {
		slog.Error("Listing deleted accounts failed", "error", err)
	}
	if us, err := acc.List(); err == nil {
		for _, u := range us {
			if u.Disabled {
				m.closeDisabled(u.ID)
			}
		}
	} else {
		slog.Error("Listing accounts failed", "error", err)
	}
	m.mu.Lock()
	var old []int64
	for id, t := range m.ts {
		if time.Since(time.Unix(0, t.last.Load())) > m.idle {
			old = append(old, id)
		}
	}
	m.mu.Unlock()
	for _, id := range old {
		m.mu.Lock()
		t := m.ts[id]
		m.mu.Unlock()
		if t == nil {
			continue
		}
		err := t.runner.WithIdle(m.ctx, func() error {
			// WithIdle ignores a retry that is not due yet; closing now would drop it until the next visit (CR-109).
			var queued bool
			if err := t.db.Reader().QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE status = 'queued')`).Scan(&queued); err != nil {
				return err
			}
			if queued {
				return errInUse
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if t.inflight.Load() > 0 || time.Since(time.Unix(0, t.last.Load())) <= m.idle {
				return errInUse // a request arrived since the scan
			}
			delete(m.ts, id)
			return nil
		})
		if err == nil {
			t.close()
		}
	}
}

// closeDisabled stops a disabled user's jobs (CR-112): running ones are recorded as interrupted, queued ones
// wait until the user is enabled and comes back.
func (m *manager) closeDisabled(id int64) {
	m.mu.Lock()
	t := m.ts[id]
	if t == nil || t.inflight.Load() > 0 {
		m.mu.Unlock()
		return
	}
	delete(m.ts, id)
	m.mu.Unlock()
	t.close()
}

// backupClosed backs up the databases of users whose tenant is closed, disabled ones too (FR-30). Open
// tenants do it in their own maintenance loop. It never opens a tenant: that would start the user's jobs.
func (m *manager) backupClosed(acc *accounts.Store, now time.Time) {
	us, err := acc.List()
	if err != nil {
		slog.Error("Listing accounts for backup failed", "error", err)
		return
	}
	for _, u := range us {
		if m.ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		open := m.ts[u.ID] != nil || m.busy[u.ID]
		if !open {
			m.busy[u.ID] = true
		}
		m.mu.Unlock()
		if open {
			continue
		}
		if err := m.backupUser(u.ID, now); err != nil {
			slog.Error("Backing up a closed user's database failed", "user", u.ID, "error", err)
		}
		m.mu.Lock()
		delete(m.busy, u.ID)
		m.backed.Broadcast()
		m.mu.Unlock()
	}
}

func (m *manager) backupUser(id int64, now time.Time) error {
	cfg := m.cfg
	cfg.BaseDir = m.dir(id)
	if _, err := os.Stat(dbFile(cfg)); errors.Is(err, os.ErrNotExist) {
		return nil // never signed in
	}
	root, err := fsx.OpenRoot(cfg.BaseDir)
	if err != nil {
		return err
	}
	defer root.Close()
	maint := &maintenance.Service{Root: root, LogRetention: time.Duration(cfg.LogRetentionDays) * 24 * time.Hour, KeepBackups: cfg.BackupKeep, SkipUnchanged: true}
	if !maint.Due(now) {
		return nil // before opening the database, so an idle user costs a few stats
	}
	if maint.DB, err = store.Open(dbFile(cfg)); err != nil {
		return err
	}
	defer maint.DB.Close()
	_, err = maint.Run(m.ctx, now, false)
	return err
}

// userDirs lists the ids that have a folder under <base>/users.
func userDirs(base string) (ids []int64) {
	ents, _ := os.ReadDir(filepath.Join(base, "users"))
	for _, e := range ents {
		if id, err := strconv.ParseInt(e.Name(), 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// dropDeleted closes and deletes the folder of every user in gone: runner and database first. Only the
// accounts' record of a deletion counts: a missing account row may just mean an older accounts.db (CR-104).
func (m *manager) dropDeleted(gone map[int64]bool) {
	for _, id := range userDirs(m.cfg.BaseDir) {
		if !gone[id] {
			continue
		}
		m.mu.Lock()
		t := m.ts[id]
		delete(m.ts, id)
		m.mu.Unlock()
		if t != nil {
			t.close()
		}
		if err := os.RemoveAll(m.dir(id)); err != nil { // path is built from an integer under base_dir/users
			slog.Error("Removing data of a deleted user failed", "user", id, "error", err)
		} else {
			slog.Info("Removed data of a deleted user", "user", id)
		}
	}
}

// start migrates every user's database, reopens the users with unfinished jobs (so these resume after a
// restart) and keeps sweeping. The others open with their first request: opening all of 200 users took 25
// seconds, in which nobody was served, and 2 GB (CR-137).
func (m *manager) start(acc *accounts.Store) {
	recoverImports(m.cfg.BaseDir)
	m.sweep(acc)
	if us, err := acc.List(); err == nil {
		known := map[int64]bool{}
		for _, u := range us {
			known[u.ID] = true
		}
		for _, id := range userDirs(m.cfg.BaseDir) { // the sweep has removed the deleted ones
			if !known[id] {
				slog.Warn("User folder without an account is kept; see docs/server-deploy.md section 7", "user", id)
			}
		}
		for _, u := range us {
			pending, err := m.checkClosed(u.ID)
			if err != nil {
				slog.Error("Checking a user's database failed", "user", u.ID, "error", err)
			} else if pending && !u.Disabled {
				if _, err := m.get(u.ID, false); err != nil {
					slog.Error("Reopening user data failed", "user", u.ID, "error", err)
				}
			}
		}
	}
	go func() {
		var backed time.Time
		for tk := time.NewTicker(time.Minute); ; {
			if time.Since(backed) >= time.Hour {
				backed = time.Now()
				m.backupClosed(acc, backed)
			}
			select {
			case <-m.ctx.Done():
				tk.Stop()
				return
			case <-tk.C:
				m.sweep(acc)
				if err := acc.Backup(filepath.Join(m.cfg.BaseDir, ".app", "backup"), m.cfg.BackupKeep, time.Now()); err != nil {
					slog.Error("Backing up accounts.db failed", "error", err)
				}
			}
		}
	}()
}

func (m *manager) close() {
	m.mu.Lock()
	ts := m.ts
	m.ts = map[int64]*tenant{}
	m.mu.Unlock()
	for _, t := range ts {
		t.close()
	}
	m.guest.close()
	m.library.Close()
}
