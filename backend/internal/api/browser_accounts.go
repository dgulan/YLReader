package api

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"yreader/backend/internal/service"
)

func (b *BrowserAuth) accountError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, service.ErrAccountInput):
		writeErrorCode(w, r, 400, "validation_error")
	case errors.Is(err, service.ErrInvalidCredentials):
		writeErrorCode(w, r, 422, "invalid_current_password")
	case errors.Is(err, service.ErrAccountDenied):
		writeErrorCode(w, r, 403, "forbidden")
	case errors.Is(err, service.ErrAccountTarget):
		writeErrorCode(w, r, 404, "not_found")
	case errors.Is(err, service.ErrRenameUnavailable):
		writeErrorCode(w, r, 503, "account_rename_unavailable")
	case errors.Is(err, service.ErrAccountConflict):
		writeErrorCode(w, r, 409, "account_conflict")
	default:
		b.rejectAuth(w, r, err)
	}
}
func (b *BrowserAuth) accountManagement(w http.ResponseWriter, r *http.Request, p service.BrowserPrincipal) {
	if r.Method != http.MethodGet && !b.accountLimiter.allow(b.now(), r.RemoteAddr) {
		w.Header().Set("Retry-After", "6")
		writeErrorCode(w, r, 429, "rate_limited")
		return
	}
	decode := func(v any, fields ...string) bool {
		if decodeBrowserBody(w, r, v, fields...) != nil {
			writeErrorCode(w, r, 400, "validation_error")
			return false
		}
		return true
	}
	path := strings.TrimPrefix(r.URL.Path, browserAuthPrefix)
	switch {
	case path == "password" && r.Method == http.MethodPost:
		var req struct {
			Current string `json:"current_password"`
			Next    string `json:"new_password"`
		}
		if !decode(&req, "current_password", "new_password") {
			return
		}
		if err := b.sessions.ChangePassword(r.Context(), p, req.Current, req.Next); err != nil {
			b.accountError(w, r, err)
			return
		}
		clearBrowserCookie(w)
		w.WriteHeader(204)
	case path == "username" && r.Method == http.MethodPost:
		var req struct {
			Current  string `json:"current_password"`
			Username string `json:"new_username"`
		}
		if !decode(&req, "current_password", "new_username") {
			return
		}
		if err := b.sessions.RenameOwnAccount(r.Context(), p, req.Current, req.Username); err != nil {
			b.accountError(w, r, err)
			return
		}
		clearBrowserCookie(w)
		w.WriteHeader(http.StatusNoContent)
	case path == "credentials" && r.Method == http.MethodPost:
		// decodeBrowserBody enforces required fields and bounds. This new endpoint
		// additionally allows only these three exact string fields (not null).
		var fields map[string]json.RawMessage
		if !decode(&fields, "current_password") {
			return
		}
		values := map[string]string{}
		for key, raw := range fields {
			var value string
			if (key != "current_password" && key != "new_username" && key != "new_password") || string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
				writeErrorCode(w, r, 400, "validation_error")
				return
			}
			values[key] = value
		}
		if err := b.sessions.UpdateOwnCredentials(r.Context(), p, values["current_password"], values["new_username"], values["new_password"]); err != nil {
			b.accountError(w, r, err)
			return
		}
		clearBrowserCookie(w)
		w.WriteHeader(http.StatusNoContent)
	case path == "users" && r.Method == http.MethodGet:
		after := uuid.Nil
		var err error
		if val := r.URL.Query().Get("after"); val != "" {
			after, err = uuid.Parse(val)
			if err != nil {
				writeErrorCode(w, r, 400, "validation_error")
				return
			}
		}
		out, err := b.sessions.ListOrdinary(r.Context(), p, after)
		if err != nil {
			b.accountError(w, r, err)
			return
		}
		writeJSON(w, 200, out)
	case path == "users" && r.Method == http.MethodPost:
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !decode(&req, "username", "password") {
			return
		}
		out, err := b.sessions.CreateOrdinary(r.Context(), p, req.Username, req.Password)
		if err != nil {
			b.accountError(w, r, err)
			return
		}
		writeJSON(w, 201, out)
	case strings.HasPrefix(path, "users/") && r.Method == http.MethodPatch:
		id, err := uuid.Parse(strings.TrimPrefix(path, "users/"))
		if err != nil {
			writeErrorCode(w, r, 404, "not_found")
			return
		}
		var req struct {
			Disabled bool `json:"disabled"`
		}
		if !decode(&req, "disabled") {
			return
		}
		if err = b.sessions.SetOrdinaryDisabled(r.Context(), p, id, req.Disabled); err != nil {
			b.accountError(w, r, err)
			return
		}
		w.WriteHeader(204)
	default:
		writeErrorCode(w, r, 404, "not_found")
	}
}
