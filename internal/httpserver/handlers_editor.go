package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"go/scanner"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"learninghub/internal/fsx"
	"learninghub/internal/render"
	"learninghub/internal/schema"
	"learninghub/internal/services/topics"
)

// editFile is an exercise answer or chapter project file the learner may edit in the browser (T23.5, FR-15).
type editFile struct {
	ID      int64
	Rel     string
	TopicID int64
	Owner   string // exercise | project
	OwnerID int64
}

// editVersion is an earlier version of the edited file (T26.3).
type editVersion struct {
	N     int
	At    string // when it was replaced: the time of its history file
	Shown bool
}

// histDir is where earlier versions go. A project file's history sits outside the Go module
// (answers/vN/history/project/...) so `go test ./...` in the project never compiles it.
func (f *editFile) histDir() string {
	if f.Owner == "project" {
		if i := strings.Index(f.Rel, "/answers/"); i >= 0 {
			if j := strings.Index(f.Rel[i:], "/project/"); j >= 0 {
				j += i
				return path.Join(f.Rel[:j], "history", "project", path.Dir(f.Rel[j+len("/project/"):]))
			}
		}
	}
	return path.Join(path.Dir(f.Rel), "history")
}

func (f *editFile) back() string {
	tab := "/answers"
	if f.Owner == "project" {
		tab = "/project"
	}
	return "/topics/" + strconv.FormatInt(f.TopicID, 10) + tab
}

// draftKey names the unsaved text of f in the browser (CR-145). It has the path, not the file id, which a
// backup import can change, and the user, so nobody else who signs in in the same tab gets the text.
func (f *editFile) draftKey(r *http.Request) string {
	return strconv.FormatInt(UserID(r), 10) + ":" + f.Rel
}

func (a *app) editTarget(r *http.Request) (*editFile, bool, error) {
	id, ok := pathID(r)
	if !ok {
		return nil, false, nil
	}
	return a.editFileOf(r.Context(), id)
}

func (a *app) editFileOf(ctx context.Context, id int64) (*editFile, bool, error) {
	f := &editFile{ID: id}
	err := a.settings.DB.Reader().QueryRowContext(ctx,
		`SELECT rel_path, topic_id, owner_type, COALESCE(owner_id, 0) FROM files WHERE id = ? AND kind = 'answer' AND owner_type IN ('exercise', 'project')`, id).
		Scan(&f.Rel, &f.TopicID, &f.Owner, &f.OwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return f, err == nil, err
}

// editable splits a file into the part the learner edits and the fixed header kept above it: an exercise
// answer keeps its template header (through the marker line), any other file is edited whole.
func editable(raw []byte) (head, body string) {
	s := string(raw)
	if i := strings.Index(s, fsx.AnswerMarker); i >= 0 {
		if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
			return s[:i+nl+1], strings.TrimLeft(s[i+nl+1:], "\n")
		}
		return s + "\n", ""
	}
	return "", s
}

// syntaxError is a Go syntax error in the text of the editor.
type syntaxError struct {
	Line      int    // 1-based, in the checked text
	Text, Msg string // that line, trimmed; the parser's message
}

func isGo(rel string) bool { return path.Ext(rel) == ".go" }

// goCheck formats src like gofmt, or returns its first three syntax errors. It only parses: nothing runs.
// format.Source, not go/parser, because an answer may be a snippet without a package line.
func goCheck(src string) (formatted string, errs []syntaxError) {
	out, err := format.Source([]byte(src))
	if err == nil {
		return string(out), nil
	}
	var list scanner.ErrorList
	if !errors.As(err, &list) {
		return src, []syntaxError{{Line: 1, Msg: err.Error()}}
	}
	lines := strings.Split(strings.TrimRight(src, "\n"), "\n")
	for _, e := range list[:min(len(list), 3)] {
		n := max(1, min(e.Pos.Line, len(lines))) // for a snippet the parser can stop past the end
		errs = append(errs, syntaxError{Line: n, Text: strings.TrimSpace(lines[n-1]), Msg: e.Msg})
	}
	return src, errs
}

// hasSyntaxError reports whether the learner's part of a .go file does not parse. A file over the answer
// limit is not read; one that cannot be read is reported by its status, not here.
func (a *app) hasSyntaxError(rel string) bool {
	if !isGo(rel) {
		return false
	}
	fi, err := a.root.Stat(rel)
	if err != nil || (a.settings.MaxAnswerBytes > 0 && fi.Size() > a.settings.MaxAnswerBytes) {
		return false
	}
	raw, err := a.root.ReadFile(rel)
	if err != nil {
		return false
	}
	_, body := editable(raw)
	_, errs := goCheck(body)
	return len(errs) > 0
}

// setEditText puts text in the editor's box, with its syntax errors when it is Go within the answer limit.
func (a *app) setEditText(d *pageData, text string) {
	d.EditText = text
	if d.EditGo && (a.settings.MaxAnswerBytes <= 0 || int64(len(text)) <= a.settings.MaxAnswerBytes) {
		_, d.EditErrors = goCheck(text)
	}
}

func (a *app) showEditor(w http.ResponseWriter, r *http.Request) {
	f, ok, err := a.editTarget(r)
	if old := r.URL.Query().Get("old"); err == nil && ok && old != "" { // T26.3
		n, bad := strconv.Atoi(old)
		ok = bad == nil && slices.Contains(a.answerHistory(f.Rel, f.histDir()), n)
	}
	if err == nil && ok {
		a.editorPage(w, r, f, http.StatusOK, "", nil)
		return
	}
	a.editorFail(w, r, err)
}

func (a *app) editorFail(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		slog.Error("loading answer file", "path", r.URL.Path, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.NotFound(w, r)
}

// editorPage renders the editor; text, when set, is what the learner typed (shown again after an error).
func (a *app) editorPage(w http.ResponseWriter, r *http.Request, f *editFile, status int, msg string, text *string) {
	d := a.editorData(r, f, msg)
	if text != nil {
		// The sent base, not the file's: a version saved in another tab meanwhile must still be a conflict (CR-146).
		a.setEditText(d, *text)
		d.EditBase, d.EditUnsaved = r.FormValue("base"), true
	} else if raw, err := a.root.ReadFile(f.Rel); err != nil {
		slog.Warn("reading answer file", "path", f.Rel, "error", err)
		d.Error = a.t("msg.file.missing")
	} else {
		_, body := editable(raw)
		a.setEditText(d, body)
		d.EditBase = fsx.HashBytes(raw)
	}
	a.render(w, status, "editor", "layout", d)
}

func (a *app) editorData(r *http.Request, f *editFile, msg string) *pageData {
	d := &pageData{Title: a.t("editor.title"), Error: msg, EditFile: path.Base(f.Rel), EditID: r.PathValue("id"), EditBack: f.back(),
		EditKey: f.draftKey(r), QuestionOpen: f.Owner == "exercise", EditGo: isGo(f.Rel)}
	if d.EditGo {
		d.EditIndent = "\t"
	} else if !prose(f.Rel) {
		d.EditIndent = "    "
	}
	hist := f.histDir()
	old, err := strconv.Atoi(r.URL.Query().Get("old"))
	for _, n := range a.answerHistory(f.Rel, hist) {
		rel := historyRel(f.Rel, hist, n)
		v := editVersion{N: n, Shown: err == nil && n == old}
		if fi, err := a.root.Stat(rel); err == nil { // without it only the time is missing
			v.At = fi.ModTime().UTC().Format(time.RFC3339Nano)
		}
		if v.Shown {
			t := a.text(rel)
			d.EditOld = &t
		}
		d.EditOlds = append(d.EditOlds, v)
	}
	slices.Reverse(d.EditOlds)
	if d.QuestionTitle, d.Question, err = a.question(r.Context(), f); err != nil {
		slog.Warn("reading the question of an answer file", "path", f.Rel, "error", err) // the editor still opens
	}
	return d
}

// question is what f answers: its exercise, or the brief of its chapter project (CR-147).
func (a *app) question(ctx context.Context, f *editFile) (title string, text template.HTML, err error) {
	db := a.settings.DB.Reader()
	var rel string
	if f.Owner == "exercise" {
		var exID string
		if err := db.QueryRowContext(ctx, `SELECT x.ex_id, x.title, f.rel_path FROM exercises x JOIN exercise_sets s ON s.id = x.set_id
			JOIN files f ON f.id = s.exercises_file WHERE x.answer_file_id = ?`, f.ID).Scan(&exID, &title, &rel); err != nil {
			return "", "", err
		}
		get, _ := a.questionsOf(&topics.SetVersion{ExercisesRel: rel}) // logs a file it cannot read
		return exID + " · " + title, get(exID), nil
	}
	if err := db.QueryRowContext(ctx, `SELECT f.rel_path FROM projects p JOIN files f ON f.id = p.spec_file WHERE p.id = ?`, f.OwnerID).Scan(&rel); err != nil {
		return "", "", err
	}
	b, err := a.root.ReadFile(rel)
	if err != nil {
		return "", "", err
	}
	var spec schema.Project
	if err := json.Unmarshal(b, &spec); err != nil {
		return "", "", err
	}
	return a.t("topic.tab.project"), render.Markdown([]byte(spec.Brief)), nil
}

// savedKey is the draft key of the file in ?saved= when it belongs to the topic; "" = no message to show.
func (a *app) savedKey(r *http.Request, topicID int64) string {
	id, err := strconv.ParseInt(r.URL.Query().Get("saved"), 10, 64)
	if err != nil {
		return ""
	}
	f, ok, err := a.editFileOf(r.Context(), id)
	if err != nil {
		slog.Error("loading the saved answer file", "file", id, "error", err) // only the message is missing
	}
	if err != nil || !ok || f.TopicID != topicID {
		return ""
	}
	return f.draftKey(r)
}

// saveEditor stores the text as the new answer. The previous version is copied to history/ first, so
// nothing the learner wrote is ever lost.
func (a *app) saveEditor(w http.ResponseWriter, r *http.Request) {
	f, ok, err := a.editTarget(r)
	if err != nil || !ok {
		a.editorFail(w, r, err)
		return
	}
	typed := strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n") // what an error page shows again
	text := typed
	if up, _, err := r.FormFile("file"); err == nil { // FR-32: a chosen file wins over the text box
		b, err := io.ReadAll(up)
		up.Close()
		if err != nil {
			a.editorPage(w, r, f, http.StatusBadRequest, a.t("msg.upload.read_failed"), &typed)
			return
		}
		if f.Owner == "exercise" { // a downloaded answer carries the header, which is kept here
			_, text = editable([]byte(strings.ReplaceAll(string(b), "\r\n", "\n")))
		} else {
			text = strings.ReplaceAll(string(b), "\r\n", "\n")
		}
	}
	switch {
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		a.editorPage(w, r, f, http.StatusUnprocessableEntity, a.t("editor.err.text"), &typed)
		return
	case a.settings.MaxAnswerBytes > 0 && int64(len(text)) > a.settings.MaxAnswerBytes:
		a.editorPage(w, r, f, http.StatusUnprocessableEntity, a.t("editor.err.size", a.settings.MaxAnswerBytes), &typed)
		return
	}
	if r.FormValue("action") == "format" { // changes only the text box; Save is what stores it (T26.1)
		if isGo(f.Rel) {
			text, _ = goCheck(text)
		}
		a.editorPage(w, r, f, http.StatusOK, "", &text)
		return
	}
	a.editMu.Lock()
	defer a.editMu.Unlock()
	old, err := a.root.ReadFile(f.Rel)
	if err != nil {
		slog.Warn("reading answer file", "path", f.Rel, "error", err)
		http.Error(w, a.t("msg.file.missing"), http.StatusNotFound)
		return
	}
	head, prev := editable(old)
	if prev != text {
		if base := r.FormValue("base"); base != "" && base != fsx.HashBytes(old) { // saved elsewhere since this page was opened (CR-146)
			d := a.editorData(r, f, a.t("editor.err.conflict"))
			// text, not typed: a refused upload is shown in the box, so the next Save sends it and not the old text.
			a.setEditText(d, text)
			d.EditBase, d.EditUnsaved, d.EditConflict, d.EditOther = fsx.HashBytes(old), true, true, prev
			a.render(w, http.StatusConflict, "editor", "layout", d)
			return
		}
		if a.settings.Admit != nil { // the old version stays in history/, so the whole new file is growth
			if err := a.settings.Admit(int64(len(head) + len(text))); err != nil {
				a.editorPage(w, r, f, http.StatusUnprocessableEntity, a.t("editor.err.quota"), &typed)
				return
			}
		}
		if err := a.replaceAnswer(f.Rel, f.histDir(), old, head+text); err != nil {
			slog.Error("saving answer file", "path", f.Rel, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, f.back()+"?saved="+strconv.FormatInt(f.ID, 10), http.StatusSeeOther)
}

// answerHistory lists the numbers of the earlier versions replaceAnswer kept of rel, oldest first.
func (a *app) answerHistory(rel, hist string) []int {
	es, err := fs.ReadDir(a.root.FS(), hist)
	if err != nil { // no folder = never saved in the browser
		return nil
	}
	var out []int
	for _, e := range es {
		ext := path.Ext(rel)
		num, ok := strings.CutPrefix(e.Name(), strings.TrimSuffix(path.Base(rel), ext)+".")
		if num, ok2 := strings.CutSuffix(num, ext); ok && ok2 && e.Type().IsRegular() {
			if n, err := strconv.Atoi(num); err == nil && historyRel(rel, hist, n) == hist+"/"+e.Name() {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

// historyRel is where version n of rel is kept.
func historyRel(rel, hist string, n int) string {
	ext := path.Ext(rel)
	return fmt.Sprintf("%s/%s.%04d%s", hist, strings.TrimSuffix(path.Base(rel), ext), n, ext)
}

// writeAnswer is fsx.Root.WriteAtomic; tests replace it to make a save fail.
var writeAnswer = (*fsx.Root).WriteAtomic

// replaceAnswer copies old, the current content of rel, to the next free <hist>/<name>.NNNN.<ext> and then
// replaces rel in one step, so a crash in between never leaves the answer missing (CR-140).
func (a *app) replaceAnswer(rel, hist string, old []byte, data string) error {
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	n := 1
	if es, err := fs.ReadDir(a.root.FS(), hist); err == nil {
		for _, e := range es {
			if strings.HasPrefix(e.Name(), stem+".") {
				n++
			}
		}
	}
	for ; ; n++ {
		to := historyRel(rel, hist, n)
		err := a.root.WriteNew(to, old, 0o644)
		if errors.Is(err, fsx.ErrFileExists) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeAnswer(a.root, rel, []byte(data), 0o644); err != nil {
			if e := a.root.Remove(to); e != nil { // a failed save changes nothing (CR-98)
				slog.Error("removing history copy after failed save", "path", to, "error", e)
			}
			return err
		}
		return nil
	}
}
