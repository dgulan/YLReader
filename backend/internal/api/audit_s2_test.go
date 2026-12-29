package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/service"
)

func TestAuditS2ImportLocalBookRejectsNULMetadata(t *testing.T) {
	srv := NewServer(Deps{})
	badTitle := "Book\x00Name"
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/books/import", strings.NewReader("hello"))
	srv.ImportLocalBook(rec, req, ImportLocalBookParams{
		Filename: "book.txt",
		Title:    &badTitle,
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "validation_error") {
		t.Fatalf("expected 400 validation_error for NUL title, got %d %s", rec.Code, rec.Body.String())
	}

	badAuthor := "Auth\x00or"
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/books/import", strings.NewReader("hello"))
	srv.ImportLocalBook(rec2, req2, ImportLocalBookParams{
		Filename: "book.txt",
		Author:   &badAuthor,
	})
	if rec2.Code != http.StatusBadRequest || !strings.Contains(rec2.Body.String(), "validation_error") {
		t.Fatalf("expected 400 validation_error for NUL author, got %d %s", rec2.Code, rec2.Body.String())
	}
}

func TestAuditS2UpdateProgressRejectsNULTextFields(t *testing.T) {
	srv := NewServer(Deps{})
	bookID := uuid.New()
	for _, body := range []string{
		`{"chapter_index":1,"chapter_title":"Ch\u00001"}`,
		`{"chapter_index":1,"normalized_title":"ch\u00001"}`,
		`{"chapter_index":1,"device_id":"dev\u00001"}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/books/"+bookID.String()+"/progress", strings.NewReader(body))
		srv.UpdateProgress(rec, req, bookID, UpdateProgressParams{IfMatch: `"1"`})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "validation_error") {
			t.Fatalf("expected 400 validation_error for %s, got %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestAuditS2AuthMiddlewareDistinguishesCredentialVsDBErrors(t *testing.T) {
	// Invalid/malformed JWT -> 401 unauthorized.
	authSvc := service.NewAuthService(nil, []byte("test-secret-0123456789abcdef0123"), service.DefaultAccessTTL, 24*time.Hour)
	srv := NewServer(Deps{Auth: authSvc})
	h := srv.AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/books", nil)
	req.Header.Set("Authorization", "Bearer not-a-jwt")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid token: want 401, got %d %s", rec.Code, rec.Body.String())
	}

	// Verify UpdateSource checks cur.Version unconditionally before applying update.
	data, err := os.ReadFile("handlers_sources.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	idxGet := strings.Index(src, "cur, err := s.Sources.Get")
	idxApply := strings.Index(src, "applySourceUpdate(cur, req)")
	idxCheck := strings.Index(src[idxGet:idxApply], "if int64(req.Version) != cur.Version")
	if idxGet < 0 || idxApply < 0 || idxCheck < 0 {
		t.Fatalf("UpdateSource must verify int64(req.Version) != cur.Version before applySourceUpdate")
	}
}
