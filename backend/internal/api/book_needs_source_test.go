package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/repository"
)

func TestToAPIBookSerializesNeedsSource(t *testing.T) {
	sourceID := uuid.New()
	bookURL := "https://www.sudugu520.com/426/"

	cases := []struct {
		name            string
		book            *repository.Book
		wantNeedsSource bool
	}{
		{
			name: "online book without active source needs source",
			book: &repository.Book{
				ID:       uuid.New(),
				Name:     "从金刚功开始肉身成圣",
				Author:   "作者：不偷半日闲",
				BookType: repository.BookTypeOnline,
				Status:   repository.BookStatusUnknown,
			},
			wantNeedsSource: true,
		},
		{
			name: "online book with active source does not need source",
			book: &repository.Book{
				ID:             uuid.New(),
				Name:           "从金刚功开始肉身成圣",
				Author:         "不偷半日闲",
				BookType:       repository.BookTypeOnline,
				Status:         repository.BookStatusUnknown,
				ActiveSourceID: &sourceID,
				ActiveBookURL:  &bookURL,
			},
			wantNeedsSource: false,
		},
		{
			name: "local book without active source does not need source",
			book: &repository.Book{
				ID:       uuid.New(),
				Name:     "本地小说",
				Author:   "作者",
				BookType: repository.BookTypeLocal,
				Status:   repository.BookStatusUnknown,
			},
			wantNeedsSource: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeJSON(rec, http.StatusOK, toAPIBook(tc.book, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			var decoded struct {
				NeedsSource    *bool      `json:"needs_source"`
				ActiveSourceID *uuid.UUID `json:"active_source_id"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.NeedsSource == nil {
				t.Fatalf("needs_source omitted from JSON: %s", rec.Body.String())
			}
			if *decoded.NeedsSource != tc.wantNeedsSource {
				t.Fatalf("needs_source = %v, want %v", *decoded.NeedsSource, tc.wantNeedsSource)
			}
		})
	}
}
