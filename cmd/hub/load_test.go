package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
)

const (
	loadUsers  = 200 // registered (PRD phase 2, §6)
	loadActive = 20  // working at once
	loadTopics = 100 // per user
	loadDone   = 30  // of them with a lesson and five answers, for the active users
	loadIdle   = 10  // and for the others
)

// TestLoad measures the target of the phase 2 PRD (T24.9): 200 registered users, 20 of them active, on 4 CPUs.
// It takes about two minutes and needs a quiet computer, so it runs only on request (docs/server-deploy.md §8):
//
//	LEARNINGHUB_LOAD=1 go test ./cmd/hub -run '^TestLoad$' -v -count=1
func TestLoad(t *testing.T) {
	if os.Getenv("LEARNINGHUB_LOAD") == "" {
		t.Skip("set LEARNINGHUB_LOAD=1 to run the load check")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(old)

	var calls atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, lessonSSE)
	}))
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)

	m, acc := serverManager(t)
	m.cfg.Adapter.Kind = "anthropic"
	if err := acc.SetMasterKey(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	full, light := t.TempDir(), t.TempDir()
	seedLoad(t, full, loadDone)
	seedLoad(t, light, loadIdle)
	ids := make([]int64, loadUsers)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i := range ids {
		ids[i] = addUser(t, acc, fmt.Sprintf("u%d@x.org", i))
		if err := acc.SaveKey(ids[i], "sk-ant-test"); err != nil {
			t.Fatal(err)
		}
		tpl := light
		if i < loadActive {
			tpl = full
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := linkTree(tpl, m.dir(ids[i])); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	t.Logf("setup: %v", time.Since(begin).Round(time.Second))
	acc.SetAdmin("u0@x.org", true)
	srv := httptest.NewServer(withHealth(acc, m.cfg.BaseDir, httpserver.Wrap("", m.sm, m).Handler))
	defer srv.Close()
	srv.Client().Transport.(*http.Transport).MaxIdleConnsPerHost = 2 * loadActive

	// /healthz is asked all the time: the server must keep answering whatever else goes on.
	health := &timings{}
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
			at := time.Now()
			if res, err := srv.Client().Get(srv.URL + "/healthz"); err != nil {
				health.fail("%v", err)
			} else {
				res.Body.Close()
				if res.StatusCode != 200 {
					health.fail("healthz: %d", res.StatusCode)
				}
			}
			health.add(time.Since(at))
		}
	})
	quiet := sync.OnceFunc(func() { close(stop); bg.Wait() })
	defer quiet()

	at := time.Now()
	m.start(acc)
	t.Logf("start with %d user folders: %v, %s", loadUsers, time.Since(at).Round(time.Millisecond), memory())
	time.Sleep(5 * time.Second) // the first backups
	t.Logf("5 s later: %s, %d goroutines", memory(), runtime.NumGoroutine())
	cpu := cpuTime()
	time.Sleep(5 * time.Second)
	t.Logf("CPU with nobody active: %.1f%% of one core", float64(cpuTime()-cpu)/float64(5*time.Second)*100)

	h := httpserver.Wrap("", m.sm, m).Handler
	cs := make([]client, loadActive)
	for i := range cs {
		cs[i] = signIn(t, h, acc, fmt.Sprintf("u%d@x.org", i))
		cs[i].do("POST", "/settings/privacy", url.Values{"ack": {"1"}})
	}
	send := func(c client, method, path string, form url.Values) error {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(form.Encode()))
		req.Host = "hub.example.org"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://hub.example.org")
		req.Header.Set("X-CSRF-Token", c.csrf)
		req.AddCookie(&http.Cookie{Name: "hub_session", Value: c.cookie})
		res, err := srv.Client().Transport.RoundTrip(req) // redirects are not followed
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if _, err := io.Copy(io.Discard, res.Body); err != nil || res.StatusCode >= 400 {
			return fmt.Errorf("%s %s: %d %v", method, path, res.StatusCode, err)
		}
		return nil
	}
	timed := func(d *timings, c client, method, path string, form url.Values) {
		at := time.Now()
		if err := send(c, method, path, form); err != nil {
			d.fail("%v", err)
		}
		d.add(time.Since(at))
	}

	// 20 people work for 15 seconds, a click about every second (faster than people read), each with one
	// lesson job; an admin opens /admin now and then.
	reads, writes, admin := &timings{}, &timings{}, &timings{}
	end := time.Now().Add(15 * time.Second)
	cpu, at = cpuTime(), time.Now()
	for i, c := range cs {
		wg.Go(func() {
			timed(writes, c, "POST", fmt.Sprintf("/topics/%d/jobs/lesson", loadTopics), nil)
			for n := 0; time.Now().Before(end); n++ {
				topic := rand.IntN(loadDone) + 1
				switch paths := []string{"/topics", "/topics/%d", "/topics/%d/lesson", "/topics/%d/exercises", "/topics/%d/answers", "/topics/%d/reports", "/jobs", "/insights", "/review", "/settings"}; n % 6 {
				case 5:
					timed(writes, c, "POST", fmt.Sprintf("/topics/%d/notes", n/6+1), url.Values{"note": {"a note"}, "sha": {fsx.HashBytes(nil)}})
				default:
					p := paths[rand.IntN(len(paths))]
					if strings.Contains(p, "%d") {
						p = fmt.Sprintf(p, topic)
					}
					timed(reads, c, "GET", p, nil)
				}
				if i == 0 && n%5 == 0 {
					timed(admin, c, "GET", "/admin", nil)
				}
				time.Sleep(time.Duration(500+rand.IntN(1000)) * time.Millisecond)
			}
		})
	}
	wg.Wait()
	t.Logf("%d active users: CPU %.0f%% of one core, %s", loadActive, float64(cpuTime()-cpu)/float64(time.Since(at))*100, memory())
	t.Logf("  pages  %s", reads)
	t.Logf("  writes %s", writes)
	t.Logf("  /admin %s", admin)
	jobs := 0
	for _, id := range ids[:loadActive] {
		tn, err := m.get(id, false)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tn.db.Reader().QueryRow(`SELECT count(*) FROM jobs WHERE status = 'succeeded'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		jobs += n
	}
	t.Logf("  jobs   %d of %d done", jobs, loadActive)
	if jobs != loadActive {
		t.Errorf("%d of %d jobs done, %d calls", jobs, loadActive, calls.Load())
	}

	// Everybody signs in at the same moment (argon2 needs 64 MB each).
	logins := &timings{}
	for i := range cs {
		wg.Go(func() {
			at := time.Now()
			if _, _, err := acc.Login(fmt.Sprintf("u%d@x.org", i), "correct-horse", "ip"); err != nil {
				logins.fail("%v", err)
			}
			logins.add(time.Since(at))
		})
	}
	wg.Wait()
	t.Logf("%d sign-ins at once: %s; %s", loadActive, logins, memory())

	// All idle users are closed; then the same people come back at the same moment.
	m.mu.Lock()
	m.idle = -1
	m.mu.Unlock()
	at = time.Now()
	m.sweep(acc)
	m.mu.Lock()
	m.idle = time.Hour
	left := len(m.ts)
	m.mu.Unlock()
	t.Logf("closing idle users: %v, %d still open; %s", time.Since(at).Round(time.Millisecond), left, memory())
	cold := &timings{}
	for _, c := range cs {
		wg.Go(func() { timed(cold, c, "GET", "/topics", nil) })
	}
	wg.Wait()
	t.Logf("first page of %d returning users: %s", loadActive, cold)

	// The nightly backup of everyone else, with the users at work.
	during := &timings{}
	done := make(chan struct{})
	for _, id := range ids {
		os.Chtimes(filepath.Join(m.dir(id), "app.db"), time.Now(), time.Now().Add(time.Hour)) // changed since
	}
	for _, c := range cs {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					timed(during, c, "GET", "/topics", nil)
					time.Sleep(time.Second)
				}
			}
		})
	}
	at = time.Now()
	m.backupClosed(acc, time.Now().AddDate(0, 0, 1))
	took := time.Since(at)
	close(done)
	wg.Wait()
	t.Logf("backup of %d closed users: %v; pages meanwhile %s", loadUsers-loadActive, took.Round(time.Millisecond), during)
	quiet()
	t.Logf("/healthz over the whole run: %s", health)

	for name, d := range map[string]*timings{"pages": reads, "writes": writes, "/admin": admin, "sign-ins": logins, "first pages": cold, "pages during backup": during, "/healthz": health} {
		limit := time.Second
		if name == "/admin" || name == "sign-ins" || name == "first pages" {
			limit = 3 * time.Second
		}
		if p := d.at(95); p > limit {
			t.Errorf("%s: 95%% within %v, want %v", name, p, limit)
		}
		if len(d.errs) > 0 {
			t.Errorf("%s: %d failed, first: %s", name, len(d.errs), d.errs[0])
		}
	}
}

// seedLoad fills dir with the folder of a user who has done that many topics.
func seedLoad(t *testing.T, dir string, topicsDone int) {
	t.Helper()
	db := openClosed(t, dir)
	defer db.Close()
	tx, err := db.Writer().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	file := 0
	put := func(topic int, kind, owner string, ownerID int, rel, text string) int {
		t.Helper()
		rel = fmt.Sprintf("topics/%03d-t/%s", topic, rel)
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		file++
		exec(`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			file, topic, kind, owner, ownerID, rel, fsx.HashBytes([]byte(text)), len(text))
		return file
	}
	lesson := "# Lesson\n\n" + strings.Repeat("## Part\n\nSome *text* about `x := 1` and more words to read.\n\n```go\nfunc f() int { return 1 }\n```\n\n", 80)
	exec(`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`)
	for i := 1; i <= loadTopics; i++ {
		status := "created"
		if i <= topicsDone {
			status = "evaluated"
		}
		exec(`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, status) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`,
			i, "k"+strconv.Itoa(i), fmt.Sprintf("Topic %d", i), fmt.Sprintf("topic %d", i), i, fmt.Sprintf("t%d", i), fmt.Sprintf("%03d-t", i), status)
		if i > topicsDone {
			continue
		}
		exec(`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current) VALUES (?, 1, ?, '[]', 1)`, i, put(i, "lesson", "", 0, "lesson.md", lesson))
		md, man, js := "# Set\n", []string{}, []string{}
		for q := 1; q <= 5; q++ {
			md += fmt.Sprintf("\n## [q%02d] q\n\nWrite a function.\n", q)
			man = append(man, fmt.Sprintf(`{"id":"q%02d","estimated_minutes":7}`, q))
			js = append(js, fmt.Sprintf(`{"id":"q%02d","hints":["h"]}`, q))
		}
		exec(`INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (?, ?, 1, ?, ?, ?, 1)`, i, i,
			put(i, "exercises_md", "", 0, "exercises/set-01/exercises.md", md),
			put(i, "manifest", "", 0, "exercises/set-01/manifest.json", `{"exercises":[`+strings.Join(man, ",")+`]}`),
			put(i, "rubric", "", 0, ".internal/rubric.json", `{"exercises":[`+strings.Join(js, ",")+`]}`))
		exec(`INSERT INTO attempts (id, set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial, result_file, summary_file, started_at, finished_at)
			VALUES (?, ?, 1, 'full', 1, 82, 5, 5, 0, ?, ?, '2026-02-03T10:00:00.000Z', '2026-02-03T10:05:00.000Z')`, i, i,
			put(i, "result", "", 0, "result.json", "{}"), put(i, "summary", "", 0, "summary.md", "# Summary\n\nGood."))
		for q := 1; q <= 5; q++ {
			text := fmt.Sprintf("package main\n\nfunc answer%d() int { return %d }\n", q, q)
			ex := (i-1)*5 + q
			exec(`INSERT INTO exercises (id, set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (?, ?, ?, ?, 'q', 'coding', 'easy', 1, ?, 'x')`,
				ex, i, fmt.Sprintf("q%02d", q), q, put(i, "answer", "", 0, fmt.Sprintf("exercises/set-01/q%02d.go", q), text))
			exec(`INSERT INTO attempt_items (attempt_id, exercise_id, status, answer_sha256, score, report_file, error_types, flags) VALUES (?, ?, 'evaluated', ?, 82, ?, '["logic"]', '[]')`,
				i, ex, fsx.HashBytes([]byte(text)), put(i, "report", "attempt_item", ex, fmt.Sprintf("reports/q%02d-report.md", q), "# Report\n\n"+strings.Repeat("Feedback on the answer. ", 60)))
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// linkTree copies the database and hard-links the other files, which the app never writes into. It is much
// faster than a copy, and a folder walk sees the same.
func linkTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		if d.Name() != "app.db" {
			return os.Link(p, dst)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o600)
	})
}

// timings collects how long requests took and which failed.
type timings struct {
	mu   sync.Mutex
	ds   []time.Duration
	errs []string
}

func (d *timings) add(v time.Duration) { d.mu.Lock(); d.ds = append(d.ds, v); d.mu.Unlock() }
func (d *timings) fail(f string, a ...any) {
	d.mu.Lock()
	d.errs = append(d.errs, fmt.Sprintf(f, a...))
	d.mu.Unlock()
}

// at is the p-th percentile.
func (d *timings) at(p int) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.ds) == 0 {
		return 0
	}
	slices.Sort(d.ds)
	return d.ds[(len(d.ds)-1)*p/100]
}

func (d *timings) String() string {
	r := func(p int) time.Duration { return d.at(p).Round(time.Millisecond) }
	return fmt.Sprintf("%d requests, %d failed, median %v, 95%% %v, max %v", len(d.ds), len(d.errs), r(50), r(95), r(100))
}

// memory is what the system counts for this process: SQLite's memory is not in the Go heap.
func memory() string {
	var mb string
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("[int]((Get-Process -Id %d).PrivateMemorySize64/1MB)", os.Getpid())).Output()
		mb = strings.TrimSpace(string(out))
	} else if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 1 && f[0] == "VmRSS:" {
				kb, _ := strconv.Atoi(f[1])
				mb = strconv.Itoa(kb / 1024)
			}
		}
	}
	return "memory " + mb + " MB"
}
