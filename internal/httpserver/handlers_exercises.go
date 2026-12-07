package httpserver

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/render"
	"learninghub/internal/schema"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/topics"
)

var answerStatusLabels = map[string]string{
	topics.AnswerMissing: "گم‌شده", topics.AnswerEmpty: "بدون پاسخ",
	topics.AnswerDone: "پاسخ‌داده‌شده", topics.AnswerChanged: "تغییرکرده پس از ارزیابی",
	topics.AnswerTooLarge: "بزرگ‌تر از سقف",
}

var exerciseTypeLabels = map[string]string{
	"coding": "کدنویسی", "conceptual": "مفهومی", "code_analysis": "تحلیل کد", "problem_solving": "حل مسئله",
}

var itemStatusLabels = map[string]string{"evaluated": "ارزیابی‌شده", "carried_over": "منتقل‌شده", "unanswered": "بدون پاسخ"}

var evalModeLabels = map[string]string{topics.ModeIncremental: "افزایشی", topics.ModeFull: "کامل"}

var difficultyLabels = map[string]string{"easy": "آسان", "medium": "متوسط", "hard": "دشوار"}

// exerciseRow is one exercise with the state of its answer file on disk.
type exerciseRow struct {
	topics.Exercise
	Status    string
	FullPath  string          // absolute path for the copy button
	Hints     []template.HTML // revealed hints, sanitized by render.Markdown (T17.5)
	HintTotal int             // hints in the rubric; 0 = no button
	NextHint  int             // level the button reveals; > HintTotal = all shown
}

// tabOf keeps the job area on the tab it was rendered for (forms and polls carry ?tab=).
func tabOf(r *http.Request) string {
	if t := r.FormValue("tab"); t == "exercises" || t == "answers" || t == "reports" || t == "suggestions" || t == "project" {
		return t
	}
	return ""
}

func (a *app) showExercises(w http.ResponseWriter, r *http.Request) {
	a.showSetTab(w, r, "exercises")
}

func (a *app) showAnswers(w http.ResponseWriter, r *http.Request) {
	a.showSetTab(w, r, "answers")
}

// showReports with ?item=<attempt item> (the link of a finished report question, T18.4) redirects to that item's report.
func (a *app) showReports(w http.ResponseWriter, r *http.Request) {
	if v := r.URL.Query().Get("item"); v != "" {
		id, ok := pathID(r)
		item, _ := strconv.ParseInt(v, 10, 64)
		x, err := a.topics.ReportItemOf(r.Context(), id, item)
		if !ok || errors.Is(err, domain.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.Error("loading report item", "topic", id, "item", item, "error", err)
			http.Error(w, "خطای داخلی", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/topics/%d/reports?v=%d&attempt=%d&ex=%s#report-qa", id, x.SetVersion, x.AttemptNo, url.QueryEscape(x.ExID)), http.StatusSeeOther)
		return
	}
	a.showSetTab(w, r, "reports")
}

func (a *app) showSetTab(w http.ResponseWriter, r *http.Request, tab string) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d, err := a.panelData(r, id, tab, nil)
	if err == nil {
		err = a.fillSet(r, d)
	}
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading exercise set", "topic", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	a.render(w, http.StatusOK, "topic", "layout", d)
}

// fillSet loads the set in ?v= (default: current) and the state of each answer file.
func (a *app) fillSet(r *http.Request, d *pageData) error {
	sets, err := a.topics.Sets(r.Context(), d.Panel.ID)
	if err != nil {
		return err
	}
	d.Sets = sets
	want, _ := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64)
	for i := range sets {
		if (want == 0 && sets[i].Current) || sets[i].Version == want {
			d.Set = &sets[i]
			break
		}
	}
	if d.Set == nil {
		return nil
	}
	if d.Tab == "reports" {
		return a.fillReports(r, d)
	}
	list, err := a.topics.Exercises(r.Context(), d.Set.ID)
	if err != nil {
		return err
	}
	d.CanOpen = a.settings.Editor != ""
	var hints map[string][]string
	if d.Tab == "exercises" && d.Set.Current {
		hints = a.rubricHints(d.Set.RubricRel)
	}
	for _, x := range list {
		row := exerciseRow{Exercise: x, FullPath: filepath.Join(a.root.BaseDir(), filepath.FromSlash(x.AnswerRel))}
		h := hints[x.ExID]
		row.HintTotal = len(h)
		for _, t := range h[:min(x.Revealed, len(h))] {
			row.Hints = append(row.Hints, render.Markdown([]byte(t)))
		}
		row.NextHint = len(row.Hints) + 1
		if d.Tab == "answers" {
			row.Status = a.answerStatus(&x)
			if row.Status == topics.AnswerDone || row.Status == topics.AnswerChanged {
				d.Answered++
			}
		}
		d.Exercises = append(d.Exercises, row)
	}
	if d.Tab == "exercises" {
		m, err := a.md.get(d.Set.ExercisesRel)
		if err != nil {
			slog.Warn("reading exercises file", "path", d.Set.ExercisesRel, "error", err)
			d.Error = fileError(err, "فایل تمرین‌ها روی دیسک پیدا نشد: ", d.Set.ExercisesRel)
			return nil
		}
		d.ExercisesMD = m.HTML
	}
	return nil
}

// rubricHints reads the step hints per exercise id from a rubric (T17.5); a missing or broken rubric means no hints.
func (a *app) rubricHints(rel string) map[string][]string {
	b, err := a.root.ReadFile(rel)
	var rb schema.Rubric
	if err == nil {
		err = json.Unmarshal(b, &rb)
	}
	if err != nil {
		slog.Warn("reading rubric hints", "path", rel, "error", err)
		return nil
	}
	out := make(map[string][]string, len(rb.Exercises))
	for _, x := range rb.Exercises {
		out[x.ID] = x.Hints[:min(len(x.Hints), 3)] // hint_reveals.level is 1..3; only a hand-edited rubric has more
	}
	return out
}

// revealHint records the next hint of an exercise in the current set; level is the one the button showed,
// so a repeated click adds nothing. No score penalty (TDD §15.4).
func (a *app) revealHint(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	q := r.PathValue("q")
	if !ok {
		http.NotFound(w, r)
		return
	}
	level, err := strconv.Atoi(r.FormValue("level"))
	if err != nil || level < 1 {
		http.Error(w, "سطح راهنما نامعتبر است", http.StatusBadRequest)
		return
	}
	ex, rubric, err := a.topics.CurrentExercise(r.Context(), id, q)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err == nil {
		err = a.topics.RevealHint(r.Context(), ex, level, len(a.rubricHints(rubric)[q]))
	}
	if err != nil {
		slog.Error("revealing hint", "topic", id, "exercise", q, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/topics/"+strconv.FormatInt(id, 10)+"/exercises#hint-"+url.PathEscape(q), http.StatusSeeOther)
}

// answerStatus hashes the answer file only when it is within the evaluation size cap,
// so a huge file never costs a full read on each page view.
func (a *app) answerStatus(x *topics.Exercise) string {
	if fi, err := a.root.Stat(x.AnswerRel); err == nil && a.settings.MaxAnswerBytes > 0 && fi.Size() > a.settings.MaxAnswerBytes {
		return topics.AnswerTooLarge
	}
	sha, _, err := a.root.HashFile(x.AnswerRel)
	if err != nil {
		slog.Warn("hashing answer file", "path", x.AnswerRel, "error", err)
		sha = ""
	}
	return x.AnswerStatus(sha)
}

// fillReports loads the attempts of the set, the one in ?attempt= (default: latest) and,
// with ?ex=, that exercise's report. Paths come only from the DB rows of this set.
func (a *app) fillReports(r *http.Request, d *pageData) error {
	var err error
	if d.Attempts, err = a.topics.Attempts(r.Context(), d.Set.ID); err != nil || len(d.Attempts) == 0 {
		return err
	}
	want, _ := strconv.ParseInt(r.URL.Query().Get("attempt"), 10, 64)
	d.Attempt = &d.Attempts[0]
	for i := range d.Attempts {
		if d.Attempts[i].No == want {
			d.Attempt = &d.Attempts[i]
		}
	}
	if d.AttemptItems, err = a.topics.AttemptItems(r.Context(), d.Attempt.ID); err != nil {
		return err
	}
	ex := r.URL.Query().Get("ex")
	for i := range d.AttemptItems {
		if x := &d.AttemptItems[i]; ex != "" && x.ExID == ex && x.ReportRel != "" {
			d.ReportItem = x
			m, err := a.md.get(x.ReportRel)
			if err != nil {
				slog.Warn("reading report file", "path", x.ReportRel, "error", err)
				d.Error = fileError(err, "فایل گزارش روی دیسک پیدا نشد: ", x.ReportRel)
				return nil
			}
			d.ReportMD = m.HTML
			qs, err := a.topics.Questions(r.Context(), d.Panel.ID, x.ID, -1)
			if err != nil {
				slog.Error("loading report questions", "topic", d.Panel.ID, "item", x.ID, "error", err) // the report still shows
			}
			for _, q := range qs {
				d.Questions = append(d.Questions, qaRow{q.Question, q.CreatedAt, q.Version, render.Markdown([]byte(q.AnswerMD))})
			}
		}
	}
	return nil
}

func (a *app) generateExercises(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := a.topics.Panel(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	var sets []topics.SetVersion
	if err == nil {
		sets, err = a.topics.Sets(r.Context(), id)
	}
	if err != nil {
		slog.Error("loading topic", "topic", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	if len(p.Lessons) == 0 {
		a.respond(w, r, http.StatusConflict, id, nil, "برای ساخت تمرین ابتدا درس این موضوع را تولید کنید.")
		return
	}
	confirm := r.FormValue("confirm_new_version") == "1"
	if len(sets) > 0 && !confirm {
		a.respond(w, r, http.StatusConflict, id, nil, "مجموعه جدید نیاز به تأیید دارد؛ فایل‌های مجموعه فعلی و پاسخ‌هایتان دست‌نخورده می‌مانند.")
		return
	}
	count := 0 // 0 = config count_default
	if s := strings.TrimSpace(r.FormValue("count")); s != "" {
		c := a.settings.Exercises
		if count, err = strconv.Atoi(s); err != nil || count < c.CountMin || count > c.CountMax {
			a.respond(w, r, http.StatusUnprocessableEntity, id, nil,
				"تعداد تمرین باید بین "+strconv.Itoa(c.CountMin)+" و "+strconv.Itoa(c.CountMax)+" باشد.")
			return
		}
	}
	params, _ := json.Marshal(map[string]any{"confirm_new_version": confirm, "count": count})
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindExercises, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// serveFile serves a registered file by id; the path comes only from the DB (Section 8).
func (a *app) serveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := a.topics.File(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading file", "file", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	if f.Locked {
		http.Error(w, "معیار ارزیابی پیش از ارزیابی همه تمرین‌های این مجموعه نمایش داده نمی‌شود.", http.StatusForbidden)
		return
	}
	file, err := a.root.Open(f.RelPath)
	if err != nil {
		slog.Warn("reading file", "path", f.RelPath, "error", err)
		http.Error(w, "فایل روی دیسک پیدا نشد.", http.StatusNotFound)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		slog.Warn("stating file", "path", f.RelPath, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	name := path.Base(f.RelPath)
	ctype, disp := "application/octet-stream", "attachment"
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".txt":
		ctype, disp = "text/plain; charset=utf-8", "inline"
	case ".json":
		ctype, disp = "application/json", "inline"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), file)
}

// openFile starts the configured editor on a registered file (R13.2): no shell, the program
// comes only from config and the path only from the DB (Section 8).
func (a *app) openFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok || a.settings.Editor == "" {
		http.NotFound(w, r)
		return
	}
	f, err := a.topics.File(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading file", "file", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	if f.Locked {
		http.Error(w, "معیار ارزیابی پیش از ارزیابی همه تمرین‌های این مجموعه نمایش داده نمی‌شود.", http.StatusForbidden)
		return
	}
	if !a.root.Exists(f.RelPath) {
		http.Error(w, "فایل روی دیسک پیدا نشد.", http.StatusNotFound)
		return
	}
	editorBin, err := exec.LookPath(a.settings.Editor)
	if err != nil {
		slog.Error("resolving editor", "editor", a.settings.Editor, "error", err)
		http.Error(w, "ویرایشگر پیکربندی‌شده پیدا نشد.", http.StatusInternalServerError)
		return
	}
	if fsx.IsBatchShim(editorBin) {
		if exe := resolveVSCodeExe(editorBin); exe != "" {
			editorBin = exe
		} else {
			slog.Error("refusing batch shim editor", "editor", editorBin)
			http.Error(w, "اجرای فایل‌های دسته‌ای (.cmd/.bat) به عنوان ویرایشگر در ویندوز پشتیبانی نمی‌شود؛ لطفاً مسیر فایل اصلی .exe را تنظیم کنید.", http.StatusBadRequest)
			return
		}
	}
	cmd := exec.Command(editorBin, filepath.Join(a.root.BaseDir(), filepath.FromSlash(f.RelPath)))
	if err := cmd.Start(); err != nil {
		slog.Error("starting editor", "editor", editorBin, "error", err)
		http.Error(w, "اجرای ویرایشگر پیکربندی‌شده ناموفق بود.", http.StatusInternalServerError)
		return
	}
	go func() { _ = cmd.Wait() }() // reap the editor; it outlives the request
	w.WriteHeader(http.StatusNoContent)
}

func resolveVSCodeExe(bin string) string {
	base := strings.ToLower(filepath.Base(bin))
	if base != "code.cmd" && base != "code.bat" {
		return ""
	}
	// Typically VS Code bin is <dir>/bin/code.cmd and the executable is <dir>/Code.exe
	parent := filepath.Dir(filepath.Dir(bin))
	candidate := filepath.Join(parent, "Code.exe")
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate
	}
	return ""
}

// evaluate enqueues an evaluation of the current set (R3.4); 422 when no answer would go to the AI.
// The job handler (T5.2) selects again at run time, since answers can change while it is queued.
func (a *app) evaluate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	mode := cmp.Or(r.FormValue("mode"), topics.ModeIncremental)
	if mode != topics.ModeIncremental && mode != topics.ModeFull {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, "حالت ارزیابی باید «افزایشی» یا «کامل» باشد.")
		return
	}
	if _, err := a.topics.Panel(r.Context(), id); errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	// T10.18: the answers-tab form always posts an empty only=, so choosing nothing is not a full run.
	only := slices.DeleteFunc(slices.Clone(r.Form["only"]), func(s string) bool { return s == "" })
	if len(r.Form["only"]) > 0 && len(only) == 0 {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, "هیچ تمرینی برای ارزیابی دوباره انتخاب نشده است.")
		return
	}
	var list []topics.Exercise
	sets, err := a.topics.Sets(r.Context(), id)
	for _, s := range sets {
		if err == nil && s.Current {
			list, err = a.topics.Exercises(r.Context(), s.ID)
		}
	}
	var sel *topics.Selection
	if err == nil {
		sel, err = topics.SelectForEvaluation(a.root, list, mode, only, a.settings.MaxAnswerBytes)
	}
	if errors.Is(err, domain.ErrInvalidInput) {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, "تمرین انتخاب‌شده در مجموعه جاری نیست.")
		return
	}
	if errors.Is(err, domain.ErrNothingToEvaluate) {
		msg := "پاسخ جدید یا تغییرکرده‌ای برای ارزیابی نیست."
		if len(only) > 0 {
			msg = "تمرین‌های انتخاب‌شده پاسخی برای ارزیابی ندارند."
		}
		if n := len(sel.Review); n > 0 {
			msg += " " + strconv.Itoa(n) + " پاسخ بزرگ‌تر از سقف یا غیرمتنی است و نیازمند بازبینی دستی است."
		}
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, msg)
		return
	}
	if err != nil {
		slog.Error("selecting answers", "topic", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	params, _ := json.Marshal(evaluation.Params{Mode: mode, Only: only})
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindEvaluate, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// exportTopic downloads the topic folder as a zip, without .internal/ (T10.20).
func (a *app) exportTopic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	dir, err := a.topics.Dir(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.Error(w, "پوشه این موضوع هنوز ساخته نشده است.", http.StatusNotFound)
		return
	}
	if err != nil {
		slog.Error("finding topic dir", "topic", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(dir) + ".zip"}))
	if err := a.topics.Zip(dir, w); err != nil {
		// Headers are sent; the client gets a truncated zip that will not open.
		slog.Error("zipping topic", "topic", id, "error", err)
	}
}
