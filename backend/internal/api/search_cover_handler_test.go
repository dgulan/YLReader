package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/service"
)

func TestSearchCoverValidation(t *testing.T) {
	s := &Server{Books: service.NewBookService(nil, nil, nil)}
	uid := uuid.New()
	reqWithUser := func(target string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		return r.WithContext(context.WithValue(r.Context(), ctxUserID, uid))
	}

	for _, tc := range []struct {
		name string
		url  string
		want int
	}{
		{"missing-source-id", "/api/v1/search/cover?url=https://img.example/a.jpg", http.StatusBadRequest},
		{"bad-source-id", "/api/v1/search/cover?source_id=not-a-uuid&url=https://img.example/a.jpg", http.StatusBadRequest},
		{"missing-url", "/api/v1/search/cover?source_id=" + uuid.NewString(), http.StatusBadRequest},
		{"overlong-url", "/api/v1/search/cover?source_id=" + uuid.NewString() + "&url=https://img.example/" + strings.Repeat("a", 2050), http.StatusBadRequest},
		{"overlong-book-url", "/api/v1/search/cover?source_id=" + uuid.NewString() + "&url=https://img.example/a.jpg&book_url=https://b.example/" + strings.Repeat("a", 2050), http.StatusBadRequest},
		{"valid-params-without-fetcher-returns-404", "/api/v1/search/cover?source_id=" + uuid.NewString() + "&url=https://img.example/a.jpg", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.SearchCover(rec, reqWithUser(tc.url))
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
