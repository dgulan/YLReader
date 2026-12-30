package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/api/browsercontract"
	"yreader/backend/internal/service"
)

const browserCookieName = "__Host-ylreader_sid"
const browserCSRFHeader = "X-YLReader-CSRF"
const browserAccountHeader = "X-YLReader-Account"
const browserDeviceHeader = "X-YLReader-Session"
const browserAuthPrefix = "/api/v1/auth/"

// BrowserAuth is the v2, same-origin HTTPS boundary. Until the v2
// startup/route/contract cutover is performed, it is not the legacy server's
// authentication middleware. It never accepts bearer or query credentials.
type BrowserAuth struct {
	sessions       *service.BrowserSessions
	primary        BrowserEntrance
	loginBudget    browserLoginBudget
	loginLimiter   browserLoginRate
	accountLimiter browserLoginRate
	now            func() time.Time
}

func NewBrowserAuth(sessions *service.BrowserSessions, origin string) (*BrowserAuth, error) {
	e, err := NewBrowserEntrance([]string{origin}, "")
	if err != nil {
		return nil, err
	}
	return NewBrowserAuthWithEntrance(sessions, e)
}
func NewBrowserAuthWithEntrance(sessions *service.BrowserSessions, e BrowserEntrance) (*BrowserAuth, error) {
	if sessions == nil || len(e.origins) == 0 {
		return nil, errors.New("browser session boundary unavailable")
	}
	return &BrowserAuth{sessions: sessions, primary: e, now: time.Now}, nil
}

// Match the existing Nginx protection: sustained 10 requests/minute with
// an immediate burst of six. Only the actual direct peer selects a bucket.
type browserLoginRate struct {
	mu          sync.Mutex
	lastCleanup time.Time
	buckets     map[netip.Addr]browserLoginBucket
	overflow    browserLoginBucket
}
type browserLoginBucket struct {
	at     time.Time
	credit float64
}

func (l *browserLoginRate) allow(at time.Time, addr string) bool {
	ip, ok := browserPeer(addr)
	if !ok {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[netip.Addr]browserLoginBucket)
	}
	if at.Sub(l.lastCleanup) >= time.Minute {
		for k, b := range l.buckets {
			if at.Sub(b.at) >= 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastCleanup = at
	}
	b, exists := l.buckets[ip]
	if !exists && len(l.buckets) >= browserLoginEntries {
		l.overflow, ok = consumeBrowserBudget(l.overflow, at, 2, 1.0/10)
		return ok
	}
	b, ok = consumeBrowserBudget(b, at, 6, 1.0/6)
	l.buckets[ip] = b
	return ok
}

func requestBrowserSecret(r *http.Request) string {
	var value string
	n := 0
	for _, c := range r.CookiesNamed(browserCookieName) {
		n++
		value = c.Value
	}
	if n != 1 {
		return ""
	}
	return value
}

func (b *BrowserAuth) sameOriginWrite(r *http.Request) bool {
	header := r.Header.Values(browserCSRFHeader)
	if len(header) != 1 || header[0] != "1" {
		return false
	}
	if fetch := r.Header.Values("Sec-Fetch-Site"); len(fetch) > 0 && (len(fetch) != 1 || fetch[0] != "same-origin") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 0 {
		return len(origins) == 1 && func() bool {
			a, _, err := browserOrigin(origins[0])
			return err == nil && "https://"+a == browserTarget(r).origin
		}()
	}
	ref := r.Header.Values("Referer")
	if len(ref) != 1 {
		return false
	}
	o, ok := browserReferer(ref[0])
	return ok && o == browserTarget(r).origin
}

func browserUnsafe(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

// A shared cookie can change even when the next login belongs to the same user.
// Both non-secret identifiers must match the authenticated session exactly once.
func browserSessionChanged(h http.Header, principal service.BrowserPrincipal) bool {
	owner := h.Values(browserAccountHeader)
	device := h.Values(browserDeviceHeader)
	return len(owner) != 1 || owner[0] != principal.UserID.String() ||
		len(device) != 1 || device[0] != principal.DeviceSessionID.String()
}

func (b *BrowserAuth) rejectAuth(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrUnauthorized) || errors.Is(err, service.ErrInvalidCredentials) {
		writeErrorCode(w, r, http.StatusUnauthorized, "unauthorized")
		return
	}
	// Database/unexpected errors are not a credential rejection. Do not log
	// session secrets, underlying query text or submitted payloads here.
	writeErrorCode(w, r, http.StatusServiceUnavailable, "service_unavailable")
}

func setBrowserCookie(w http.ResponseWriter, s string, info service.BrowserSessionInfo) {
	c := http.Cookie{Name: browserCookieName, Value: s, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if info.Persistent {
		c.Expires = info.ExpiresAt
		c.MaxAge = max(1, int(time.Until(info.ExpiresAt)/time.Second))
	}
	http.SetCookie(w, &c)
}

func clearBrowserCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: browserCookieName, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0)})
}

func accountResponse(a service.BrowserAccount) browsercontract.User {
	return browsercontract.User{Id: a.ID, Username: a.Username, Role: browsercontract.UserRole(a.Role), DisplayName: a.DisplayName, CreatedAt: a.CreatedAt, LastLoginAt: a.LastLoginAt}
}

// Handler meters all protected writes before reading the body, even login.
// next must be a v2 product router (no other auth middleware). Public
// health routes may be mounted outside this boundary, never arbitrary API routes.
func (b *BrowserAuth) Handler(next http.Handler) http.Handler {
	return b.defaultEntrance(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if browserUnsafe(r.Method) && !b.sameOriginWrite(r) {
			writeErrorCode(w, r, http.StatusForbidden, "forbidden")
			return
		}
		path := r.URL.Path
		if path == browserAuthPrefix+"login" && r.Method == http.MethodPost {
			if !b.loginLimiter.allow(b.now(), r.RemoteAddr) {
				w.Header().Set("Retry-After", "6")
				writeErrorCode(w, r, http.StatusTooManyRequests, "rate_limited")
				return
			}
			var req browsercontract.LoginRequest
			if err := decodeBrowserBody(w, r, &req, "username", "password"); err != nil {
				writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
				return
			}
			if len(req.Username) > 256 || strings.IndexByte(req.Username, 0) >= 0 {
				writeErrorCode(w, r, http.StatusUnauthorized, "unauthorized")
				return
			}
			// A slow or malformed request body must not hold a global
			// authentication-work slot. Only parsed inputs reach this gate.
			release, ok := b.loginBudget.enter(b.now())
			if !ok {
				w.Header().Set("Retry-After", "6")
				writeErrorCode(w, r, http.StatusTooManyRequests, "rate_limited")
				return
			}
			defer release()
			authCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			key, keyErr := b.sessions.LoginAccountKey(authCtx, req.Username)
			if keyErr != nil {
				b.rejectAuth(w, r, keyErr)
				return
			}
			if ok, retryAfter := b.loginBudget.accountForPeer(b.now(), browserTarget(r).origin, r.RemoteAddr, key); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeErrorCode(w, r, http.StatusTooManyRequests, "rate_limited")
				return
			}
			u, i, secret, err := b.sessions.Login(authCtx, req.Username, req.Password, req.Remember != nil && *req.Remember)
			if err != nil {
				b.rejectAuth(w, r, err)
				return
			}
			if audit, ok := r.Context().Value(ctxAuditUser).(*auditUser); ok {
				audit.id = u.ID
			}
			setBrowserCookie(w, secret, i)
			w.Header().Set(browserDeviceHeader, i.ID.String())
			writeJSON(w, http.StatusOK, accountResponse(u))
			return
		}
		if path == browserAuthPrefix+"refresh" {
			writeErrorCode(w, r, http.StatusNotFound, "not_found")
			return
		}
		principal, err := b.sessions.Authenticate(r.Context(), requestBrowserSecret(r))
		if err == nil {
			if audit, ok := r.Context().Value(ctxAuditUser).(*auditUser); ok {
				audit.id = principal.UserID
			}
		}
		// Only GET /auth/me can recover the identifiers from a valid cookie.
		recoverSession := path == browserAuthPrefix+"me" && r.Method == http.MethodGet
		if err == nil && !recoverSession && browserSessionChanged(r.Header, principal) {
			writeErrorCode(w, r, http.StatusConflict, "session_account_changed")
			return
		}
		if path == browserAuthPrefix+"logout" && r.Method == http.MethodPost {
			if errors.Is(err, service.ErrUnauthorized) {
				clearBrowserCookie(w)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if err == nil {
				err = b.sessions.RevokeSelf(r.Context(), principal)
			}
			if err != nil {
				b.rejectAuth(w, r, err)
				return
			}
			// The session is already revoked in PostgreSQL; avoid unconditionally
			// clearing the shared cookie name in case another tab concurrently logged
			// in with a newer session.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err != nil {
			b.rejectAuth(w, r, err)
			return
		}
		switch {
		case recoverSession:
			a, e := b.sessions.Account(r.Context(), principal)
			if e != nil {
				b.rejectAuth(w, r, e)
				return
			}
			w.Header().Set(browserDeviceHeader, principal.DeviceSessionID.String())
			writeJSON(w, http.StatusOK, accountResponse(a))
		case path == browserAuthPrefix+"sessions" && r.Method == http.MethodGet:
			var after uuid.UUID
			if arg := r.URL.Query().Get("after"); arg != "" {
				if after, err = uuid.Parse(arg); err != nil {
					writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
					return
				}
			}
			result, e := b.sessions.List(r.Context(), principal, after)
			if e != nil {
				b.rejectAuth(w, r, e)
				return
			}
			out := make([]browsercontract.BrowserDeviceSession, 0, len(result))
			for _, i := range result {
				out = append(out, browsercontract.BrowserDeviceSession{Id: i.ID, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt, Persistent: i.Persistent})
			}
			writeJSON(w, http.StatusOK, out)
		case path == browserAuthPrefix+"sessions" && r.Method == http.MethodDelete:
			if err = b.sessions.RevokeAll(r.Context(), principal); err != nil {
				b.rejectAuth(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(path, browserAuthPrefix+"sessions/") && r.Method == http.MethodDelete:
			id, e := uuid.Parse(strings.TrimPrefix(path, browserAuthPrefix+"sessions/"))
			if e != nil {
				writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
				return
			}
			if e = b.sessions.Revoke(r.Context(), principal, id); e != nil {
				b.rejectAuth(w, r, e)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case path == browserAuthPrefix+"password" || path == browserAuthPrefix+"username" || path == browserAuthPrefix+"credentials" || path == browserAuthPrefix+"users" || strings.HasPrefix(path, browserAuthPrefix+"users/"):
			b.accountManagement(w, r, principal)
		case strings.HasPrefix(path, browserAuthPrefix):
			writeErrorCode(w, r, http.StatusNotFound, "not_found")
		default:
			if audit, ok := r.Context().Value(ctxAuditUser).(*auditUser); ok {
				audit.id = principal.UserID
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUserID, principal.UserID)))
		}
	}))
}
