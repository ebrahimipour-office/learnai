package httpserver

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"learninghub/internal/ai"
	"learninghub/internal/config"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/i18n"
	"learninghub/internal/jobs"
	"learninghub/internal/services/archive"
	"learninghub/internal/services/library"
	"learninghub/internal/services/maintenance"
	"learninghub/internal/store"
	"learninghub/skills"
)

// Settings is what the settings page shows and checks (TDD §7.2 /settings, R7.3, R9).
type Settings struct {
	DB              *store.DB
	Keys            KeyStore // server mode: the user's own API key; nil = local mode
	Server          bool     // mode = "server": the PRD 5.4 routes are not registered and the UI hides them
	Adapter         ai.Adapter
	Switch          *ai.Switch // the same adapter when the tool is selectable on this page; nil hides the selector
	Model           string     // configured adapter.model; "" = the tool's default
	SkipPermissions bool       // config adapter.skip_permissions (agy only)

	Exercises       config.ExercisesConfig     // count bounds for the exercises form
	MaxAnswerBytes  int64                      // config limits.max_answer_bytes (evaluation selection)
	Admit           func(extra int64) error    // server disk quota for everything the user saves (CR-97, CR-113); nil = no quota
	Storage         func() (used, limit int64) // server: bytes the user holds and may hold, limit 0 = none (FR-29); nil hides it
	MaxViewBytes    int64                      // largest Markdown file a page renders; 0 = 1 MB (T10.6)
	Editor          string                     // config editor.command: program run as Editor <abs path>; "" hides «باز کردن»
	Review          config.ReviewConfig        // «برای مرور» thresholds on /topics; zero = 70 and 14 days
	Library         *library.Store             // server mode: courses shared between the users (T26.5); nil = none
	Maintenance     *maintenance.Service       // backups on /settings (T10.20); nil hides the section
	CompileCheck    bool                       // evaluation.compile_check or run_tests: doctor also reports `go version` (T11.4, T12.4)
	RunTests        bool                       // evaluation.run_tests: the only setting under which drills are built (T16.5)
	TokenBudget     int64                      // jobs.daily_token_budget, in server mode the default of each user's own (FR-27); 0 hides «امروز X از Y توکن» (T17.2)
	BatchMax        int                        // jobs.batch_max: most jobs one batch request queues; 0 = 20 (T17.3)
	BackupKeep      int                        // config backup_keep: days of accounts.db copies (server mode)
	UILanguage      string                     // config ui_language until one is picked on the settings page; "" = fa (T19.5)
	ContentLanguage string                     // config language (AI output): direction of .md containers; "" = fa (CR-71)
}

// Doctor is one Probe result as shown on the settings page.
type Doctor struct {
	At        time.Time
	Adapter   string // the tool that was probed; the model picker only trusts its own list
	Caps      ai.Capabilities
	Err       string // raw error, for "technical details"
	Hint      string // actionable Persian message; "" = ready
	ModelWarn string
	Go        string // `go version` when evaluation.compile_check is on; "" = check off
}

// Ready reports whether lesson jobs can run; a model warning alone does not block.
func (d Doctor) Ready() bool { return d.Hint == "" }

// ProbeAdapter runs Adapter.Probe and turns the result into actionable messages (also used by `hub doctor`).
func ProbeAdapter(ctx context.Context, s Settings) Doctor {
	caps, err := s.Adapter.Probe(ctx)
	model := ai.ModelFor(s.Adapter, s.Model)
	d := Doctor{At: time.Now(), Adapter: s.Adapter.Name(), Caps: caps}
	lang := cmp.Or(s.UILanguage, i18n.Default)
	if s.CompileCheck {
		out, err := exec.CommandContext(ctx, "go", "version").Output()
		d.Go = strings.TrimSpace(string(out))
		if err != nil {
			d.Go = i18n.T(lang, "msg.doctor.no_go")
		}
	}
	switch {
	case err != nil:
		d.Err, d.Hint = err.Error(), ai.Message(lang, ai.Code(err))
	case !caps.Authenticated:
		d.Hint = ai.Message(lang, "auth_required")
	case model != "" && len(caps.Models) > 0 && !slices.Contains(caps.Models, model):
		tool, tomlKey := adapterModelInfo(s.Adapter.Name())
		d.ModelWarn = i18n.T(lang, "msg.doctor.model_warn", model, tool, tomlKey)
	}
	return d
}

func adapterModelInfo(name string) (tool string, tomlKey string) {
	switch name {
	case "claude":
		return "claude models", "adapter.claude.model"
	case "codex":
		return "codex models", "adapter.codex.model"
	case "anthropic":
		return "GET /v1/models", "adapter.anthropic.model"
	default:
		return "agy models", "adapter.model"
	}
}

// doctor returns the cached Probe result; nil until "run doctor" was pressed. GET /settings
// never probes (CR-48): a cross-site navigation must not spawn the AI tool.
func (a *app) doctor() *Doctor {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	return a.lastProbe
}

// probe runs Probe (agy several times, up to ~90s) without holding probeMu, so page views never
// wait behind it, then caches the result.
// shortcut: two concurrent reruns both probe (last write wins); add singleflight if that ever matters.
func (a *app) probe(ctx context.Context) {
	s := a.settings
	s.UILanguage = a.uiLang()
	d := ProbeAdapter(ctx, s)
	if ctx.Err() != nil { // client went away mid-probe; don't cache a canceled result
		return
	}
	a.probeMu.Lock()
	a.lastProbe = &d
	a.probeMu.Unlock()
}

func (a *app) privacyAck(ctx context.Context) (string, error) {
	var v string
	err := a.settings.DB.Reader().QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'privacy_ack'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (a *app) showSettings(w http.ResponseWriter, r *http.Request) {
	a.renderSettings(w, r, http.StatusOK, "")
}

func (a *app) renderSettings(w http.ResponseWriter, r *http.Request, status int, msg string) {
	ack, err := a.privacyAck(r.Context())
	if err != nil {
		slog.Error("reading privacy_ack", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	ups, err := skills.Outdated(a.root)
	if err != nil {
		slog.Error("checking skill versions", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	usage, err := jobs.UsageSince(r.Context(), a.settings.DB.Reader(), time.Now().AddDate(0, 0, -30))
	if err != nil {
		slog.Error("summing job usage", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	var today int64
	budget := a.tokenBudget(r.Context())
	if budget > 0 {
		if today, err = jobs.TokensSince(r.Context(), a.settings.DB.Reader(), jobs.DayStart(a.now())); err != nil {
			slog.Error("summing today's token usage", "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	var backups []maintenance.Backup
	if a.settings.Maintenance != nil {
		if backups, err = a.settings.Maintenance.Backups(); err != nil {
			slog.Error("listing backups", "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	profile, profileSHA, err := a.readProfile()
	if err != nil {
		slog.Error("reading profile.md", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if status == http.StatusUnprocessableEntity && r.PostForm.Has("profile") {
		profile = []byte(r.PostFormValue("profile")) // keep the user's rejected edit in the box; sha stays the file's
	}
	var zone string
	if loc := a.loc.Load(); loc != nil {
		zone = loc.String()
	}
	if status == http.StatusUnprocessableEntity && r.PostForm.Has("timezone") {
		zone = r.PostFormValue("timezone") // the rejected name, to correct it
	}
	doc := a.doctor()
	cur := a.current()
	var choices []string
	if _, ok := cur.(ai.ModelSetter); ok && doc != nil && doc.Adapter == cur.Name() {
		choices = doc.Caps.Models
	}
	picked := SavedModels(r.Context(), a.settings.DB)[cur.Name()] != ""
	a.probeMu.Lock()
	live := a.lastLive
	a.probeMu.Unlock()
	var canImport bool
	var importLimit int64
	if a.sm.Import != nil {
		var n int
		if err := a.settings.DB.Reader().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM topics`).Scan(&n); err != nil {
			slog.Error("counting topics for import", "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
		canImport = n == 0
		if a.sm.ImportLimit != nil {
			importLimit = a.sm.ImportLimit(UserID(r))
		}
	}
	if msg == "" && r.URL.Query().Get("import") == "failed" {
		msg = a.t("settings.import.failed")
	}
	a.render(w, status, "settings", "layout", &pageData{Title: a.t("msg.title.settings"), Error: msg, Doctor: doc, ModelChoices: choices, ModelPicked: picked, Live: live, BaseDir: a.root.BaseDir(), DBPath: filepath.Join(a.root.BaseDir(), "app.db"),
		Backups: backups, BackupsOn: a.settings.Maintenance != nil, BackupNote: a.label("label.backup", r.URL.Query().Get("backup")),
		CanImport: canImport, ImportLimit: importLimit,
		Model: ai.ModelFor(a.settings.Adapter, a.settings.Model), Adapter: a.settings.Adapter.Name(), SkipPermissions: a.settings.SkipPermissions,
		Adapters: a.adapterNames(), PrivacyAck: ack, Jalali: a.jalali.Load(), Timezone: zone, Privacy: a.privacyText(), SkillUpdates: ups, Usage: usage,
		TokensToday: today, TokenBudget: budget, Storage: a.storage(),
		Profile: string(profile), ProfileSHA: profileSHA, ProfileSaved: r.URL.Query().Get("profile") == "saved",
		NeedAck: r.URL.Query().Has("need_ack")})
}

// storageView is the storage line of the settings page (FR-29).
type storageView struct {
	Used, Limit int64 // bytes; Limit 0 = none
	High        bool  // 80% or more is used
}

func (a *app) storage() *storageView {
	if a.settings.Storage == nil {
		return nil
	}
	used, limit := a.settings.Storage()
	return &storageView{Used: used, Limit: limit, High: limit > 0 && used >= limit/5*4}
}

const tokenBudgetKey = "token_budget"

// SavedTokenBudget is the daily token budget the user set on the settings page (server mode, FR-27), else
// fallback (jobs.daily_token_budget). It may be above fallback: users pay for their own tokens.
func SavedTokenBudget(ctx context.Context, db *store.DB, fallback int64) int64 {
	var n int64
	err := db.Reader().QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, tokenBudgetKey).Scan(&n)
	if err == nil {
		return n
	}
	if !errors.Is(err, sql.ErrNoRows) {
		slog.Error("reading token_budget", "error", err)
	}
	return fallback
}

// tokenBudget is the daily budget in force; local mode has only the one in config.toml.
func (a *app) tokenBudget(ctx context.Context) int64 {
	if !a.settings.Server {
		return a.settings.TokenBudget
	}
	return SavedTokenBudget(ctx, a.settings.DB, a.settings.TokenBudget)
}

// saveTokenBudget stores the user's own daily budget; 0 turns it off.
func (a *app) saveTokenBudget(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("budget")), 10, 64)
	if err != nil || n < 0 {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("settings.usage.budget.invalid"))
		return
	}
	if _, err := a.settings.DB.Writer().ExecContext(r.Context(),
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, tokenBudgetKey, strconv.FormatInt(n, 10)); err != nil {
		slog.Error("saving token_budget", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings#usage", http.StatusSeeOther)
}

// current is the tool new jobs run with.
func (a *app) current() ai.Adapter {
	if a.settings.Switch != nil {
		return a.settings.Switch.Current()
	}
	return a.settings.Adapter
}

func (a *app) adapterNames() []string {
	if a.settings.Switch == nil {
		return nil
	}
	return a.settings.Switch.Names()
}

// SavedAdapter is the tool picked on the settings page (meta.adapter_kind), else fallback (adapter.kind).
func SavedAdapter(ctx context.Context, db *store.DB, fallback string) string {
	var v string
	if err := db.Writer().QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'adapter_kind'`).Scan(&v); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("reading adapter_kind", "error", err)
		}
		return fallback
	}
	return v
}

const modelKeyPrefix = "adapter_model:"

// SavedModels is the model picked per tool on the settings page (meta adapter_model:<name>); it wins over config.toml.
func SavedModels(ctx context.Context, db *store.DB) map[string]string {
	m := map[string]string{}
	rows, err := db.Reader().QueryContext(ctx, `SELECT key, value FROM meta WHERE key LIKE 'adapter_model:%'`)
	if err != nil {
		slog.Error("reading adapter_model", "error", err)
		return m
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			m[strings.TrimPrefix(k, modelKeyPrefix)] = v
		}
	}
	return m
}

// ApplyModels sets each saved model on its tool in sw (hub serve and hub doctor, after SavedModels).
func ApplyModels(sw *ai.Switch, models map[string]string) {
	for name, m := range models {
		if s, ok := sw.Get(name).(ai.ModelSetter); ok {
			s.SetModel(m)
		}
	}
}

// whenIdle runs fn only while no job is queued or running, serialised against Enqueue (CR-42);
// otherwise it returns domain.ErrScopeBusy.
func (a *app) whenIdle(ctx context.Context, fn func() error) error {
	if a.runner != nil {
		return a.runner.WithIdle(ctx, fn)
	}
	var busy int
	if err := a.settings.DB.Writer().QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE status IN ('queued','running')`).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return domain.ErrScopeBusy
	}
	return fn()
}

// selectAdapter switches the AI tool for new jobs. It is refused while any job is queued or
// running (using Runner.WithIdle to serialise against Enqueue; CR-42), because a job reads
// the adapter's name, model and Run at different moments.
func (a *app) selectAdapter(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("adapter")
	if a.settings.Switch == nil || !slices.Contains(a.settings.Switch.Names(), name) {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("msg.adapter.invalid"))
		return
	}

	saveAndSwitch := func() error {
		if _, err := a.settings.DB.Writer().ExecContext(r.Context(),
			`INSERT INTO meta (key, value) VALUES ('adapter_kind', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, name); err != nil {
			return err
		}
		return a.settings.Switch.Set(name) // validated above
	}

	err := a.whenIdle(r.Context(), saveAndSwitch)
	if errors.Is(err, domain.ErrScopeBusy) {
		a.renderSettings(w, r, http.StatusConflict, a.t("msg.adapter.busy"))
		return
	}
	if err != nil {
		slog.Error("saving adapter_kind", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}

	a.probeMu.Lock()
	a.lastProbe, a.lastLive = nil, nil // both belonged to the previous tool
	a.probeMu.Unlock()
	slog.Info("AI tool selected", "adapter", name)
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

var errBadModel = errors.New("model not in the last doctor's list")

// selectModel picks the current tool's model (T18.2): "" (tool default) or one id the last doctor
// of that same tool listed. Saved as meta adapter_model:<name>; "" deletes it so config.toml applies again.
func (a *app) selectModel(w http.ResponseWriter, r *http.Request) {
	m := r.FormValue("model")
	err := a.whenIdle(r.Context(), func() error {
		cur := a.current()
		s, ok := cur.(ai.ModelSetter)
		d := a.doctor()
		if !ok || m != "" && (d == nil || d.Adapter != cur.Name() || !slices.Contains(d.Caps.Models, m)) {
			return errBadModel
		}
		var err error
		if m == "" {
			_, err = a.settings.DB.Writer().ExecContext(r.Context(), `DELETE FROM meta WHERE key = ?`, modelKeyPrefix+cur.Name())
		} else {
			_, err = a.settings.DB.Writer().ExecContext(r.Context(),
				`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, modelKeyPrefix+cur.Name(), m)
		}
		if err == nil {
			s.SetModel(m)
		}
		return err
	})
	switch {
	case errors.Is(err, errBadModel):
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("msg.model.invalid"))
	case errors.Is(err, domain.ErrScopeBusy):
		a.renderSettings(w, r, http.StatusConflict, a.t("msg.model.busy"))
	case err != nil:
		slog.Error("saving adapter_model", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		a.probeMu.Lock()
		a.lastLive = nil // it measured the previous model
		a.probeMu.Unlock()
		slog.Info("AI model selected", "adapter", a.current().Name(), "model", m)
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
	}
}

// Live is the last live check shown on /settings.
type Live struct {
	At        time.Time
	Adapter   string
	OK        string // «پاسخ در X ثانیه، Y توکن»; "" = failed
	Err       string // ai.Message of the failure
	Detail    string // raw error
	RawLogDir string
}

// liveTimeout bounds one live check from /settings.
const liveTimeout = 2 * time.Minute

// runLive sends one real pong request (T18.2; spends tokens, so behind requireAck). It runs inside
// the request, one at a time; a second click meanwhile gets 409.
func (a *app) runLive(w http.ResponseWriter, r *http.Request) {
	if !a.liveMu.TryLock() {
		a.renderSettings(w, r, http.StatusConflict, a.t("msg.live.busy"))
		return
	}
	defer a.liveMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), liveTimeout)
	defer cancel()
	res, err := ai.LiveCheck(ctx, a.settings.Adapter, a.root)
	if r.Context().Err() != nil { // client went away; don't cache a canceled result
		return
	}
	l := &Live{At: time.Now(), Adapter: res.Adapter, RawLogDir: res.RawLogDir}
	if err != nil {
		l.Err, l.Detail = ai.Message(a.uiLang(), ai.Code(err)), err.Error()
	} else {
		tokens := cmp.Or(res.Usage.TotalTokens, res.Usage.InputTokens+res.Usage.OutputTokens)
		l.OK = a.t("msg.live.ok", res.Duration.Seconds(), tokens)
	}
	a.probeMu.Lock()
	a.lastLive = l
	a.probeMu.Unlock()
	http.Redirect(w, r, "/settings#live", http.StatusSeeOther)
}

// upgradeSkill replaces an outdated installed skill with the embedded one after a backup copy (§13.2).
func (a *app) upgradeSkill(w http.ResponseWriter, r *http.Request) {
	switch err := skills.Upgrade(a.root, r.PathValue("name")); {
	case errors.Is(err, skills.ErrNotOutdated):
		a.renderSettings(w, r, http.StatusNotFound, a.t("msg.skill.none"))
	case err != nil:
		slog.Error("upgrading skill", "skill", r.PathValue("name"), "error", err)
		a.renderSettings(w, r, http.StatusInternalServerError, a.t("msg.skill.failed", err))
	default:
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
	}
}

func (a *app) rerunDoctor(w http.ResponseWriter, r *http.Request) {
	a.probe(r.Context())
	if r.FormValue("back") == "topics" { // the first-run guide on /topics (T22.14); a fixed value, not a URL
		http.Redirect(w, r, "/topics", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (a *app) ackPrivacy(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("ack") != "1" {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("msg.privacy.need"))
		return
	}
	_, err := a.settings.DB.Writer().ExecContext(r.Context(),
		`INSERT INTO meta (key, value) VALUES ('privacy_ack', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		slog.Error("saving privacy_ack", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/topics", http.StatusSeeOther)
}

// selectCalendar stores the date display option (O7); data stays UTC/Gregorian, only localTime changes.
func (a *app) selectCalendar(w http.ResponseWriter, r *http.Request) {
	cal := r.FormValue("calendar")
	if cal != "gregorian" && cal != "jalali" {
		http.Error(w, a.t("msg.calendar.invalid"), http.StatusBadRequest)
		return
	}
	if _, err := a.settings.DB.Writer().ExecContext(r.Context(),
		`INSERT INTO meta (key, value) VALUES ('calendar', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, cal); err != nil {
		slog.Error("saving calendar", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.jalali.Store(cal == "jalali")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// selectUILanguage stores the interface language (T19.5); the next page renders in it.
func (a *app) selectUILanguage(w http.ResponseWriter, r *http.Request) {
	lang := r.FormValue("ui_language")
	if !i18n.Valid(lang) {
		http.Error(w, a.t("settings.language.invalid"), http.StatusBadRequest)
		return
	}
	if _, err := a.settings.DB.Writer().ExecContext(r.Context(),
		`INSERT INTO meta (key, value) VALUES ('ui_language', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, lang); err != nil {
		slog.Error("saving ui_language", "error", err)
		http.Error(w, a.t("common.internal"), http.StatusInternalServerError)
		return
	}
	a.lang.Store(lang)
	http.Redirect(w, r, "/settings#language", http.StatusSeeOther)
}

// requireAck is the first-run gate (T6.7): until the privacy notice is acknowledged, the topic
// list and every action that sends content to the AI go to the settings page (doctor + notice).
func (a *app) requireAck(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ack, err := a.privacyAck(r.Context())
		switch {
		case err != nil:
			slog.Error("reading privacy_ack", "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		case ack != "" && r.Method == http.MethodPost && a.keyMissing():
			// FR-11: reading still works; AI actions need a valid key.
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", "/settings/ai")
				http.Error(w, a.t("aikey.need"), http.StatusConflict)
			} else {
				http.Redirect(w, r, "/settings/ai", http.StatusSeeOther)
			}
		case ack != "":
			h(w, r)
		case r.Header.Get("HX-Request") == "true":
			w.Header().Set("HX-Redirect", "/settings?need_ack=1")
			http.Error(w, a.t("msg.privacy.first"), http.StatusConflict)
		default:
			http.Redirect(w, r, "/settings?need_ack=1", http.StatusSeeOther)
		}
	}
}

// backupNow runs the hourly maintenance pass but always remakes today's backup (T10.20, T13.3); CSRF is checked by the middleware.
func (a *app) backupNow(w http.ResponseWriter, r *http.Request) {
	if a.settings.Maintenance == nil {
		http.NotFound(w, r)
		return
	}
	if _, err := a.settings.Maintenance.Run(r.Context(), time.Now(), true); err != nil {
		slog.Error("backup from settings", "error", err)
		a.renderSettings(w, r, http.StatusInternalServerError, a.t("msg.backup.failed", err))
		return
	}
	http.Redirect(w, r, "/settings?backup=made#backups", http.StatusSeeOther)
}

// downloadArchive builds the full ZIP backup (T22.7) in .app/work while no job runs, then sends it.
// A temp file, not the response, takes the write so a failure is an error page and not a cut-off download.
func (a *app) downloadArchive(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	rel := fmt.Sprintf(".app/work/archive-%d.zip", now.UnixNano())
	err := a.root.MkdirAll(".app/work", 0o700)
	if err == nil {
		err = a.whenIdle(r.Context(), func() error {
			f, err := a.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			err = archive.Write(r.Context(), f, a.settings.DB, a.root, now)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			return err
		})
	}
	defer a.root.Remove(rel)
	if errors.Is(err, domain.ErrScopeBusy) {
		a.renderSettings(w, r, http.StatusConflict, a.t("msg.archive.busy"))
		return
	}
	if err != nil {
		slog.Error("full backup from settings", "error", err)
		a.renderSettings(w, r, http.StatusInternalServerError, a.t("msg.backup.failed", err))
		return
	}
	f, err := a.root.Open(rel)
	if err != nil {
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	name := "learninghub-" + now.Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, now, f)
}

var (
	// ErrAccountNotEmpty refuses importing a local backup into an account that already has topics (FR-57).
	ErrAccountNotEmpty = errors.New("account already has topics")
	// ErrNoDisk refuses importing when free disk space is below the safety margin (FR-58).
	ErrNoDisk = errors.New("not enough free disk space")
)

// importArchive replaces an empty server account with an uploaded local backup ZIP (FR-57..FR-61).
func (a *app) importArchive(w http.ResponseWriter, r *http.Request) {
	f, _, err := r.FormFile("file")
	if err != nil {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("settings.import.missing"))
		return
	}
	defer f.Close()
	swapped, err := a.sm.Import(r.Context(), UserID(r), f)
	if err == nil {
		http.Redirect(w, r, "/topics", http.StatusSeeOther)
		return
	}
	slog.Error("importing backup", "user", UserID(r), "error", err)
	if swapped { // the old tenant was already closed; let the next request reopen it
		http.Redirect(w, r, "/settings?import=failed#backups", http.StatusSeeOther)
		return
	}
	switch {
	case errors.Is(err, ErrAccountNotEmpty):
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("settings.import.not_empty"))
	case errors.Is(err, domain.ErrScopeBusy):
		a.renderSettings(w, r, http.StatusConflict, a.t("settings.import.busy"))
	case errors.Is(err, archive.ErrTooLarge):
		a.renderSettings(w, r, http.StatusRequestEntityTooLarge, a.t("settings.import.too_large"))
	case errors.Is(err, ErrNoDisk):
		a.renderSettings(w, r, http.StatusInsufficientStorage, a.t("settings.import.no_space"))
	default:
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("settings.import.invalid"))
	}
}

// downloadBackup serves one file of .app/backup; only names backup itself gives are accepted, so no path reaches the disk.
func (a *app) downloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if a.settings.Maintenance == nil || !maintenance.IsBackupName(name) {
		http.Error(w, a.t("msg.backup.bad_name"), http.StatusBadRequest)
		return
	}
	rel := maintenance.BackupRel(name)
	if info, err := a.root.Lstat(rel); err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := a.root.Open(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// profileMax bounds profile.md as edited on /settings (T18.5).
const profileMax = 16 << 10

// readProfile returns profile.md and the SHA-256 the settings form echoes back; a missing file is empty.
func (a *app) readProfile() ([]byte, string, error) {
	b, err := a.root.ReadFile("profile.md")
	if errors.Is(err, fs.ErrNotExist) {
		b, err = nil, nil
	}
	return b, fsx.HashBytes(b), err
}

// saveProfile replaces profile.md (§16.4): the old bytes go first to .app/profile-history with
// WriteNew, then profile.md is replaced atomically. Jobs read it at start, so no restart is needed.
func (a *app) saveProfile(w http.ResponseWriter, r *http.Request) {
	text := []byte(strings.ReplaceAll(r.FormValue("profile"), "\r\n", "\n")) // browsers send CRLF from <textarea>
	if len(text) > profileMax || !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("msg.profile.invalid"))
		return
	}
	a.profileMu.Lock()
	defer a.profileMu.Unlock()
	cur, sha, err := a.readProfile()
	if err != nil {
		slog.Error("reading profile.md", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if r.FormValue("sha") != sha {
		a.renderSettings(w, r, http.StatusConflict, a.t("msg.profile.changed"))
		return
	}
	if bytes.Equal(bytes.ReplaceAll(cur, []byte("\r\n"), []byte("\n")), text) { // only line endings differ: not an edit (CR-126)
		http.Redirect(w, r, "/settings#profile", http.StatusSeeOther)
		return
	}
	if !a.admit(len(text)) {
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("editor.err.quota"))
		return
	}
	if cur != nil {
		if err := a.profileBackup(cur); err != nil {
			slog.Error("backing up profile.md", "error", err)
			a.renderSettings(w, r, http.StatusInternalServerError, a.t("msg.profile.backup_failed"))
			return
		}
	}
	if err := a.root.WriteAtomic("profile.md", text, 0o644); err != nil {
		slog.Error("writing profile.md", "error", err)
		a.renderSettings(w, r, http.StatusInternalServerError, a.t("msg.profile.save_failed"))
		return
	}
	http.Redirect(w, r, "/settings?profile=saved#profile", http.StatusSeeOther)
}

// admit asks the disk quota for size more bytes.
func (a *app) admit(size int) bool {
	return a.settings.Admit == nil || a.settings.Admit(int64(size)) == nil
}

// profileBackup writes cur to the first free .app/profile-history/profile.NNNN.md (the skills.backup pattern).
func (a *app) profileBackup(cur []byte) error {
	for n := 1; ; n++ {
		err := a.root.WriteNew(fmt.Sprintf(".app/profile-history/profile.%04d.md", n), cur, 0o644)
		if !errors.Is(err, fsx.ErrFileExists) {
			return err
		}
	}
}

// privacyText picks the notice text: the shared server stores data on the operator's machine (FR-18).
func (a *app) privacyText() string {
	if a.settings.Server {
		return a.t("msg.privacy.notice.server") + " " + a.keptText()
	}
	return a.t("msg.privacy.notice")
}

// keptText says how long server backups may still hold a closed account (FR-40).
func (a *app) keptText() string {
	return a.t("auth.close.kept", a.digits(strconv.Itoa(a.settings.BackupKeep)))
}
