package httpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strings"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/services/topics"
	"learninghub/internal/ui"
)

// NewServer builds the HTTP server with every route behind SecurityMiddleware (Section 8).
func NewServer(addr string, sm *SecurityManager, drafts *roadmaps.Service, topicList *topics.Service, runner *jobs.Runner, root *fsx.Root, settings Settings) *http.Server {
	h := NewHandler(sm, drafts, topicList, runner, root, settings)
	sm.TooLarge = h.TooLarge
	return Wrap(addr, sm, h)
}

// Handler is one app instance. TooLarge is its 413 page: whoever owns the SecurityManager wires it,
// because that is shared by all users in server mode (CR-103).
type Handler struct {
	http.Handler
	TooLarge http.HandlerFunc
}

// NewHandler is the route table of one app instance, without the security middleware: server mode
// builds one per user and puts a single SecurityMiddleware in front of them all (T23.3).
func NewHandler(sm *SecurityManager, drafts *roadmaps.Service, topicList *topics.Service, runner *jobs.Runner, root *fsx.Root, settings Settings) *Handler {
	a := newApp(sm, drafts, topicList, runner, root, settings)
	static, err := fs.Sub(ui.FS, "static")
	if err != nil {
		panic(err) // embedded at build time; cannot fail at runtime
	}
	_ = mime.AddExtensionType(".woff2", "font/woff2") // not in Go's built-in table; Windows registry may lack it

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler(static)))
	mux.Handle("GET /{$}", http.RedirectHandler("/topics", http.StatusSeeOther))
	mux.HandleFunc("GET /topics", a.requireAck(a.listTopics))
	mux.HandleFunc("GET /topics/{id}", a.showTopic)
	mux.HandleFunc("GET /topics/{id}/lesson", a.showTopic)
	mux.HandleFunc("GET /topics/{id}/source", a.showSource)
	mux.HandleFunc("POST /topics/{id}/jobs/lesson", a.requireAck(a.generateLesson))
	mux.HandleFunc("POST /topics/{id}/jobs/qa", a.requireAck(a.askQuestion))
	mux.HandleFunc("POST /topics/{id}/jobs/flashcards", a.requireAck(a.buildCards))
	mux.HandleFunc("POST /topics/{id}/cards/retire", a.retireCards)
	mux.HandleFunc("POST /topics/{id}/cards/{card}", a.gradeCard)
	mux.HandleFunc("GET /review", a.requireAck(a.showReview))
	mux.HandleFunc("GET /insights", a.requireAck(a.showInsights))
	mux.HandleFunc("GET /topics/{id}/project", a.showProject)
	mux.HandleFunc("POST /topics/{id}/jobs/project", a.requireAck(a.buildProject))
	mux.HandleFunc("POST /topics/{id}/jobs/recall", a.requireAck(a.buildRecall))
	mux.HandleFunc("POST /topics/{id}/jobs/project-evaluate", a.requireAck(a.evaluateProject))
	mux.HandleFunc("GET /topics/{id}/exercises", a.showExercises)
	mux.HandleFunc("POST /topics/{id}/exercises/{q}/hints", a.revealHint)
	mux.HandleFunc("POST /topics/{id}/blocks/{key}/answer", a.answerCheck)
	mux.HandleFunc("POST /topics/{id}/notes", a.saveNote)
	mux.HandleFunc("POST /topics/{id}/exercises/{q}/flag", a.flagExercise(true))
	mux.HandleFunc("POST /topics/{id}/exercises/{q}/unflag", a.flagExercise(false))
	mux.HandleFunc("GET /topics/{id}/answers", a.showAnswers)
	mux.HandleFunc("GET /files/{id}/edit", a.showEditor)
	mux.HandleFunc("POST /files/{id}/edit", a.saveEditor)
	mux.HandleFunc("POST /topics/{id}/jobs/exercises", a.requireAck(a.generateExercises))
	mux.HandleFunc("GET /topics/{id}/reports", a.showReports)
	mux.HandleFunc("POST /topics/{id}/jobs/evaluate", a.requireAck(a.evaluate))
	mux.HandleFunc("POST /topics/{id}/archive", a.archiveTopic)
	mux.HandleFunc("POST /topics/{id}/unarchive", a.unarchiveTopic)
	mux.HandleFunc("POST /topics/{id}/merge", a.mergeTopic)
	mux.HandleFunc("GET /topics/{id}/suggestions", a.showSuggestions)
	mux.HandleFunc("POST /suggestions/{id}/accept", a.acceptSuggestion)
	mux.HandleFunc("POST /suggestions/{id}/reject", a.rejectSuggestion)
	mux.HandleFunc("GET /files/{id}", a.serveFile)
	mux.HandleFunc("GET /jobs", a.requireAck(a.showJobs))
	mux.HandleFunc("GET /jobs/{id}", a.requireAck(a.showJob))
	mux.HandleFunc("GET /jobs/{id}/card", a.jobCard)
	mux.HandleFunc("POST /jobs/{id}/cancel", a.cancelJob)
	mux.HandleFunc("POST /jobs/{id}/retry", a.requireAck(a.retryJob))
	mux.HandleFunc("GET /settings", a.showSettings)
	mux.HandleFunc("POST /settings/doctor", a.rerunDoctor)
	mux.HandleFunc("POST /settings/privacy", a.ackPrivacy)
	mux.HandleFunc("POST /settings/model", a.selectModel)
	mux.HandleFunc("POST /settings/doctor/live", a.requireAck(a.runLive))
	mux.HandleFunc("POST /settings/calendar", a.selectCalendar)
	mux.HandleFunc("POST /settings/ui-language", a.selectUILanguage)
	mux.HandleFunc("POST /settings/profile", a.saveProfile)
	mux.HandleFunc("POST /settings/backup", a.backupNow)
	mux.HandleFunc("GET /settings/backups/{name}", a.downloadBackup)
	mux.HandleFunc("POST /settings/archive", a.downloadArchive)
	mux.HandleFunc("GET /topics/{id}/export", a.exportTopic)
	mux.HandleFunc("GET /topics/{id}/cards.tsv", a.exportCards("topic"))
	mux.HandleFunc("GET /roadmaps/{id}/export/cards.tsv" /* /roadmaps/{id}/cards.tsv would clash with GET /roadmaps/drafts/{id} */, a.exportCards("roadmap"))
	mux.HandleFunc("GET /roadmaps/new", a.newRoadmap)
	mux.HandleFunc("POST /roadmaps/drafts", a.createDraft)
	mux.HandleFunc("POST /roadmaps/drafts/sample", a.sampleDraft)
	mux.HandleFunc("GET /roadmaps/drafts/{id}", a.showDraft)
	mux.HandleFunc("POST /roadmaps/drafts/{id}/selection", a.updateSelection)
	mux.HandleFunc("POST /roadmaps/drafts/{id}/confirm", a.confirmDraft)
	mux.HandleFunc("POST /roadmaps/drafts/{id}/discard", a.discardDraft)
	mux.HandleFunc("POST /roadmaps/drafts/{id}/cancel", a.cancelDraftJob)
	mux.HandleFunc("POST /roadmaps/{id}/jobs/batch", a.requireAck(a.batchJobs))
	mux.HandleFunc("POST /roadmaps/{id}/target", a.setTarget)
	mux.HandleFunc("POST /roadmaps/{id}/jobs/batch/{batch}/cancel", a.cancelBatch)
	mux.HandleFunc("POST /roadmaps/drafts/{id}/ai-assist", a.requireAck(a.draftJob(domain.JobKindRoadmapAnalyze)))
	mux.HandleFunc("POST /roadmaps/drafts/{id}/chapters", a.requireAck(a.draftJob(domain.JobKindChapterDetect)))
	mux.HandleFunc("GET /roadmaps/drafts/{id}/ai", a.draftAIStatus)

	if sm.Accounts != nil {
		a.authRoutes(mux)
		a.adminRoutes(mux)
	}
	if settings.Keys != nil {
		a.aiKeyRoutes(mux)
	}
	if settings.Server {
		mux.HandleFunc("POST /settings/token-budget", a.saveTokenBudget)
		mux.HandleFunc("POST /settings/timezone", a.saveTimezone)
	}
	if settings.Library != nil {
		a.libraryRoutes(mux)
	}
	if sm.Import != nil {
		mux.HandleFunc("POST /settings/import", a.importArchive)
	}

	// Server edition (PRD 5.4): these stay unregistered, so the mux answers 404.
	if !settings.Server {
		mux.HandleFunc("POST /files/{id}/open", a.openFile)
		mux.HandleFunc("POST /settings/adapter", a.selectAdapter)
		mux.HandleFunc("POST /settings/skills/{name}/upgrade", a.upgradeSkill)
		mux.HandleFunc("GET /sync", a.showSync)
		mux.HandleFunc("POST /sync/scan", a.scanSync)
		mux.HandleFunc("POST /sync/{id}/apply", a.applySync)
		mux.HandleFunc("POST /topics/{id}/jobs/drills", a.requireAck(a.buildDrills))
		mux.HandleFunc("POST /topics/{id}/drills/{drill}", a.answerDrill)
	}

	// ReadTimeout and WriteTimeout are intentionally unset on this loopback server:
	// WriteTimeout would prematurely cut off synchronous operations like adapter probing (~90s),
	// while ReadHeaderTimeout (10s) and IdleTimeout (120s) protect against slowloris attacks on headers.
	return &Handler{Handler: mux, TooLarge: a.bodyTooLarge}
}

// Wrap puts h behind SecurityMiddleware in an http.Server.
func Wrap(addr string, sm *SecurityManager, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           sm.SecurityMiddleware(h),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// staticHandler serves the embedded assets with a content-hash ETag (embed.FS has no ModTime, so
// without it every navigation re-downloads them; ServeContent answers If-None-Match with 304).
// Fonts never change in place, so they are cached for a year (T13.12).
func staticHandler(static fs.FS) http.Handler {
	etags := map[string]string{}
	err := fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(static, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		etags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	if err != nil {
		panic(err) // embedded at build time; cannot fail at runtime
	}
	files := http.FileServerFS(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tag, ok := etags[r.URL.Path]; ok {
			w.Header().Set("ETag", tag)
			if strings.HasPrefix(r.URL.Path, "fonts/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
		}
		files.ServeHTTP(w, r)
	})
}
