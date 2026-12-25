package httpserver

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata" // zone names must work on a host without a zone database

	"learninghub/internal/store"
)

// The user's time zone in server mode (T24.10): it sets the times shown and where a day starts. Stored
// data stays UTC. Local mode has no such setting and uses the machine's zone.

const timezoneKey = "timezone"

// loadZone finds an IANA zone. "" and "Local" are refused: Go reads them as UTC and the host's zone.
func loadZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, false
	}
	loc, err := time.LoadLocation(name)
	return loc, err == nil
}

// savedZone is the user's zone; nil when none is stored yet.
func savedZone(ctx context.Context, db *store.DB) *time.Location {
	var name string
	if err := db.Reader().QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, timezoneKey).Scan(&name); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("reading timezone", "error", err)
		}
		return nil
	}
	loc, ok := loadZone(name)
	if !ok {
		slog.Error("stored timezone is unknown", "timezone", name)
		return nil
	}
	return loc
}

// SavedZone is the zone of a server user's day; the host's until one is stored.
func SavedZone(ctx context.Context, db *store.DB) *time.Location {
	if loc := savedZone(ctx, db); loc != nil {
		return loc
	}
	return time.Local
}

// zone is the zone this app shows times in and starts days in.
func (a *app) zone() *time.Location {
	if loc := a.loc.Load(); loc != nil {
		return loc
	}
	return time.Local
}

func (a *app) now() time.Time { return time.Now().In(a.zone()) }

// saveTimezone stores the user's zone. auto=1 is app.js reporting the browser's zone: it never replaces
// a stored one, so a choice made in the settings stays.
func (a *app) saveTimezone(w http.ResponseWriter, r *http.Request) {
	name, auto := strings.TrimSpace(r.FormValue("timezone")), r.FormValue("auto") == "1"
	if _, ok := loadZone(name); !ok {
		if auto {
			http.Error(w, a.t("settings.timezone.invalid"), http.StatusUnprocessableEntity)
			return
		}
		a.renderSettings(w, r, http.StatusUnprocessableEntity, a.t("settings.timezone.invalid"))
		return
	}
	onConflict := `DO UPDATE SET value = excluded.value`
	if auto {
		onConflict = `DO NOTHING`
	}
	a.zoneMu.Lock()
	defer a.zoneMu.Unlock()
	if _, err := a.settings.DB.Writer().ExecContext(r.Context(),
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) `+onConflict, timezoneKey, name); err != nil {
		slog.Error("saving timezone", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if loc := savedZone(r.Context(), a.settings.DB); loc != nil {
		a.loc.Store(loc)
	}
	if auto {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/settings#timezone", http.StatusSeeOther)
}
