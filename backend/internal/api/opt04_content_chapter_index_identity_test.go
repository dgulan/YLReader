//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT04ContentChapterIndexIdentity(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("requires 64-bit HTTP integer parsing")
	}
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local book does not use a book source")
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	status, raw := importBook(t, base, token, "one-chapter.txt", nil, nil, []byte("This fixture contains exactly one chapter."))
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	endpoint := base + "/books/" + book.Book.ID.String() + "/content"
	for _, tc := range []struct {
		name, index string
		status      int
	}{
		{"existing", "0", http.StatusOK},
		{"missing", "1", http.StatusNotFound},
		{"large_missing", "4294967296", http.StatusNotFound},
		{"negative", "-1", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doJSON(t, http.MethodGet, endpoint+"?chapter_index="+tc.index, token, nil)
			if status != tc.status {
				t.Fatalf("chapter index identity mismatch: status=%d want=%d, body=%s", status, tc.status, raw)
			}
			if status == http.StatusOK {
				var body api.ChapterContent
				if err := json.Unmarshal(raw, &body); err != nil || body.Content != "This fixture contains exactly one chapter." {
					t.Fatalf("unexpected content %q: %v", body.Content, err)
				}
			}
		})
	}
}
