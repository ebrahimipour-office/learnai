package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"path"
	"strings"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
	"learninghub/internal/render"
	"learninghub/internal/schema"
	"learninghub/internal/services/projects"
	"learninghub/internal/services/topics"
)

// buildProject queues an end-of-chapter project (T19.2); only a chapter group of a tree roadmap gets one.
func (a *app) buildProject(w http.ResponseWriter, r *http.Request) {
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
	if err != nil {
		slog.Error("loading topic", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	chapter := false
	for _, c := range p.Children {
		chapter = chapter || !c.Archived
	}
	if !chapter {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.project.not_chapter"))
		return
	}
	if ok, err := a.topics.GoTopic(r.Context(), id, true); err != nil {
		slog.Error("checking Go exercises", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	} else if !ok {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.project.go_only"))
		return
	}
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindProject, Scope: topics.Scope(id), TopicID: id, Params: []byte("{}")})
	a.afterEnqueue(w, r, id, err)
}

// evaluateProject queues the grading of the topic's latest chapter project (T19.3); 422 without one.
func (a *app) evaluateProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var n int
	if err := a.settings.DB.Reader().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM projects WHERE topic_id = ?`, id).Scan(&n); err != nil {
		slog.Error("counting projects", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if n == 0 {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.project.none"))
		return
	}
	_, err := a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindProjectEvaluate, Scope: topics.Scope(id), TopicID: id, Params: []byte("{}")})
	a.afterEnqueue(w, r, id, err)
}

// projectView is the chapter project tab (T19.4): the latest version, its files and its latest grading.
type projectView struct {
	Version  int
	Dir      string        // absolute folder the learner works in
	Brief    template.HTML // sanitized by render.Markdown
	Files    []projectFile // go.mod, starter files and visible tests
	Report   *projects.Report
	Notes    template.HTML // the report's teaching notes, sanitized
	Errors   []projectError
	AIPoints [2]int // awarded, max over the AI criteria
}

type projectFile struct {
	ID        int64
	Name      string // below the project folder
	Rel       string
	BadSyntax bool // a .go file that does not parse (T26.1)
}

type projectError struct{ Severity, Description, Location string }

func (a *app) showProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d, err := a.panelData(r, id, "project", nil)
	if err == nil {
		err = a.fillProject(r, d)
	}
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading chapter project", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	d.Saved = a.savedKey(r, id)
	a.render(w, http.StatusOK, "topic", "layout", d)
}

// fillProject loads the latest project of d's topic; none leaves d.Project nil. A missing or edited
// spec or report file is the user's business: it shows as d.Error and the rest of the tab still renders.
func (a *app) fillProject(r *http.Request, d *pageData) error {
	if err := a.fillProjectAt(r.Context(), d, 0, 0); err != nil || d.Project == nil {
		return err
	}
	for i := range d.Project.Files {
		f := &d.Project.Files[i]
		f.BadSyntax = a.hasSyntaxError(f.Rel)
	}
	return nil
}

// fillProjectAt is fillProject for one version of the project and one of its gradings; 0 = the latest.
func (a *app) fillProjectAt(ctx context.Context, d *pageData, version, attempt int64) error {
	db := a.settings.DB.Reader()
	var err error
	if d.GoTopic, err = a.topics.GoTopic(ctx, d.Panel.ID, true); err != nil {
		return err
	}
	var pid int64
	var specRel string
	p := &projectView{}
	err = db.QueryRowContext(ctx, `SELECT p.id, p.version, f.rel_path FROM projects p JOIN files f ON f.id = p.spec_file
		WHERE p.topic_id = ?1 AND ?2 IN (0, p.version) ORDER BY p.version DESC LIMIT 1`, d.Panel.ID, version).Scan(&pid, &p.Version, &specRel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	d.Project = p
	rows, err := db.QueryContext(ctx, `SELECT id, rel_path FROM files WHERE owner_type = 'project' AND owner_id = ? AND kind = 'answer' ORDER BY rel_path`, pid)
	if err != nil {
		return err
	}
	defer rows.Close()
	var rels []string
	for rows.Next() {
		var f projectFile
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			return err
		}
		f.Rel = f.Name
		rels = append(rels, f.Rel)
		p.Files = append(p.Files, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(rels) > 0 {
		dir := path.Dir(rels[0])
		for _, rel := range rels { // go.mod sits at the project root; a starter file may be one folder down
			if path.Base(rel) == "go.mod" {
				dir = path.Dir(rel)
			}
		}
		p.Dir = a.shownPath(dir)
		for i := range p.Files {
			p.Files[i].Name = strings.TrimPrefix(p.Files[i].Name, dir+"/")
		}
	}
	var spec schema.Project
	if b, err := a.root.ReadFile(specRel); err != nil {
		slog.Warn("reading project spec", "path", specRel, "error", err)
		d.Error = a.fileError(err, "msg.file.project_spec_missing", specRel)
	} else if err := json.Unmarshal(b, &spec); err != nil {
		slog.Warn("parsing project spec", "path", specRel, "error", err)
		d.Error = a.t("msg.project.spec_unreadable", specRel)
	} else {
		p.Brief = render.Markdown([]byte(spec.Brief))
	}

	var repRel string
	err = db.QueryRowContext(ctx, `SELECT f.rel_path FROM project_evaluations e JOIN files f ON f.id = e.report_file
		WHERE e.project_id = ?1 AND ?2 IN (0, e.attempt) ORDER BY e.attempt DESC LIMIT 1`, pid, attempt).Scan(&repRel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var rep projects.Report
	if b, err := a.root.ReadFile(repRel); err != nil {
		slog.Warn("reading project report", "path", repRel, "error", err)
		d.Error = a.fileError(err, "msg.file.project_report_missing", repRel)
		return nil
	} else if err := json.Unmarshal(b, &rep); err != nil {
		slog.Warn("parsing project report", "path", repRel, "error", err)
		d.Error = a.t("msg.project.report_unreadable", repRel)
		return nil
	}
	p.Report = &rep
	p.Notes = render.Markdown([]byte(rep.TeachingNotes))
	for _, c := range rep.Criteria {
		p.AIPoints[0] += c.Awarded
		p.AIPoints[1] += c.Max
	}
	for _, raw := range rep.Errors {
		var e projectError
		if json.Unmarshal(raw, &e) == nil {
			p.Errors = append(p.Errors, e)
		}
	}
	return nil
}
