package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSwitchSourceRejectsInvalidExpectedProgressVersion(t *testing.T) {
	s := NewServer(Deps{})
	uid := uuid.New()
	bookID := uuid.New()
	sourceID := uuid.New()
	body := `{"source_id":"` + sourceID.String() + `","dry_run":false,"expected_progress_version":0}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/books/"+bookID.String()+"/switch-source", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
	w := httptest.NewRecorder()
	s.SwitchSource(w, req, bookID)

	var resp ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusBadRequest || resp.Error.Code != ErrorCodeValidationError {
		t.Fatalf("got status=%d code=%q, want 400 validation_error", w.Code, resp.Error.Code)
	}
}
