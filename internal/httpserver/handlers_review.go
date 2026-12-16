package httpserver

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/render"
)

// itemData is what the shared card-item / drill-item blocks need (T18.3); X is a cardRow or a topics.Drill.
type itemData struct {
	TopicID int64
	CSRF    string
	Return  string // "review" sends the grade back to /review; "" = the topic page
	X       any
}

// showReview is the daily review session (T18.3): due items of every active topic one at a time,
// cards first, then drills (run_tests only). ?topic=&answer= reveals a drill just answered.
func (a *app) showReview(w http.ResponseWriter, r *http.Request) {
	d := &pageData{Title: a.t("msg.title.review"), RunTests: a.settings.RunTests}
	if q := r.URL.Query(); q.Has("answer") {
		topicID, err1 := strconv.ParseInt(q.Get("topic"), 10, 64)
		ansID, err2 := strconv.ParseInt(q.Get("answer"), 10, 64)
		if err1 != nil || err2 != nil {
			http.NotFound(w, r)
			return
		}
		ans, err := a.topics.DrillAnswer(r.Context(), topicID, ansID)
		if errors.Is(err, domain.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.Error("loading drill answer", "topic", topicID, "answer", ansID, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
		d.Reveal, d.RevealTopic = newReveal(ans), topicID
		a.render(w, http.StatusOK, "review", "layout", d)
		return
	}
	if r.URL.Query().Has("continue") { // T22.12: a new session starts now
		http.SetCookie(w, &http.Cookie{Name: "review_from", Value: strconv.FormatInt(time.Now().Unix(), 10), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/review", http.StatusSeeOther)
		return
	}
	var err error
	if d.Next, d.Left, err = a.topics.NextDue(r.Context(), time.Now(), a.settings.RunTests); err != nil {
		slog.Error("loading next review item", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if d.CardStats, err = a.topics.CardStats(r.Context(), time.Now().AddDate(0, 0, -30)); err != nil {
		slog.Error("loading card stats", "error", err) // the session still works without them
	}
	if d.Activity, err = a.activityGrid(r.Context(), time.Now()); err != nil {
		slog.Error("loading activity", "error", err) // the session still works without it
	}
	if d.Next != nil {
		now := time.Now()
		from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		if c, err := r.Cookie("review_from"); err == nil {
			if sec, err := strconv.ParseInt(c.Value, 10, 64); err == nil && time.Unix(sec, 0).After(from) {
				from = time.Unix(sec, 0)
			}
		}
		d.SessionSize = cmp.Or(a.settings.Review.SessionSize, 20)
		if n, err := a.topics.SessionDone(r.Context(), from); err != nil {
			slog.Error("counting session items", "error", err) // no limit then
		} else if n >= d.SessionSize {
			d.SessionEnd, d.Next = true, nil
		}
	}
	switch {
	case d.SessionEnd:
	case d.Next != nil && d.Next.Card != nil:
		c := d.Next.Card
		d.NextCard = &cardRow{c.ID, c.Box, c.From, render.Markdown([]byte(c.Front)), render.Markdown([]byte(c.Back))}
	case d.Next == nil:
		rc := a.settings.Review
		if d.Review, err = a.topics.Review(r.Context(), cmp.Or(rc.ScoreBelow, 70), cmp.Or(rc.StaleDays, 14), time.Now()); err != nil {
			slog.Error("loading review list", "error", err) // «done» still shows
		}
	}
	a.render(w, http.StatusOK, "review", "layout", d)
}
