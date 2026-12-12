package httpserver

import (
	"log/slog"
	"net/http"
	"time"
)

// showInsights is /insights (T21.3): weakest rubric categories and error types per week.
func (a *app) showInsights(w http.ResponseWriter, r *http.Request) {
	d := &pageData{Title: a.t("msg.title.insights")}
	var err error
	if d.Insights, err = a.topics.Insights(r.Context(), time.Now()); err != nil {
		slog.Error("loading insights", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.render(w, http.StatusOK, "insights", "layout", d)
}
