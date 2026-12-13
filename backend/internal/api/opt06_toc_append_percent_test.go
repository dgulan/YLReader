//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func TestOpt06ResumePercentAfterAppend(t *testing.T) {
	const origin = "https://append-percent.fixture.invalid"
	const bookURL = origin + "/title"
	for _, tc := range []struct {
		name             string
		saved, appendNew bool
		index            int
		ratio, want      float64
		bump             bool
	}{
		{"saved_position", true, true, 1, .5, 37.5, true},
		{"same_directory", true, false, 1, .5, 75, false},
		{"zero_unchanged", true, true, 0, 0, 0, false},
		{"no_saved_progress", false, true, 0, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{bookURL: tocPage(false, []string{"/c1", "/c2"}, "")})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, tocRulesJSON("ul.list li", "a@text", "a@href", "", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, bookURL, "目录进度"+tc.name)
			path := base + "/books/" + book.String() + "/progress"
			read := func() api.Progress {
				status, raw := doJSON(t, http.MethodGet, path, token, nil)
				var p api.Progress
				if err := json.Unmarshal(raw, &p); err != nil || status != http.StatusOK {
					t.Fatalf("read %d %v %s", status, err, raw)
				}
				return p
			}
			if tc.saved {
				status, raw := doJSONH(t, http.MethodPut, path, token, mustJSON(t, map[string]any{"chapter_index": tc.index, "char_offset": 32, "chapter_ratio": tc.ratio, "chapter_title": "已有标题", "normalized_title": "saved-label", "client_updated_at": "2025-01-01T00:00:00Z", "device_id": "local-device"}), map[string]string{"If-Match": `"1"`})
				if status != http.StatusOK {
					t.Fatalf("save %d %s", status, raw)
				}
			}
			before := read()
			chapters := 2
			if tc.appendNew {
				chapters = 4
				mock.Set(bookURL, tocPage(false, []string{"/c1", "/c2", "/c3", "/c4"}, ""))
			}
			status, listing := getChapters(t, base, token, book.String(), "?refresh=true")
			if status != http.StatusOK || listing.Total != chapters {
				t.Fatalf("refresh %d total=%d", status, listing.Total)
			}
			after := read()
			wantVersion := before.Version
			if tc.bump {
				wantVersion++
			}
			if tc.saved && (after.ProgressPercent == nil || *after.ProgressPercent != tc.want) {
				t.Errorf("STALE_CATALOG_PERCENT: got %v, want %g; saved=%+v", after.ProgressPercent, tc.want, after)
			}
			if after.Version != wantVersion {
				t.Errorf("version=%d want=%d", after.Version, wantVersion)
			}
			if after.ChapterIndex != before.ChapterIndex || after.CharOffset != before.CharOffset || after.ChapterRatio != before.ChapterRatio || opt06Text(after.ChapterTitle) != opt06Text(before.ChapterTitle) || opt06Text(after.NormalizedTitle) != opt06Text(before.NormalizedTitle) || opt06Text(after.DeviceId) != opt06Text(before.DeviceId) {
				t.Fatal("saved reading position or client labels changed")
			}
			if before.ClientUpdatedAt != nil && (after.ClientUpdatedAt == nil || !after.ClientUpdatedAt.Equal(*before.ClientUpdatedAt)) {
				t.Fatal("client timestamp changed")
			}
			n := dbInt(t, pool, "SELECT count(*) FROM reading_progress WHERE user_id=$1 AND book_id=$2", uid, book)
			if (n != 0) != tc.saved {
				t.Fatalf("saved row changed: %d", n)
			}
			if tc.saved {
				s, raw := doJSON(t, http.MethodGet, base+"/books", token, nil)
				var shelf struct {
					Items []api.Book `json:"items"`
				}
				if err := json.Unmarshal(raw, &shelf); err != nil || s != http.StatusOK || len(shelf.Items) != 1 || shelf.Items[0].Progress == nil || shelf.Items[0].Progress.ProgressPercent == nil {
					t.Fatalf("shelf %d %v %s", s, err, raw)
				}
				if got := *shelf.Items[0].Progress.ProgressPercent; got != tc.want {
					t.Errorf("STALE_SHELF_PERCENT: got %g want %g", got, tc.want)
				}
			}
		})
	}
}
