package httpserver

import (
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"learninghub/internal/render"
)

// tsvField keeps a rendered card on one TSV line: entities stay HTML-equivalent (a newline inside <pre> survives).
var tsvField = strings.NewReplacer("\t", "&#9;", "\r", "", "\n", "&#10;")

// writeCardsTSV writes the non-retired cards matched by where (on f or t) as an Anki import file (T21.8).
func writeCardsTSV(w http.ResponseWriter, db *sql.DB, r *http.Request, where string, id int64, filename string) error {
	rows, err := db.QueryContext(r.Context(), `SELECT f.front, f.back FROM flashcards f JOIN topics t ON t.id = f.topic_id
		WHERE f.retired_at IS NULL AND `+where+` = ? ORDER BY t.ord, f.topic_id, f.id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/tab-separated-values; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	if _, err := io.WriteString(w, "#separator:tab\n#html:true\n"); err != nil {
		return err
	}
	for rows.Next() {
		var front, back string
		if err := rows.Scan(&front, &back); err != nil {
			return err
		}
		line := tsvField.Replace(string(render.Markdown([]byte(front)))) + "\t" + tsvField.Replace(string(render.Markdown([]byte(back)))) + "\n"
		if _, err := io.WriteString(w, line); err != nil {
			return err
		}
	}
	return rows.Err()
}

// exportCards serves GET /topics/{id}/cards.tsv and GET /roadmaps/{id}/export/cards.tsv.
func (a *app) exportCards(owner string) http.HandlerFunc {
	nameQ, where := `SELECT slug FROM topics WHERE id = ?`, "f.topic_id"
	if owner == "roadmap" {
		nameQ, where = `SELECT slug FROM roadmaps WHERE id = ?`, "t.roadmap_id"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		db := a.settings.DB.Reader()
		var name string
		err := db.QueryRowContext(r.Context(), nameQ, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err == nil {
			err = writeCardsTSV(w, db, r, where, id, name+"-cards.tsv")
		}
		if err != nil {
			slog.Error("exporting cards", owner, id, "error", err)
			// Once rows were written this only appends the message to a truncated file.
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		}
	}
}
