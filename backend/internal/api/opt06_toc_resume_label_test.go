//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/textnorm"
)

func TestOPT06TOCRefreshResumeLabel(t *testing.T) {
	const origin = "https://opt06-resume-label.fixture.invalid"
	const bookURL = origin + "/book"
	const oldTitle = "第一章 旧标题"
	const newTitle = "第一章 新标题"
	page := func(title string) string {
		return "<ul class='list'><li><a href='/c/1'>" + title + "</a></li><li><a href='/c/2'>第二章 夜雨</a></li></ul>"
	}
	for _, c := range []struct {
		name, label, key       string
		update, otherTitleOnly bool
	}{
		{"matching_saved_label", oldTitle, textnorm.NormalizeChapter(oldTitle), true, false},
		{"different_saved_label", "阅读器其他标题", "custom:key", false, false},
		{"unread", "", "", false, false},
		{"different_chapter_changed", oldTitle, textnorm.NormalizeChapter(oldTitle), false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{bookURL: page(oldTitle)})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, tocRulesJSON("ul.list li", "a@text", "a@href", "", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, bookURL, "续读标题测试")
			path := base + "/books/" + bookID.String() + "/progress"
			read := func() api.Progress {
				t.Helper()
				code, raw := doJSON(t, http.MethodGet, path, token, nil)
				var p api.Progress
				if err := json.Unmarshal(raw, &p); err != nil || code != http.StatusOK {
					t.Fatalf("read progress %d %v %s", code, err, raw)
				}
				return p
			}
			if c.label != "" {
				code, raw := doJSONH(t, http.MethodPut, path, token, mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": 31, "chapter_ratio": 0.37, "chapter_title": c.label, "normalized_title": c.key, "device_id": "fixture", "client_updated_at": "2025-01-01T00:00:00Z"}), map[string]string{"If-Match": `"1"`})
				if code != http.StatusOK {
					t.Fatalf("save progress %d %s", code, raw)
				}
			}
			before := read()
			newPage := page(newTitle)
			if c.otherTitleOnly {
				newPage = "<ul class='list'><li><a href='/c/1'>" + oldTitle + "</a></li><li><a href='/c/2'>第二章 改名</a></li></ul>"
			}
			mock.Set(bookURL, newPage)
			code, 目录 := getChapters(t, base, token, bookID.String(), "?refresh=true")
			if code != http.StatusOK || 目录.Total != 2 {
				t.Fatalf("refresh %d %+v", code, 目录)
			}
			got := read()
			wantTitle, wantKey := c.label, c.key
			wantVersion := before.Version
			if c.update {
				wantTitle, wantKey = newTitle, textnorm.NormalizeChapter(newTitle)
				wantVersion++
			}
			if got.ChapterIndex != before.ChapterIndex || got.CharOffset != before.CharOffset || got.ChapterRatio != before.ChapterRatio || !equalProgressNumber(got.ProgressPercent, before.ProgressPercent) {
				t.Fatalf("position or percent changed: before %+v after %+v", before, got)
			}
			var n int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM reading_progress WHERE user_id=$1 AND book_id=$2", uid, bookID).Scan(&n); err != nil || ((n == 0) != (c.label == "")) {
				t.Fatalf("progress existence changed; rows=%d err=%v", n, err)
			}
			if opt06Text(got.ChapterTitle) != wantTitle || opt06Text(got.NormalizedTitle) != wantKey || got.Version != wantVersion {
				t.Fatalf("RESUME_TITLE_STALE: got title %q key %q version %d; want %q/%q/%d", opt06Text(got.ChapterTitle), opt06Text(got.NormalizedTitle), got.Version, wantTitle, wantKey, wantVersion)
			}
		})
	}
}
func opt06Text(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func equalProgressNumber(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
