package httpserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"learninghub/internal/accounts"
)

// SecurityManager holds server CSRF state and validates incoming requests (Section 8.1).
type SecurityManager struct {
	port      string
	csrfToken string
	// PublicOrigin (https://host[:port]) switches to server mode: Host and Origin are checked against it
	// and HSTS is sent. Empty = local mode (loopback names only).
	PublicOrigin string
	// Accounts (server mode) puts every route except /login, /forgot, /invite/, /healthz and /static/ behind a session (T23.2).
	Accounts *accounts.Store
	// Mail (server mode) sends an account email in the background: kind is a mail.* catalog entry, token the link's
	// token for "reset" and to an address ("" = the user's current one). nil = no SMTP server configured (FR-42).
	Mail        func(userID int64, to, kind, token string)
	Admin       AdminSource // server mode: the numbers behind /admin (T24.4)
	ImportLimit func(userID int64) int64
	Import      func(ctx context.Context, userID int64, r io.Reader) (swapped bool, err error) // server mode: empty-account ZIP import (T24.7)
	MaxUpload   int64                                                                          // roadmap file size limit: config limits.max_roadmap_bytes
	// TooLarge answers a body over the limit; nil = a plain 413. Set it before serving (CR-77, CR-103).
	TooLarge http.HandlerFunc
}

// NewSecurityManager generates a cryptographically secure 256-bit CSRF token for the session.
func NewSecurityManager(listenAddr string) (*SecurityManager, error) {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		port = "8787"
	}

	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return nil, fmt.Errorf("generating csrf token: %w", err)
	}

	return &SecurityManager{
		port:      port,
		csrfToken: hex.EncodeToString(tokenBytes[:]),
		MaxUpload: 1 << 20,
	}, nil
}

// CSRFToken returns the active session CSRF token.
func (sm *SecurityManager) CSRFToken() string {
	return sm.csrfToken
}

// SecurityMiddleware enforces Host, Origin, Sec-Fetch-Site, CSRF, and CSP controls.
func (sm *SecurityManager) SecurityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Host header validation (Anti-DNS Rebinding)
		host := r.Host
		if sm.PublicOrigin != "" {
			// X-Forwarded-Host counts only from a loopback peer, i.e. the reverse proxy (never a direct client).
			if fh := r.Header.Get("X-Forwarded-Host"); fh != "" && isLoopback(r.RemoteAddr) {
				host = fh
			}
			if !strings.EqualFold("https://"+host, sm.PublicOrigin) {
				http.Error(w, "Forbidden: Invalid Host header", http.StatusForbidden)
				return
			}
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		} else if h, p, err := net.SplitHostPort(host); err == nil {
			host = h
			// Require the configured port if specified in the Host header (CR-I1).
			if sm.port != "" && p != sm.port {
				http.Error(w, "Forbidden: Invalid Host port", http.StatusForbidden)
				return
			}
		}
		if sm.PublicOrigin == "" && host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "Forbidden: Invalid Host header", http.StatusForbidden)
			return
		}

		// 2. Set strict response security headers
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// same-origin, not no-referrer: under no-referrer browsers send "Origin: null" on same-origin POSTs, which step 4B rejects.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/static/") {
			// no-cache, not max-age: after an upgrade a cached app.css/js would not match the new pages (T9.14 seen in a browser).
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin") // CR-48: no cross-site <img>/<script> of /files/{id}

		// 2b. Sign-in gate (server mode): a session resolves to a user and its own CSRF token (FR-4, FR-7).
		expected := sm.csrfToken
		if sm.Accounts != nil {
			if sess, ok := sm.session(r); ok {
				expected = sess.CSRF
				w = &sessWriter{ResponseWriter: w, csrf: sess.CSRF, admin: sess.Admin}
				r = r.WithContext(context.WithValue(r.Context(), userKey{}, sess.UserID))
			} else if !publicPath(r.URL.Path) {
				if r.Header.Get("HX-Request") != "" || strings.Contains(r.Header.Get("Accept"), "json") {
					http.Error(w, "Unauthorized", http.StatusUnauthorized)
				} else {
					http.Redirect(w, r, loginURL(r), http.StatusSeeOther)
				}
				return
			}
		}

		// Cross-site reads: only top-level navigations (a link to the hub) are allowed (CR-48).
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.Header.Get("Sec-Fetch-Dest") != "document" {
			http.Error(w, "Forbidden: Cross-site request rejected", http.StatusForbidden)
			return
		}

		// 3. Enforce request body limits (MaxUpload for roadmap drafts, more for long texts, 64KB default).
		// Must run before the CSRF check: r.FormValue reads the body.
		maxBytes := int64(64 * 1024)
		if strings.HasPrefix(r.URL.Path, "/roadmaps/drafts") {
			maxBytes = sm.MaxUpload + 64<<10 // file plus multipart overhead; the service enforces the exact limit
		} else if r.URL.Path == "/settings/import" && sm.ImportLimit != nil {
			maxBytes = sm.ImportLimit(UserID(r)) + 64<<10 // file plus multipart overhead; ImportBackup enforces the exact limit
		} else if strings.HasPrefix(r.URL.Path, "/topics/") && (strings.HasSuffix(r.URL.Path, "/notes") || strings.HasSuffix(r.URL.Path, "/jobs/recall")) || strings.HasPrefix(r.URL.Path, "/files/") && strings.HasSuffix(r.URL.Path, "/edit") {
			maxBytes = 1 << 20 // CR-77: 64 KiB raw is 192 KiB URL-encoded; the rest is room for the handlers' 422, which keeps the text
		}
		// Fast rejection if Content-Length exceeds limit (CR-I2)
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		if r.ContentLength > maxBytes {
			sm.tooLarge(w, r)
			return
		}

		// 4. For state-changing methods (POST, PUT, DELETE, PATCH), enforce Origin, Sec-Fetch-Site, and CSRF
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			// A. Check Sec-Fetch-Site (Fetch Metadata defense-in-depth)
			secFetchSite := r.Header.Get("Sec-Fetch-Site")
			if secFetchSite == "cross-site" || secFetchSite == "same-site" {
				http.Error(w, "Forbidden: Cross-site request rejected", http.StatusForbidden)
				return
			}

			// B. Check Origin if present
			origin := r.Header.Get("Origin")
			if origin != "" {
				if origin == "null" {
					http.Error(w, "Forbidden: Null origin is not allowed", http.StatusForbidden)
					return
				}

				// Only allow origins explicitly matching the listening port (CR-I1).
				validOrigins := []string{
					"http://127.0.0.1:" + sm.port,
					"http://localhost:" + sm.port,
					"http://[::1]:" + sm.port,
				}
				if sm.PublicOrigin != "" {
					validOrigins = []string{sm.PublicOrigin}
				} else if sm.port == "80" {
					validOrigins = append(validOrigins, "http://127.0.0.1", "http://localhost", "http://[::1]")
				}

				originValid := false
				for _, vo := range validOrigins {
					if strings.EqualFold(origin, vo) {
						originValid = true
						break
					}
				}

				if !originValid {
					http.Error(w, "Forbidden: Invalid Origin header", http.StatusForbidden)
					return
				}
			}

			// Pre-parse form bodies for both header and form-based CSRF paths (CR-I2)
			// so that MaxBytesReader triggers 413 instead of FormValue silently dropping data.
			ct := r.Header.Get("Content-Type")
			if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
				err := r.ParseMultipartForm(1 << 20)
				if r.MultipartForm != nil { // net/http cleans up only its own request, and r may be a copy (CR-139)
					defer r.MultipartForm.RemoveAll()
				}
				if err != nil {
					var tooBig *http.MaxBytesError
					if errors.As(err, &tooBig) {
						sm.tooLarge(w, r)
						return
					}
				}
			}

			// C. CSRF Token verification
			// Check X-CSRF-Token header first (htmx), then fallback to form field
			submittedToken := r.Header.Get("X-CSRF-Token")
			if submittedToken == "" {
				submittedToken = r.FormValue("csrf_token")
			}

			if !validCSRF(submittedToken, expected) {
				w.Header().Set("X-CSRF-Stale", "1") // app.js reloads to pick up the new token (CR-20)
				if r.Header.Get("HX-Request") != "" {
					http.Error(w, "Forbidden: Invalid or missing CSRF token", http.StatusForbidden)
					return
				}
				// A plain form posted from a page loaded before a restart: explain instead of a bare «Forbidden» (T13.8).
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, csrfStalePage)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (sm *SecurityManager) tooLarge(w http.ResponseWriter, r *http.Request) {
	if sm.TooLarge != nil {
		sm.TooLarge(w, r)
		return
	}
	http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
}

// csrfStalePage is in both UI languages: the middleware runs before the app knows which one is chosen.
const csrfStalePage = `<!doctype html><html lang="fa" dir="rtl"><head><meta charset="utf-8"><title>نشست منقضی شده · Session expired</title></head>
<body><p>نشست منقضی شده است؛ صفحه را تازه کنید و دوباره بفرستید.</p><p><a href="/topics">بازگشت به موضوع‌ها</a></p>
<p lang="en" dir="ltr">The session has expired; reload the page and submit again. <a href="/topics">Back to topics</a></p></body></html>`

func validCSRF(token, expected string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

// loginURL sends the browser to sign in and back to r's page. A POST has no page to go back to, except an
// answer save: its editor has the same path and still holds the text (CR-145).
func loginURL(r *http.Request) string {
	if r.Method == http.MethodGet || r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/files/") && strings.HasSuffix(r.URL.Path, "/edit") {
		return "/login?next=" + url.QueryEscape(r.URL.RequestURI())
	}
	return "/login"
}

const sessionCookie = "hub_session"

// notify emails the user when mail is set up.
func (sm *SecurityManager) notify(userID int64, to, kind string) {
	if sm.Mail != nil {
		sm.Mail(userID, to, kind, "")
	}
}

type userKey struct{}

// UserID is the signed-in user of a request (0 outside server mode).
func UserID(r *http.Request) int64 { id, _ := r.Context().Value(userKey{}).(int64); return id }

func (sm *SecurityManager) session(r *http.Request) (accounts.Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return accounts.Session{}, false
	}
	return sm.Accounts.Lookup(c.Value)
}

func publicPath(p string) bool {
	return p == "/healthz" || p == "/favicon.ico" || p == "/login" || p == "/forgot" || strings.HasPrefix(p, "/static/") || strings.HasPrefix(p, "/invite/")
}

// sessWriter hands the session's CSRF token and admin flag to render, which has no request.
type sessWriter struct {
	http.ResponseWriter
	csrf  string
	admin bool
}

func (w *sessWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// csrfFor is the token a page rendered to w must carry.
func (sm *SecurityManager) csrfFor(w http.ResponseWriter) (string, bool) {
	if sw, ok := w.(*sessWriter); ok {
		return sw.csrf, true
	}
	return sm.csrfToken, false
}

// isAdmin reports whether w answers a signed-in admin.
func isAdmin(w http.ResponseWriter) bool { sw, ok := w.(*sessWriter); return ok && sw.admin }

// clientIP is the peer, or the last X-Forwarded-For entry (the proxy's) when the peer is loopback.
func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	if isLoopback(r.RemoteAddr) {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			return strings.TrimSpace(f[strings.LastIndex(f, ",")+1:])
		}
	}
	return h
}

func isLoopback(remoteAddr string) bool {
	h, _, err := net.SplitHostPort(remoteAddr)
	ip := net.ParseIP(h)
	return err == nil && ip != nil && ip.IsLoopback()
}
