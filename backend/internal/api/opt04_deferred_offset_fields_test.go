//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT04DeferredOffsetOnlyChangesOffset(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ratio, percent float64
		offset         int
	}{
		{"rounded_zero", 0.004, 0, 2},
		{"ordinary_percent", 0.25, 0.13, 125},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt04-offset.fixture.invalid"
			mock := newTOCMock(map[string]string{origin + "/c1": "<p>" + strings.Repeat("山", 500) + "</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, msRules)
			status, book := createBook(t, base, token, "Offset witness", src, origin+"/book")
			if status != http.StatusCreated {
				t.Fatal(status)
			}
			insertChapters(t, db, book.ID, src, 200, origin+"/c%d")
			execWave14(t, db, "UPDATE books SET total_chapters=200 WHERE id=$1", book.ID)
			path := base + "/books/" + book.ID.String() + "/progress"
			status, raw := doJSONH(t, http.MethodPut, path, token, mustJSON(t, map[string]any{
				"chapter_index": 0, "chapter_title": "第一章", "normalized_title": "n:1", "char_offset": 0,
				"chapter_ratio": tc.ratio, "client_updated_at": "2026-12-01T12:01:00Z", "device_id": "test-reader",
			}), map[string]string{"If-Match": "\"1\""})
			if status != http.StatusOK {
				t.Fatalf("PUT %d: %s", status, raw)
			}
			before := decodeWave14[api.Progress](t, raw)
			if before.ProgressPercent == nil || *before.ProgressPercent != tc.percent || before.CharOffset != 0 || before.Version != 2 {
				t.Fatalf("save fixture mismatch: %s", raw)
			}
			for i := 0; i < 2; i++ {
				status, content := getContent(t, base, token, book.ID.String(), "?chapter_index=0")
				if status != http.StatusOK || content.WordCount != 500 {
					t.Fatalf("content=%d count=%d", status, content.WordCount)
				}
				status, raw = doJSON(t, http.MethodGet, path, token, nil)
				if status != http.StatusOK {
					t.Fatalf("progress GET=%d: %s", status, raw)
				}
				got := decodeWave14[api.Progress](t, raw)
				if got.CharOffset != tc.offset || got.Version != before.Version+1 || got.ProgressPercent == nil || *got.ProgressPercent != *before.ProgressPercent {
					t.Fatalf("DEFERRED_OFFSET_ONLY: want offset=%d version=%d percent=%v, got %s", tc.offset, before.Version+1, before.ProgressPercent, raw)
				}
				if got.ChapterIndex != before.ChapterIndex || got.ChapterTitle == nil || *got.ChapterTitle != "第一章" || got.NormalizedTitle == nil || *got.NormalizedTitle != "n:1" || got.ChapterRatio != before.ChapterRatio || got.ClientUpdatedAt == nil || before.ClientUpdatedAt == nil || !got.ClientUpdatedAt.Equal(*before.ClientUpdatedAt) || got.DeviceId == nil || *got.DeviceId != "test-reader" {
					t.Fatalf("unchanged fields do not match: %s", raw)
				}
			}
		})
	}
}
