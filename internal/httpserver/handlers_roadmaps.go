package httpserver

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"learninghub/internal/accounts"
	"log/slog"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/i18n"
	"learninghub/internal/jobs"
	"learninghub/internal/render"
	"learninghub/internal/roadmap"
	"learninghub/internal/services/library"
	"learninghub/internal/services/maintenance"
	"learninghub/internal/services/recall"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/services/syncsvc"
	"learninghub/internal/services/topics"
	"learninghub/internal/ui"
	"learninghub/skills"
)

type app struct {
	sm     *SecurityManager
	drafts *roadmaps.Service
	topics *topics.Service
	runner *jobs.Runner
	root   *fsx.Root
	sync   *syncsvc.Service
	pages  map[string]*template.Template
	md     *mdCache // rendered lesson/source/exercises/report files (T10.6)

	settings  Settings
	probeMu   sync.Mutex
	lastProbe *Doctor
	lastLive  *Live                         // also under probeMu
	liveMu    sync.Mutex                    // one live check at a time (TryLock)
	editMu    sync.Mutex                    // one answer save at a time: the history number and the replace are not interleaved
	addMu     sync.Mutex                    // one shared course is added at a time (T26.5)
	profileMu sync.Mutex                    // one profile.md save at a time, so the sha check and the write are not interleaved
	jalali    atomic.Bool                   // meta.calendar == "jalali" (O7); cached so localTime never queries per render
	loc       atomic.Pointer[time.Location] // meta.timezone; nil = none stored, or local mode (T24.10)
	zoneMu    sync.Mutex                    // one time zone save at a time, so loc ends as the stored one
	lang      atomic.Value                  // UI language (string): meta.ui_language, else config ui_language (T19.5)
}

// pageData is shared by all pages; each template uses the fields it needs.
type pageData struct {
	Title, CSRF, Error                   string
	BaseDir, DBPath                      string // /settings shows where the data and app.db live (T13.2)
	Page                                 string // template set name; marks the current nav link
	Account                              bool   // a signed-in server user: the nav shows sign-out
	KeyBanner                            bool   // server mode: no valid API key, so AI actions are off (FR-11)
	AskZone                              bool   // no time zone stored yet: app.js sends the browser's (T24.10)
	IsAdmin                              bool   // the nav links to /admin
	Admin                                *adminView
	Learner                              *learnerPage // /admin/users/{id} and below
	Audit                                []accounts.AuditRow
	AuditViews                           bool // Audit holds views of learners' work, not actions
	KeyInfo                              *accounts.APIKey
	Library                              []library.Course // shared courses: /library, and the link to it on /topics
	LibraryAgain                         int              // the one to confirm, because the user has its outline already
	CanShare                             bool             // /topics: an admin may publish their courses
	Share                                *shareView
	Anon                                 bool   // login, forgot and invite pages: no nav
	Token                                string // invite token
	Sessions                             []accounts.SessionInfo
	Kept                                 string // /account: how long backups outlive the account
	Server                               bool   // mode = "server": hides sync and skill upgrades
	CanOpen                              bool   // editor.command is set: show «باز کردن» (T6.6)
	EditFile, EditID, EditText, EditBack string // answer editor (T23.5)
	EditKey, EditBase                    string // browser draft key (CR-145); hash of the file the text started from (CR-146)
	EditUnsaved, EditConflict            bool   // EditText is not on disk; because EditOther was saved meanwhile
	EditOther                            string
	EditGo                               bool   // a .go file: Format button and EditErrors (T26.1)
	EditIndent                           string // what Tab types in a code file; "" = Tab moves on (T26.2)
	EditErrors                           []syntaxError
	EditOlds                             []editVersion // earlier versions, newest first (T26.3)
	EditOld                              *learnerText  // the one in ?old=; nil = none is open
	QuestionTitle                        string        // what the edited file answers (CR-147)
	Question                             template.HTML
	QuestionOpen                         bool
	Saved                                string // draft key of the answer just saved: the tab says so
	LoginEmail                           string // typed in a sign-in that failed (CR-155)
	LoginNext                            string // where to go after signing in, checked by safeNext
	TopicID                              int64

	Draft           *roadmaps.Draft
	Expires         string
	RuleValue       string
	Rules           []ruleOption
	Items           []*treeNode
	Included, Total int
	SuggestItems    bool
	Diff            *roadmaps.Diff
	Roadmaps        []roadmaps.RoadmapRef
	Drafts          []draftRow   // T22.15: unfinished imports on /roadmaps/new
	RoadmapID       int64        // re-import target preselected in the upload form
	AIRule, AILabel string       // T6.2 suggested rule as form value and label; "" = no suggestion
	AIApplied       bool         // the draft's rule is exactly the suggested one
	HasH2           bool         // the file has a level-2 heading, so the "level 2" hint applies
	Chapters        []chapterRow // chapters rule only: editable list instead of Items
	TreeCap         int          // >0: the ticked tree records exceed this cap and confirm will fail (R12)

	Query, Status       string
	Archived            bool // topic list: archived topics shown (T9.12)
	Statuses            []ruleOption
	Topics              []*topics.Node
	BusyTopics          []int64 // of Topics, those with a queued or running job (CR-150)
	Matched, TopicTotal int
	FirstRun            bool              // T22.14: no lesson yet, so /topics shows the three starting steps
	Resume              *topics.Resume    // T10.4: last opened topic; nil = none
	HasHistory          bool              // T22.13: show the "use my results" checkbox
	Step                *topics.Step      // T22.9: next action of an evaluated topic; nil = status decides
	Activity            []actDay          // T21.7: 12-week calendar on /review; nil = not loaded
	CardStats           []topics.CardStat // T20.4: last 30 days on /review; nil = no reviews
	Insights            *topics.Insights  // T21.3
	Review              *topics.Review    // T10.17: «برای مرور»; nil = nothing evaluated yet
	DueCards            []topics.DueTopic // T11.3: topics with due review cards
	DueDrills           []topics.DueTopic // T16.6: topics with due drills; nil with run_tests off
	DueTotal            int               // T18.3: due cards + drills, for «شروع مرور (N)»
	Next                *topics.DueItem   // T18.3: /review's current item; nil = done
	NextCard            *cardRow          // Next's card, rendered
	Left                topics.DueCounts  // due items left, Next included
	SessionSize         int               // T22.12
	SessionEnd          bool              // T22.12: /review stops at session_size with «continue»
	RevealTopic         int64             // topic of the drill answer /review reveals
	JobList             []*jobs.Info      // T20.6: /jobs rows
	JobFilter           jobs.Filter
	JobMore             bool
	JobKinds            []string
	JobStatuses         []string
	JobDetail           *jobs.Detail // T20.6: /jobs/{id}; nil on the list

	Panel     *topics.Panel
	Viewing   *topics.LessonVersion // lesson version shown; nil = none
	Lesson    template.HTML         // the chapter text on the source tab, sanitized by render.Markdown
	Parts     []lessonPart          // the lesson: HTML, pictures and questions
	TOC       []render.Heading      // level 2–3 headings of the lesson (T9.10)
	Job       *jobs.Info            // latest job of the topic; nil = none
	Notice    string                // job action feedback inside the job area
	Dirty     bool                  // CR-76: the job ended while the page holds unsent text; link to the result, no reload
	Section   string                // F-25: lesson-tab section (qa, recall, cards, drills) that shows the notice and job card
	Swap      bool                  // F-25: the section's job just ended; the poll re-renders that section in place
	Questions []qaRow               // T10.21: answered questions under the lesson, newest first
	QAMore    bool                  // T13.12: older questions were left out; ?qa=all shows them
	Note      topics.Note           // T21.5: the learner's current note; Note.SHA guards the save
	Recalls   []recall.Row          // T21.6: blank-page recalls, newest first
	NoteText  string                // the note box: Note.Text, or the rejected edit after an error
	Deck      *topics.Deck          // T11.3: cards of the current lesson; nil = not loaded
	Cards     []cardRow             // T11.3: due cards, rendered
	RunTests  bool                  // T16.5: evaluation.run_tests; off hides «پیش‌بینی خروجی»
	GoTopic   bool                  // F-26: a current Go exercise exists, so drills (or a project) may be built
	Drills    *topics.DrillSet      // T16.5: nil = not loaded
	Reveal    *drillReveal          // T16.5: the answer in ?answer=; nil = none
	Project   *projectView          // T19.4: latest chapter project; nil = none

	Tab         string // "" (lesson) | "source" | "exercises" | "answers" | "reports" | "suggestions" | "project"
	Sets        []topics.SetVersion
	Set         *topics.SetVersion // set shown; nil = none
	Exercises   []exerciseRow
	SetMinutes  int           // sum of the shown exercises' estimated_minutes (T21.9)
	ExercisesMD template.HTML // sanitized by render.Markdown
	Answered    int           // answers tab: exercises whose file holds an answer (answered or changed)
	CountMin    int
	CountMax    int
	MaxQuestion int // T10.21: textarea maxlength

	Attempts     []topics.Attempt
	Attempt      *topics.Attempt // attempt shown; nil = none
	AttemptItems []topics.AttemptItem
	ReportItem   *topics.AttemptItem // exercise whose report is shown; nil = none
	ReportMD     template.HTML       // sanitized by render.Markdown

	Suggestions []topics.Suggestion

	Sync *syncsvc.Run // latest scan; nil = none

	Doctor              *Doctor
	Adapter, Model      string
	ModelChoices        []string // the current tool's models from the last doctor; nil hides the picker (T18.2)
	ModelPicked         bool     // the model comes from meta (settings page), not config.toml
	Live                *Live
	Profile, ProfileSHA string // settings: profile.md and the SHA-256 its form echoes (T18.5)
	ProfileSaved        bool
	SkipPermissions     bool                    // settings: agy runs with --dangerously-skip-permissions
	Adapters            []string                // selectable AI tools on the settings page
	Privacy, PrivacyAck string                  // notice text; RFC3339 time of acknowledgement or ""
	Timezone            string                  // settings, server mode: the user's IANA zone; "" = none stored
	Jalali              bool                    // calendar display option (O7)
	MergeFrom           []topics.MergeCandidate // archived topics this empty topic can hand its place to (T11.2)
	NeedAck             bool                    // settings: reached via the first-run gate (T9.7)
	SkillUpdates        []skills.Update         // settings: installed skills older than the embedded ones (§13.2)
	Usage               []jobs.UsageRow         // settings: token totals of the last 30 days by job kind and tool (T10.19)
	TokensToday         int64                   // settings: tokens since local midnight, shown when TokenBudget > 0 (T17.2)
	TokenBudget         int64
	Storage             *storageView         // settings: nil hides it (FR-29)
	Backups             []maintenance.Backup // settings: newest first (T10.20)
	BackupsOn           bool                 // settings: the backups section is shown
	BackupNote          string               // settings: result of «پشتیبان‌گیری الان»
	CanImport           bool                 // server mode: account is empty, so local backup import is offered (FR-57)
	ImportLimit         int64                // max ZIP upload size in bytes (FR-58)
	Batch               *batchView           // batch page (T17.3)
}

type ruleOption struct {
	Value, Label string
	Selected     bool
}

// chapterRow is one chapter in the preview; its form fields rebuild the chapters rule (§12.4).
type chapterRow struct {
	N, Line, EndLine int // N is 1-based and is the merge value
	Depth            int // tree rule: number of ticked-or-not ancestor records, for indentation (§13.6)
	Title, Key       string
	Included, Last   bool
}

// treeNode is a group or a topic in the preview tree, in document order.
type treeNode struct {
	IsGroup  bool
	Title    string
	Key      string
	Included bool
	Outline  string
	Items    []*treeNode
}

func newApp(sm *SecurityManager, drafts *roadmaps.Service, topicList *topics.Service, runner *jobs.Runner, root *fsx.Root, settings Settings) *app {
	a := &app{sm: sm, drafts: drafts, topics: topicList, runner: runner, root: root, settings: settings, pages: map[string]*template.Template{},
		sync: &syncsvc.Service{DB: settings.DB, Root: root},
		md:   &mdCache{root: root, max: cmp.Or(settings.MaxViewBytes, 1<<20), entries: map[mdKey]rendered{}}}
	funcs := template.FuncMap{
		"icon":          ui.Icon,
		"statusLabel":   func(s string) string { return a.label("label.status", s) },
		"jobStatus":     func(s string) string { return a.label("label.job_status", s) },
		"jobPhase":      func(s string) string { return cmp.Or(a.label("label.job_phase", s), s) }, // unknown: shown as stored
		"stepStatus":    func(s string) string { return cmp.Or(a.label("label.step_status", s), s) },
		"prev":          func(n int) int { return n - 1 },
		"nextp":         func(n int) int { return n + 1 },
		"jobKind":       func(s string) string { return a.label("label.job_kind", s) },
		"aiMessage":     func(code string) string { return ai.Message(a.uiLang(), code) },
		"accountStatus": func(s string) string { return a.label("label.account", s) },
		"keyState":      func(s string) string { return a.label("label.key", s) },
		"auditAction":   func(s string) string { return a.label("admin.do", s) },
		"jobText":       a.jobText,
		"jobWait":       a.jobWait,
		"uploadLimit":   func() string { return faSize(a.uiLang(), a.drafts.MaxBytes) },
		"size":          func(n int64) string { return faSize(a.uiLang(), int(n)) },
		"base":          path.Base,
		"answerLabel":   func(s string) string { return a.label("label.answer", s) },
		"exType":        func(s string) string { return a.label("label.extype", s) },
		"difficulty":    func(s string) string { return a.label("label.difficulty", s) },
		"itemStatus":    func(s string) string { return a.label("label.item", s) },
		"evalMode":      func(s string) string { return a.label("label.mode", s) },
		"num":           func(f float64) string { return a.digits(strconv.FormatFloat(f, 'f', 2, 64)) },
		"pct":           func(n, d int) string { return a.digits(fmt.Sprintf("%d%%", (n*100+d/2)/d)) }, // d > 0: only called with Reviews > 0
		"fa":            func(v any) string { return a.digits(fmt.Sprint(v)) },                         // display counts only; ids, paths and attribute values stay Latin
		"localTime":     func(s string) string { return localTime(a.uiLang(), s, a.jalali.Load(), a.zone()) },
		"inZone":        func(t time.Time) time.Time { return t.In(a.zone()) },
		"localDate": func(s string) string { // a stored YYYY-MM-DD (T21.9); unparsable is shown as is
			if d, err := time.Parse(time.DateOnly, s); err == nil {
				return localDate(a.uiLang(), d, a.jalali.Load())
			}
			return s
		},
		"faDuration":    func(d time.Duration) string { return faDuration(a.uiLang(), d) },
		"sugKind":       func(s string) string { return a.label("label.sug_kind", s) },
		"sugStatus":     func(s string) string { return a.label("label.sug_status", s) },
		"fileKind":      func(s string) string { return a.label("label.file", s) },
		"scoreTrend":    scoreTrend,
		"errorType":     func(s string) string { return cmp.Or(a.label("label.error", s), s) },
		"categoryLabel": func(s string) string { return cmp.Or(a.label("label.category", s), s) },
		"t":             a.t,
		"th":            func(key string, args ...any) template.HTML { return i18n.HTML(a.uiLang(), key, args...) },
		"lang":          a.uiLang,
		"dir":           func() string { return i18n.Dir(a.uiLang()) },
		"contentDir":    func() string { return i18n.ContentDir(cmp.Or(settings.ContentLanguage, "fa")) },
		"contentName":   func(s string) string { return cmp.Or(a.label("label.content_language", s), s) },
		"contentLang":   func() string { return cmp.Or(settings.ContentLanguage, "fa") },
		"activeDays": func(g []actDay) int {
			n := 0
			for _, d := range g {
				if d.Level > 0 {
					n++
				}
			}
			return n
		},
		"jsCatalog": func() map[string]string { return i18n.JS(a.uiLang()) },
		"item": func(topicID int64, csrf, ret string, x any) itemData {
			return itemData{TopicID: topicID, CSRF: csrf, Return: ret, X: x}
		},
	}
	for _, p := range []string{"new", "draft", "topics", "topic", "settings", "sync", "batch", "review", "insights", "jobs", "login", "forgot", "invite", "account", "aikey", "editor", "admin", "adminuser", "admincourse", "admintopic", "audit", "library"} {
		a.pages[p] = template.Must(template.New(p).Funcs(funcs).ParseFS(ui.FS, "templates/layout.html", "templates/items.html", "templates/"+p+".html"))
	}
	var cal string
	if err := settings.DB.Reader().QueryRow(`SELECT value FROM meta WHERE key = 'calendar'`).Scan(&cal); err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("reading calendar preference", "error", err) // display only: fall back to Gregorian
	}
	a.jalali.Store(cal == "jalali")
	lang := cmp.Or(settings.UILanguage, i18n.Default)
	var saved string
	if err := settings.DB.Reader().QueryRow(`SELECT value FROM meta WHERE key = 'ui_language'`).Scan(&saved); err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("reading ui_language", "error", err) // display only: fall back to config
	}
	if i18n.Valid(saved) {
		lang = saved
	}
	a.lang.Store(lang)
	if settings.Server {
		a.loc.Store(savedZone(context.Background(), settings.DB))
	}
	topicList.Zone = a.zone
	return a
}

// uiLang is the interface language every template and message uses (T19.5).
func (a *app) uiLang() string { return a.lang.Load().(string) }

// t is i18n.T in the current interface language.
func (a *app) t(key string, args ...any) string { return i18n.T(a.uiLang(), key, args...) }

// label is the catalog entry prefix.v for a stored value (status, kind, …); "" when the catalog
// does not know v, as the old label maps returned.
func (a *app) label(prefix, v string) string {
	if k := prefix + "." + v; i18n.Has(k) {
		return a.t(k)
	}
	return ""
}

// digits shows a number in the interface language: Persian digits in fa, Latin otherwise.
func (a *app) digits(s string) string { return digits(a.uiLang(), s) }

// render executes into a buffer first so a template error never sends a half page.
func (a *app) render(w http.ResponseWriter, status int, page, name string, d *pageData) {
	d.CSRF, d.Account = a.sm.csrfFor(w)
	d.IsAdmin = isAdmin(w)
	d.Page, d.Server = page, a.settings.Server
	d.KeyBanner = a.keyMissing()
	d.AskZone = d.Server && d.Account && a.loc.Load() == nil
	for _, p := range d.Parts {
		if p.Question != nil {
			p.Question.CSRF = d.CSRF
		}
	}
	var buf bytes.Buffer
	if err := a.pages[page].ExecuteTemplate(&buf, name, d); err != nil {
		slog.Error("rendering template", "page", page, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// renderNew shows the upload form with the re-import picker.
func (a *app) renderNew(w http.ResponseWriter, r *http.Request, status int, msg string) {
	list, err := a.drafts.Roadmaps(r.Context())
	if err != nil {
		slog.Error("listing roadmaps", "error", err)
	}
	drafts, err := a.drafts.List(r.Context())
	if err != nil {
		slog.Error("listing drafts", "error", err)
	}
	rows := make([]draftRow, len(drafts))
	for i, d := range drafts {
		rows[i] = draftRow{ID: d.ID, Name: d.SourceName, Reimport: d.RoadmapID != 0,
			Expires: a.digits(d.ExpiresAt.In(a.zone()).Format("2006-01-02 15:04"))}
	}
	rid, _ := strconv.ParseInt(r.FormValue("roadmap_id"), 10, 64)
	a.render(w, status, "new", "layout", &pageData{Title: a.t("msg.title.new"), Error: msg, Roadmaps: list, RoadmapID: rid, Drafts: rows})
}

// draftRow is one unfinished import listed on /roadmaps/new (T22.15).
type draftRow struct {
	ID, Name, Expires string
	Reimport          bool
}

// discardDraft deletes an unfinished import after stopping its analysis (T22.15).
func (a *app) discardDraft(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.FormValue("confirm") != "1" {
		a.renderNew(w, r, http.StatusConflict, a.t("msg.draft.need_confirm"))
		return
	}
	if _, err := a.cancelAnalysis(r.Context(), id); err != nil {
		slog.Error("canceling draft analysis", "draft", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	err := a.drafts.Discard(r.Context(), id)
	switch {
	case errors.Is(err, roadmaps.ErrDraftNotFound):
		a.renderNew(w, r, http.StatusNotFound, a.t("msg.draft.gone"))
	case err != nil:
		slog.Error("discarding draft", "draft", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, "/roadmaps/new", http.StatusSeeOther)
	}
}

// cancelAnalysis cancels the draft's queued or running AI job, if any (T22.15). late: the job was already
// writing its suggestion, which then lands. Once it returns with late false, no AI result can be committed.
func (a *app) cancelAnalysis(ctx context.Context, id string) (late bool, err error) {
	j, err := a.runner.Latest(ctx, roadmaps.DraftScope(id), "")
	if err != nil || j == nil || !j.Active() {
		return false, err
	}
	late, err = a.runner.Cancel(ctx, j.ID)
	if errors.Is(err, domain.ErrInvalidState) { // it finished meanwhile
		return false, nil
	}
	return late, err
}

// cancelDraftJob is «لغو تحلیل»; a canceled analysis can be asked for again.
func (a *app) cancelDraftJob(w http.ResponseWriter, r *http.Request) {
	d := a.loadDraft(w, r)
	if d == nil {
		return
	}
	late, err := a.cancelAnalysis(r.Context(), d.ID)
	if err != nil {
		slog.Error("canceling draft analysis", "draft", d.ID, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/roadmaps/drafts/"+d.ID, http.StatusSeeOther)
		return
	}
	notice := ""
	if late {
		notice = a.t("msg.draft.cancel_late")
	}
	a.renderDraftAI(w, r, http.StatusOK, d, notice)
}

func (a *app) newRoadmap(w http.ResponseWriter, r *http.Request) {
	a.renderNew(w, r, http.StatusOK, "")
}

func (a *app) createDraft(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string) { a.renderNew(w, r, status, msg) }
	file, hdr, err := r.FormFile("file")
	text := r.FormValue("text") // T22.14: pasted text is an alternative to the file, with the same limits
	var name string
	var content []byte
	switch {
	case err == nil && strings.TrimSpace(text) != "":
		file.Close()
		fail(http.StatusUnprocessableEntity, a.t("msg.upload.both"))
		return
	case err == nil:
		defer file.Close()
		name = hdr.Filename
		content, err = io.ReadAll(io.LimitReader(file, int64(a.drafts.MaxBytes)+1))
		if err != nil {
			fail(http.StatusBadRequest, a.t("msg.upload.read_failed"))
			return
		}
	case strings.TrimSpace(text) != "":
		name, content = "pasted.md", []byte(text)
	default:
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(http.StatusRequestEntityTooLarge, a.t("msg.upload.too_large", faSize(a.uiLang(), a.drafts.MaxBytes)))
			return
		}
		fail(http.StatusBadRequest, a.t("msg.upload.none"))
		return
	}
	a.saveDraft(w, r, name, content)
}

// sampleDraft opens the built-in sample roadmap in the normal preview; nothing is recorded before confirm.
func (a *app) sampleDraft(w http.ResponseWriter, r *http.Request) {
	content, err := ui.FS.ReadFile("samples/go." + a.uiLang() + ".md")
	if err != nil {
		content, err = ui.FS.ReadFile("samples/go.en.md")
	}
	if err != nil {
		slog.Error("reading sample roadmap", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.saveDraft(w, r, "go.md", content)
}

func (a *app) saveDraft(w http.ResponseWriter, r *http.Request, name string, content []byte) {
	fail := func(status int, msg string) { a.renderNew(w, r, status, msg) }
	var err error
	var id string
	if v := r.FormValue("roadmap_id"); v != "" {
		rid, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || rid <= 0 {
			fail(http.StatusUnprocessableEntity, a.t("msg.roadmap.invalid"))
			return
		}
		id, err = a.drafts.CreateReimport(r.Context(), rid, name, content)
	} else {
		id, err = a.drafts.CreateDraft(r.Context(), name, content)
	}
	switch {
	case errors.Is(err, roadmaps.ErrTooLarge):
		fail(http.StatusRequestEntityTooLarge, a.t("msg.upload.too_large", faSize(a.uiLang(), a.drafts.MaxBytes)))
	case errors.Is(err, roadmaps.ErrNoRoadmap):
		fail(http.StatusUnprocessableEntity, a.t("msg.roadmap.missing"))
	case errors.Is(err, roadmaps.ErrInvalidSource):
		fail(http.StatusUnprocessableEntity, a.t("msg.upload.format"))
	case errors.Is(err, domain.ErrQuota):
		fail(http.StatusUnprocessableEntity, a.t("editor.err.quota"))
	case err != nil:
		slog.Error("creating draft", "error", err)
		fail(http.StatusInternalServerError, a.t("msg.draft.create_failed"))
	default:
		a.autoDetect(r, id)
		http.Redirect(w, r, "/roadmaps/drafts/"+id, http.StatusSeeOther)
	}
}

// autoDetect queues chapter_detect right after upload or re-import (§13.2). Without the privacy
// acknowledgement nothing is sent; the preview then offers the no-AI path (§13.3).
func (a *app) autoDetect(r *http.Request, id string) {
	ctx := r.Context()
	ack, err := a.privacyAck(ctx)
	if err != nil || ack == "" {
		if err != nil {
			slog.Error("reading privacy_ack", "error", err)
		}
		return
	}
	d, err := a.drafts.Draft(ctx, id)
	if err == nil {
		err = a.queueDraftJob(r, d, domain.JobKindChapterDetect)
	}
	if err != nil {
		slog.Error("queueing chapter detection", "draft", id, "error", err)
	}
}

// loadDraft writes the error response itself and returns nil when the draft is unavailable.
func (a *app) loadDraft(w http.ResponseWriter, r *http.Request) *roadmaps.Draft {
	return a.loadDraftWith(w, r, a.drafts.Draft)
}

func (a *app) loadDraftWith(w http.ResponseWriter, r *http.Request, load func(context.Context, string) (*roadmaps.Draft, error)) *roadmaps.Draft {
	d, err := load(r.Context(), r.PathValue("id"))
	if errors.Is(err, roadmaps.ErrDraftNotFound) {
		a.renderNew(w, r, http.StatusNotFound, a.t("msg.draft.expired_upload"))
		return nil
	}
	if err != nil {
		slog.Error("loading draft", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return nil
	}
	return d
}

func (a *app) showDraft(w http.ResponseWriter, r *http.Request) {
	if d := a.loadDraft(w, r); d != nil {
		a.renderDraft(w, r, http.StatusOK, d, "")
	}
}

// formChoice reads the submitted #draft-form as a selection under rule value.
func formChoice(r *http.Request, d *roadmaps.Draft, value string) (roadmaps.Choice, error) {
	shown := value == r.FormValue("shown_rule")
	var rule roadmap.Rule
	ok := false
	switch value {
	case "ai": // apply the stored AI suggestion as is
		if d.AI != nil {
			rule, ok = d.AI.Rule, true
		}
	case string(roadmap.RuleChapters):
		rule, ok = formChapters(r)
	case string(roadmap.RuleTree): // keep the applied heading list; otherwise every heading (no AI)
		rule, ok = roadmap.Rule{Kind: roadmap.RuleTree}, true
		if d.Choice.Rule.Kind == roadmap.RuleTree {
			rule = d.Choice.Rule
		}
		if shown && len(r.Form["ch_line"]) > 0 { // the rows carry the edited titles
			edited, valid := formTree(r)
			// Untouched rows keep the rule: a heading with an empty or very long title is fine until it is listed.
			if !valid || !sameRows(d, rule, edited.Chapters) {
				rule, ok = edited, valid
			}
		}
	default:
		rule, ok = parseRule(value)
	}
	if !ok {
		return roadmaps.Choice{}, errors.New("bad rule")
	}
	c := roadmaps.Choice{Rule: rule}
	// Ticks belong to the rule they were shown under; a rule change starts with everything ticked.
	if shown {
		sel, err := d.Preview(c)
		if err != nil {
			return roadmaps.Choice{}, err
		}
		ticked := map[string]bool{}
		for _, k := range r.Form["include"] {
			ticked[k] = true
		}
		for _, t := range sel.Topics {
			if !ticked[t.StableKey] {
				c.Excluded = append(c.Excluded, t.StableKey)
			}
		}
	}
	return c, nil
}

// sameRows reports whether rows are exactly what the preview shows for rule.
func sameRows(d *roadmaps.Draft, rule roadmap.Rule, rows []roadmap.Chapter) bool {
	sel, err := d.Preview(roadmaps.Choice{Rule: rule})
	return err == nil && slices.EqualFunc(sel.Topics, rows, func(t roadmap.Topic, c roadmap.Chapter) bool {
		return t.Line == c.Line && strings.TrimSpace(t.Title) == c.Title
	})
}

// saveFormTitle stores the roadmap title sent with #draft-form (T7.2); on re-import it counts only when
// "replace" is ticked. It writes the error response itself and then returns false.
func (a *app) saveFormTitle(w http.ResponseWriter, r *http.Request, d *roadmaps.Draft) bool {
	title := r.FormValue("title")
	if _, ok := r.Form["title"]; !ok {
		return true
	}
	if d.RoadmapID != 0 && r.FormValue("replace_title") != "1" {
		title = ""
	}
	err := a.drafts.SetTitle(r.Context(), d, title)
	if errors.Is(err, roadmaps.ErrDraftNotFound) {
		a.renderNew(w, r, http.StatusNotFound, a.t("msg.draft.gone"))
	} else if err != nil {
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.t("msg.draft.title_long", roadmaps.MaxTitleRunes))
	}
	return err == nil
}

// treeRule is every heading as a record, keeping the titles of d's chapters (edited ones included).
func treeRule(d *roadmaps.Draft) (roadmap.Rule, error) {
	rule := roadmap.Rule{Kind: roadmap.RuleTree}
	if d.Choice.Rule.Kind != roadmap.RuleChapters {
		return rule, nil
	}
	sel, err := d.Preview(roadmaps.Choice{Rule: rule})
	if err != nil {
		return rule, err
	}
	titles := map[int]string{}
	for _, c := range d.Choice.Rule.Chapters {
		titles[c.Line] = c.Title
	}
	var rows []roadmap.Chapter
	for _, t := range sel.Topics {
		rows = append(rows, roadmap.Chapter{Line: t.Line, Title: cmp.Or(titles[t.Line], t.Title)})
	}
	if !sameRows(d, rule, rows) {
		rule.Chapters = rows
	}
	return rule, nil
}

func (a *app) updateSelection(w http.ResponseWriter, r *http.Request) {
	d := a.loadDraft(w, r)
	if d == nil {
		return
	}
	// A full submit reloads the page, so the typed roadmap title is kept too; an htmx swap leaves its field alone.
	if r.Header.Get("HX-Request") != "true" && !a.saveFormTitle(w, r, d) {
		return
	}
	value := r.FormValue("rule")
	c, err := formChoice(r, d, value)
	if err != nil {
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, selectionError(err, a.t("msg.draft.bad_rule")))
		return
	}
	if err := a.drafts.SetChoice(r.Context(), d, c); err != nil {
		if errors.Is(err, roadmaps.ErrDraftNotFound) {
			http.Error(w, a.t("msg.draft.expired"), http.StatusNotFound)
			return
		}
		slog.Error("saving draft selection", "error", err)
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, selectionError(err, a.t("msg.draft.save_failed")))
		return
	}
	// A chapter suggestion also carries a title; it fills the title field of a first import only (§12.5).
	if value == "ai" && d.RoadmapID == 0 && d.AI.Title != "" {
		if err := a.drafts.SetTitle(r.Context(), d, d.AI.Title); err != nil {
			slog.Error("saving suggested title", "error", err)
			a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.t("msg.draft.title_failed"))
			return
		}
	}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/roadmaps/drafts/"+d.ID, http.StatusSeeOther)
		return
	}
	a.renderDraft(w, r, http.StatusOK, d, "")
}

func (a *app) confirmDraft(w http.ResponseWriter, r *http.Request) {
	d := a.loadDraft(w, r)
	if d == nil {
		return
	}
	// Section 7: sensitive actions need the explicit confirm parameter on the server too.
	if r.FormValue("confirm") != "1" {
		a.renderDraft(w, r, http.StatusConflict, d, a.t("msg.draft.need_confirm"))
		return
	}
	// §13.3: confirm only after the AI suggestion, or when the user explicitly chose «ادامه بدون AI».
	// That choice stops a running analysis first (T22.15): the learner's choice wins over a late result.
	noAI := r.FormValue("no_ai") == "1"
	j, err := a.runner.Latest(r.Context(), roadmaps.DraftScope(d.ID), "")
	if err != nil {
		slog.Error("loading draft job", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if j != nil && j.Active() {
		late := true
		if noAI {
			if late, err = a.cancelAnalysis(r.Context(), d.ID); err != nil {
				slog.Error("canceling draft analysis", "draft", d.ID, "error", err)
				http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
				return
			}
		}
		if late { // a result being written may still change the selection: confirm after it lands
			a.renderDraft(w, r, http.StatusConflict, d, a.t("msg.draft.detecting"))
			return
		}
	}
	if d.AI == nil && !noAI {
		a.renderDraft(w, r, http.StatusConflict, d, a.t("msg.draft.ai_pending"))
		return
	}
	if !a.saveFormTitle(w, r, d) {
		return
	}
	save := func(c roadmaps.Choice, err error) bool {
		if err == nil {
			err = a.drafts.SetChoice(r.Context(), d, c)
		}
		if errors.Is(err, roadmaps.ErrDraftNotFound) {
			a.renderNew(w, r, http.StatusNotFound, a.t("msg.draft.gone"))
		} else if err != nil {
			slog.Warn("saving draft selection on confirm", "error", err)
			a.renderDraft(w, r, http.StatusUnprocessableEntity, d, selectionError(err, a.t("msg.draft.save_failed")))
		}
		return err == nil
	}
	// CR-81: the form carries titles and ticks that were not saved yet. They are read under the rule they
	// were shown with: a rule picked but not applied (no JavaScript) was never previewed.
	if shown := r.FormValue("shown_rule"); shown != "" && !save(formChoice(r, d, shown)) {
		return
	}
	// The «ادامه بدون AI» button imports with every heading as a record (I10); ticks under tree are kept.
	// Its rule=tree is in the URL, next to the form's own rule field.
	if noAI && slices.Contains(r.Form["rule"], string(roadmap.RuleTree)) && d.Choice.Rule.Kind != roadmap.RuleTree {
		rule, err := treeRule(d)
		if !save(roadmaps.Choice{Rule: rule}, err) {
			return
		}
	}
	// T11.2: «همان موضوع است» ticks arrive as link=newKey=oldKey; the service checks they pair New with Gone.
	links := map[string]string{}
	for _, v := range r.Form["link"] {
		newKey, oldKey, ok := strings.Cut(v, "=")
		if _, dup := links[newKey]; !ok || newKey == "" || oldKey == "" || dup {
			a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.t("msg.draft.bad_link"))
			return
		}
		links[newKey] = oldKey
	}
	_, _, err = a.drafts.ConfirmLinked(r.Context(), d.ID, links)
	switch {
	case errors.Is(err, roadmaps.ErrBadLink):
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.t("msg.draft.link_once"))
	case errors.Is(err, roadmaps.ErrNothingSelected):
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.t("msg.draft.none"))
	case errors.Is(err, roadmaps.ErrTooManyTopics):
		a.renderDraft(w, r, http.StatusUnprocessableEntity, d, a.digits(a.t("msg.draft.tree_cap", a.drafts.TreeCap)))
	case errors.Is(err, roadmaps.ErrDraftNotFound):
		a.renderNew(w, r, http.StatusNotFound, a.t("msg.draft.gone"))
	case err != nil:
		slog.Error("confirming draft", "error", err)
		a.renderDraft(w, r, http.StatusInternalServerError, d, a.t("msg.commit_failed"))
	default:
		http.Redirect(w, r, "/topics", http.StatusSeeOther)
	}
}

// renderDraft serves the full page, or only the form fragment for htmx requests.
func (a *app) renderDraft(w http.ResponseWriter, r *http.Request, status int, d *roadmaps.Draft, errMsg string) {
	sel, err := d.Preview(d.Choice)
	if err != nil {
		slog.Error("previewing draft", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	excluded := map[string]bool{}
	for _, k := range d.Choice.Excluded {
		excluded[k] = true
	}
	// A refused form was not saved: show its ticks and titles again, not the stored ones (CR-81).
	refused := errMsg != "" && r.FormValue("shown_rule") == ruleValue(d.Choice.Rule)
	if refused {
		for _, t := range sel.Topics {
			excluded[t.StableKey] = !slices.Contains(r.Form["include"], t.StableKey)
		}
	}
	items, included := buildTree(sel, excluded)
	diff, err := a.drafts.Diff(r.Context(), d)
	if err != nil {
		slog.Error("diffing draft", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	var chapters []chapterRow
	if d.Choice.Rule.Kind == roadmap.RuleTree {
		depth := make([]int, len(sel.Topics))
		for i, t := range sel.Topics {
			if t.Parent >= 0 {
				depth[i] = depth[t.Parent] + 1
			}
			chapters = append(chapters, chapterRow{N: i + 1, Line: t.Line, EndLine: t.EndLine, Title: t.Title, Key: t.StableKey,
				Depth: min(depth[i], 5), Included: !excluded[t.StableKey]})
		}
	}
	if d.Choice.Rule.Kind == roadmap.RuleChapters {
		key := map[int]string{}
		for _, t := range sel.Topics {
			key[t.Line] = t.StableKey
		}
		for i, c := range d.Choice.Rule.Chapters {
			k := key[c.Line]
			chapters = append(chapters, chapterRow{N: i + 1, Line: c.Line, EndLine: c.EndLine, Title: c.Title, Key: k,
				Included: !excluded[k], Last: i == len(d.Choice.Rule.Chapters)-1})
		}
	}
	if titles := r.Form["ch_title"]; refused {
		for i := range chapters {
			if j := slices.Index(r.Form["ch_line"], strconv.Itoa(chapters[i].Line)); j >= 0 && j < len(titles) {
				chapters[i].Title = titles[j]
			}
		}
	}
	if diff != nil && len(r.Form["link"]) > 0 {
		c := *diff // Diff is cached: never write to the shared one
		c.New = slices.Clone(c.New)
		diff = &c
		for i, n := range diff.New {
			diff.New[i].Linked = n.GuessKey != "" && slices.Contains(r.Form["link"], n.Key+"="+n.GuessKey)
		}
	}
	value := ruleValue(d.Choice.Rule)
	data := &pageData{
		Chapters:     chapters,
		Title:        a.t("msg.title.draft"),
		Error:        errMsg,
		Draft:        d,
		Expires:      a.digits(d.ExpiresAt.In(a.zone()).Format("2006-01-02 15:04")),
		RuleValue:    value,
		Rules:        a.ruleOptions(value),
		Items:        items,
		Included:     included,
		Total:        len(sel.Topics),
		SuggestItems: len(sel.Topics) == 0 && d.Choice.Rule.Kind != roadmap.RuleItems,
		Diff:         diff,
	}
	if d.Choice.Rule.Kind == roadmap.RuleTree && included > a.drafts.TreeCap {
		data.TreeCap = a.drafts.TreeCap
	}
	if err := a.draftAI(r, d, data); err != nil {
		slog.Error("loading draft analysis", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	name := "layout"
	if r.Header.Get("HX-Request") == "true" {
		name = "draft-selection"
	}
	a.render(w, status, "draft", name, data)
}

// draftAI fills the AI-suggestion section: the suggestion and the draft's latest analysis job.
func (a *app) draftAI(r *http.Request, d *roadmaps.Draft, data *pageData) error {
	data.Draft, data.RuleValue = d, ruleValue(d.Choice.Rule)
	if d.AI != nil {
		data.AIRule = ruleValue(d.AI.Rule)
		data.AIApplied = reflect.DeepEqual(d.AI.Rule, d.Choice.Rule)
		for _, o := range a.ruleOptions(data.AIRule) {
			if o.Selected {
				data.AILabel = o.Label
			}
		}
		if k := d.AI.Rule.Kind; k == roadmap.RuleChapters || k == roadmap.RuleTree {
			data.AILabel = a.digits(a.t("msg.draft.chapters", len(d.AI.Rule.Chapters)))
		}
	}
	ack, err := a.privacyAck(r.Context())
	if err != nil {
		return err
	}
	data.PrivacyAck = ack
	// Both draft jobs share the scope, so the latest of either kind is the one to show.
	if data.Job, err = a.runner.Latest(r.Context(), roadmaps.DraftScope(d.ID), ""); err != nil {
		return err
	}
	// The hint shows only without an active job; skipping the parse keeps the 2s poll cheap (T13.10).
	if data.Job == nil || !data.Job.Active() {
		data.HasH2 = hasLevel(roadmap.Parse(d.Content), 2)
	}
	return nil
}

// renderDraftAI serves only the AI-suggestion section (htmx swap and polling).
func (a *app) renderDraftAI(w http.ResponseWriter, r *http.Request, status int, d *roadmaps.Draft, notice string) {
	data := &pageData{Notice: notice}
	if err := a.draftAI(r, d, data); err != nil {
		slog.Error("loading draft analysis", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.render(w, status, "draft", "draft-ai", data)
}

// draftAIStatus is polled every 2s while the analysis runs; once it ends the page reloads
// to show the result, or gets a link to it when it holds unsaved text (dirty=1, CR-76).
func (a *app) draftAIStatus(w http.ResponseWriter, r *http.Request) {
	poll := r.URL.Query().Get("poll") == "1"
	load := a.drafts.Draft
	if poll { // a finished job reloads the page, so the content-only H2 hint is never seen here (T13.10)
		load = a.drafts.DraftMeta
	}
	d := a.loadDraftWith(w, r, load)
	if d == nil {
		return
	}
	data := &pageData{}
	if err := a.draftAI(r, d, data); err != nil {
		slog.Error("loading draft analysis", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if poll && (data.Job == nil || !data.Job.Active()) {
		if data.Dirty = r.URL.Query().Get("dirty") != ""; !data.Dirty {
			w.Header().Set("HX-Refresh", "true")
		}
	}
	a.render(w, http.StatusOK, "draft", "draft-ai", data)
}

// draftJob queues a roadmap_analyze (T6.2) or chapter_detect (T7.4) job. Its result is only a
// suggestion the user may apply.
func (a *app) draftJob(kind domain.JobKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { a.enqueueDraftJob(w, r, kind) }
}

func (a *app) enqueueDraftJob(w http.ResponseWriter, r *http.Request, kind domain.JobKind) {
	d := a.loadDraft(w, r)
	if d == nil {
		return
	}
	err := a.queueDraftJob(r, d, kind)
	status, notice := http.StatusAccepted, ""
	switch {
	case errors.Is(err, domain.ErrScopeBusy):
		status, notice = http.StatusConflict, a.t("msg.draft.busy")
	case errors.Is(err, domain.ErrQuota):
		status, notice = http.StatusUnprocessableEntity, a.t("editor.err.quota")
	case err != nil:
		slog.Error("enqueueing draft job", "kind", kind, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		if err == nil {
			http.Redirect(w, r, "/roadmaps/drafts/"+d.ID, http.StatusSeeOther)
			return
		}
		a.renderDraft(w, r, status, d, notice)
		return
	}
	a.renderDraftAI(w, r, status, d, notice)
}

func (a *app) queueDraftJob(r *http.Request, d *roadmaps.Draft, kind domain.JobKind) error {
	params, err := roadmaps.DetectParams(d)
	if err != nil {
		return fmt.Errorf("encoding draft job params: %w", err)
	}
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: kind, Scope: roadmaps.DraftScope(d.ID), Params: params})
	return err
}

// buildTree nests topics under their groups. Topics arrive in document order and a group is
// created at its first topic, so sibling order matches the document.
func buildTree(sel *roadmap.Selection, excluded map[string]bool) (root []*treeNode, included int) {
	groups := make([]*treeNode, len(sel.Groups))
	var itemsOf func(g int) *[]*treeNode
	itemsOf = func(g int) *[]*treeNode {
		if g < 0 {
			return &root
		}
		if groups[g] == nil {
			groups[g] = &treeNode{IsGroup: true, Title: sel.Groups[g].Title}
			parent := itemsOf(sel.Groups[g].Parent)
			*parent = append(*parent, groups[g])
		}
		return &groups[g].Items
	}
	for _, t := range sel.Topics {
		inc := !excluded[t.StableKey]
		if inc {
			included++
		}
		items := itemsOf(t.Group)
		*items = append(*items, &treeNode{Title: t.Title, Key: t.StableKey, Included: inc, Outline: t.Outline})
	}
	return root, included
}

// Rules travel in forms as "deepest", "items" or "level-N".
func ruleValue(r roadmap.Rule) string {
	if r.Kind == roadmap.RuleLevel {
		return fmt.Sprintf("level-%d", r.Level)
	}
	if r.Kind == "" {
		return string(roadmap.RuleDeepest)
	}
	return string(r.Kind)
}

func parseRule(v string) (roadmap.Rule, bool) {
	switch v {
	case string(roadmap.RuleDeepest), string(roadmap.RuleItems):
		return roadmap.Rule{Kind: roadmap.RuleKind(v)}, true
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(v, "level-")); err == nil && strings.HasPrefix(v, "level-") && n >= 1 && n <= 6 {
		return roadmap.Rule{Kind: roadmap.RuleLevel, Level: n}, true
	}
	return roadmap.Rule{}, false
}

// formChapters rebuilds a chapters rule from the preview's ch_line/ch_end/ch_title fields and applies
// merge=N (chapter N absorbs chapter N+1). Validity is checked later by Draft.Preview.
func formChapters(r *http.Request) (roadmap.Rule, bool) {
	lines, ends, titles := r.Form["ch_line"], r.Form["ch_end"], r.Form["ch_title"]
	if len(lines) != len(ends) || len(lines) != len(titles) {
		return roadmap.Rule{}, false
	}
	chs := make([]roadmap.Chapter, len(lines))
	for i := range lines {
		l, err1 := strconv.Atoi(lines[i])
		e, err2 := strconv.Atoi(ends[i])
		if err1 != nil || err2 != nil {
			return roadmap.Rule{}, false
		}
		chs[i] = roadmap.Chapter{Line: l, EndLine: e, Title: strings.TrimSpace(titles[i])}
	}
	if v := r.FormValue("merge"); v != "" {
		m, err := strconv.Atoi(v)
		if err != nil || m < 1 || m >= len(chs) {
			return roadmap.Rule{}, false
		}
		chs[m-1].EndLine = chs[m].EndLine
		chs = append(chs[:m], chs[m+1:]...)
	}
	return roadmap.Rule{Kind: roadmap.RuleChapters, Chapters: chs}, true
}

// formTree rebuilds a tree rule from the preview rows: every listed heading stays a record and
// keeps its (possibly renamed) title. Validity is checked later by Draft.Preview.
func formTree(r *http.Request) (roadmap.Rule, bool) {
	lines, titles := r.Form["ch_line"], r.Form["ch_title"]
	if len(lines) != len(titles) {
		return roadmap.Rule{}, false
	}
	chs := make([]roadmap.Chapter, len(lines))
	for i := range lines {
		l, err := strconv.Atoi(lines[i])
		if err != nil {
			return roadmap.Rule{}, false
		}
		chs[i] = roadmap.Chapter{Line: l, Title: strings.TrimSpace(titles[i])}
	}
	return roadmap.Rule{Kind: roadmap.RuleTree, Chapters: chs}, true
}

// selectionError shows a ValidateChapters message as is, otherwise fallback.
func selectionError(err error, fallback string) string {
	var ce *roadmap.ChapterError
	if errors.As(err, &ce) {
		return ce.Msg
	}
	return fallback
}

func (a *app) ruleOptions(selected string) []ruleOption {
	opts := []ruleOption{{Value: "deepest", Label: a.t("msg.rule.deepest")}}
	for n := 1; n <= 6; n++ {
		opts = append(opts, ruleOption{Value: fmt.Sprintf("level-%d", n), Label: a.digits(a.t("msg.rule.level", n))})
	}
	opts = append(opts, ruleOption{Value: "items", Label: a.t("msg.rule.items")},
		ruleOption{Value: string(roadmap.RuleTree), Label: a.t("msg.rule.tree")})
	if selected == string(roadmap.RuleChapters) { // only reachable through an applied chapter suggestion
		opts = append(opts, ruleOption{Value: selected, Label: a.t("msg.rule.chapters")})
	}
	for i := range opts {
		opts[i].Selected = opts[i].Value == selected
	}
	return opts
}

// hasLevel reports whether the tree has a heading of the given level.
func hasLevel(n *roadmap.Node, level int) bool {
	if n.Kind == roadmap.KindHeading && n.Level == level {
		return true
	}
	for _, c := range n.Children {
		if hasLevel(c, level) {
			return true
		}
	}
	return false
}
