package httpserver

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"learninghub/internal/fsx"
)

// editFile is an exercise answer file the learner may edit in the browser (T23.5, FR-15).
type editFile struct {
	Rel     string
	TopicID int64
}

func (a *app) editTarget(r *http.Request) (*editFile, bool, error) {
	id, ok := pathID(r)
	if !ok {
		return nil, false, nil
	}
	f := &editFile{}
	err := a.settings.DB.Reader().QueryRowContext(r.Context(),
		`SELECT rel_path, topic_id FROM files WHERE id = ? AND kind = 'answer' AND owner_type = 'exercise'`, id).
		Scan(&f.Rel, &f.TopicID)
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

func (a *app) showEditor(w http.ResponseWriter, r *http.Request) {
	f, ok, err := a.editTarget(r)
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
	d := &pageData{Title: a.t("editor.title"), Error: msg, EditFile: path.Base(f.Rel), EditID: r.PathValue("id"), TopicID: f.TopicID}
	if text != nil {
		d.EditText = *text
	} else if raw, err := a.root.ReadFile(f.Rel); err != nil {
		slog.Warn("reading answer file", "path", f.Rel, "error", err)
		d.Error = a.t("msg.file.missing")
	} else {
		_, d.EditText = editable(raw)
	}
	a.render(w, status, "editor", "layout", d)
}

// saveEditor stores the text as the new answer. The previous version moves to history/ first and the new
// one goes in through WriteNew, so nothing the learner wrote is ever overwritten.
func (a *app) saveEditor(w http.ResponseWriter, r *http.Request) {
	f, ok, err := a.editTarget(r)
	if err != nil || !ok {
		a.editorFail(w, r, err)
		return
	}
	text := strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n")
	switch {
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		a.editorPage(w, r, f, http.StatusUnprocessableEntity, a.t("editor.err.text"), &text)
		return
	case a.settings.MaxAnswerBytes > 0 && int64(len(text)) > a.settings.MaxAnswerBytes:
		a.editorPage(w, r, f, http.StatusUnprocessableEntity, a.t("editor.err.size", a.settings.MaxAnswerBytes), &text)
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
		if err := a.replaceAnswer(f.Rel, head+text); err != nil {
			slog.Error("saving answer file", "path", f.Rel, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, "/topics/"+strconv.FormatInt(f.TopicID, 10)+"/answers", http.StatusSeeOther)
}

// replaceAnswer moves rel to the next free <dir>/history/<name>.NNNN.<ext> and writes data in its place.
func (a *app) replaceAnswer(rel, data string) error {
	dir, name := path.Split(rel)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	n := 1
	if es, err := fs.ReadDir(a.root.FS(), strings.TrimSuffix(dir, "/")+"/history"); err == nil {
		for _, e := range es {
			if strings.HasPrefix(e.Name(), stem+".") {
				n++
			}
		}
	}
	for ; ; n++ {
		hist := fmt.Sprintf("%shistory/%s.%04d%s", dir, stem, n, ext)
		if a.root.Exists(hist) {
			continue
		}
		if err := a.root.MkdirAll(path.Dir(hist), 0o755); err != nil {
			return err
		}
		if err := a.root.Rename(rel, hist); err != nil {
			return err
		}
		return a.root.WriteNew(rel, []byte(data), 0o644)
	}
}
