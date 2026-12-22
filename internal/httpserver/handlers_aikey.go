package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"learninghub/internal/accounts"
	"learninghub/internal/ai"
)

// KeyStore is the signed-in user's own AI key (server mode, T23.4). Save probes the provider first and
// stores nothing when the key is rejected; Delete also cancels the user's queued jobs.
type KeyStore interface {
	Info() (accounts.APIKey, bool)
	Save(ctx context.Context, key string) error
	Delete(ctx context.Context) error
}

// keyMissing is true in server mode while the user has no key or the provider rejected it.
func (a *app) keyMissing() bool {
	if a.settings.Keys == nil {
		return false
	}
	k, ok := a.settings.Keys.Info()
	return !ok || k.Invalid
}

func (a *app) aiKeyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /settings/ai", a.showAIKey)
	mux.HandleFunc("POST /settings/ai", a.saveAIKey)
	mux.HandleFunc("POST /settings/ai/delete", a.deleteAIKey)
}

func (a *app) aiKeyPage(w http.ResponseWriter, status int, errMsg string) {
	d := &pageData{Title: a.t("aikey.title"), Error: errMsg}
	if k, ok := a.settings.Keys.Info(); ok {
		d.KeyInfo = &k
	}
	a.render(w, status, "aikey", "layout", d)
}

func (a *app) showAIKey(w http.ResponseWriter, r *http.Request) { a.aiKeyPage(w, http.StatusOK, "") }

func (a *app) saveAIKey(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.FormValue("key")) // spaces only must not reach the probe (CR-96)
	if key == "" || len(key) > 512 {
		a.aiKeyPage(w, http.StatusUnprocessableEntity, a.t("aikey.err.empty"))
		return
	}
	switch err := a.settings.Keys.Save(r.Context(), key); {
	case errors.Is(err, ai.ErrAuthRequired):
		a.aiKeyPage(w, http.StatusUnprocessableEntity, a.t("aikey.err.rejected")) // never echo the key or the provider's text
	case err != nil:
		slog.Error("saving API key", "error", err)
		a.aiKeyPage(w, http.StatusBadGateway, a.t("aikey.err.probe"))
	default:
		http.Redirect(w, r, "/settings/ai?saved=1", http.StatusSeeOther)
	}
}

func (a *app) deleteAIKey(w http.ResponseWriter, r *http.Request) {
	if err := a.settings.Keys.Delete(r.Context()); err != nil {
		slog.Error("deleting API key", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings/ai", http.StatusSeeOther)
}
