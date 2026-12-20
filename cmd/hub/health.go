package main

import (
	"encoding/json"
	"net/http"

	"learninghub/internal/accounts"
)

const minFreeBytes = 100 << 20 // below this /healthz reports the disk as failing

// withHealth answers the public GET /healthz in server mode with DB and disk status only (FR-26);
// everything else goes to next.
func withHealth(acc *accounts.Store, dir string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Method != http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		res := map[string]string{"db": "ok", "disk": "ok"}
		if acc.Ping() != nil {
			res["db"] = "fail"
		}
		if free, err := freeBytes(dir); err != nil || free < minFreeBytes {
			res["disk"] = "fail"
		}
		code := http.StatusOK
		if res["db"] != "ok" || res["disk"] != "ok" {
			code = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(res)
	})
}
