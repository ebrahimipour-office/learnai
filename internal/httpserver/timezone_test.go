package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"learninghub/internal/httpserver"
)

// AC-10: local mode keeps the machine's zone; it has neither the setting nor the route, and a stored zone (from
// a server backup) is ignored.
func TestTimezoneLocalMode(t *testing.T) {
	zone := "Pacific/Kiritimati"
	if _, off := time.Now().Zone(); off == 14*3600 {
		zone = "Asia/Tehran"
	}
	e := newEnv(t, func(s *httpserver.Settings) {
		if _, err := s.DB.Writer().Exec(`INSERT INTO meta (key, value) VALUES ('timezone', ?), ('ui_language', 'en')`, zone); err != nil {
			t.Fatal(err)
		}
	})
	if rec := e.post("/settings/timezone", url.Values{"timezone": {zone}}, false); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("local mode has the time zone route: %d", rec.Code)
	}
	b := e.do(httptest.NewRequest(http.MethodGet, "/settings", nil)).Body.String()
	if strings.Contains(b, `id="timezone"`) || strings.Contains(b, "data-ask-zone") {
		t.Error("local mode shows the time zone setting")
	}
	if want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04"); !strings.Contains(b, want) { // the ack of newEnv
		t.Errorf("settings lack the machine's time %q", want)
	}
}
