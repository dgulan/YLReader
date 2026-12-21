//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestOPT15ProgressSavedTimestamp(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	uid, user, password := seedUser(t, db)
	token := login(t, base, user, password)
	src := seedSource(t, db, uid, "https://saved-clock.fixture.invalid", "{}")
	status, book := createBook(t, base, token, "保存时间回读", src, "https://saved-clock.fixture.invalid/book")
	if status != http.StatusCreated {
		t.Fatalf("create HTTP=%d", status)
	}
	path := base + "/books/" + book.ID.String() + "/progress"
	for _, tc := range []struct {
		name, stamp string
		version     int
	}{
		{"initial_nanoseconds", "2026-11-12T08:09:10.123456789+08:00", 1},
		{"update_nanoseconds", "2026-11-13T08:09:10.987654321Z", 2},
		{"microseconds_control", "2026-11-14T08:09:10.654321Z", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": tc.version, "client_updated_at": tc.stamp})
			h := map[string]string{"If-Match": fmt.Sprintf("%q", fmt.Sprint(tc.version))}
			status, raw := doJSONH(t, http.MethodPut, path, token, body, h)
			if status != http.StatusOK {
				t.Fatalf("PUT HTTP=%d: %s", status, raw)
			}
			put := decodeWave14[api.Progress](t, raw)
			status, raw = doJSON(t, http.MethodGet, path, token, nil)
			if status != http.StatusOK {
				t.Fatalf("GET HTTP=%d: %s", status, raw)
			}
			get := decodeWave14[api.Progress](t, raw)
			var stored time.Time
			if err := db.QueryRow(t.Context(), "SELECT client_updated_at FROM reading_progress WHERE user_id=$1 AND book_id=$2", uid, book.ID).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			stamp, err := time.Parse(time.RFC3339Nano, tc.stamp)
			if err != nil || !stored.Equal(stamp.Truncate(time.Microsecond)) || get.ClientUpdatedAt == nil || !get.ClientUpdatedAt.Equal(stored) || get.Version != tc.version+1 || put.Version != get.Version || get.CharOffset != tc.version || put.CharOffset != get.CharOffset {
				t.Fatalf("stored progress identity mismatch: PUT=%+v GET=%+v SQL=%s parse err=%v", put, get, stored, err)
			}
			status, _ = doJSONH(t, http.MethodPut, path, token, body, h)
			if status != http.StatusConflict {
				t.Fatalf("same stale version HTTP=%d", status)
			}
			if put.ClientUpdatedAt == nil || !put.ClientUpdatedAt.Equal(stored) {
				t.Fatalf("OPT15_PROGRESS_SAVED_TIME: PUT=%v GET=%v SQL=%v", put.ClientUpdatedAt, get.ClientUpdatedAt, stored)
			}
		})
	}
}
