//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestOPT10TOCCompactUTCOffset(t *testing.T) {
	for _, tc := range []struct{ name, input, utc string }{
		{"compact_positive", "2026-10-04T08:23+0800", "2026-10-04T00:23:00Z"},
		{"compact_negative_half_hour", "2026-10-04 01:15:09-0430", "2026-10-04T05:45:09Z"},
		{"compact_invalid_hour", "2026-10-04T08:23+2400", ""},
		{"compact_invalid_minute", "2026-10-04T08:23+0860", ""},
		{"compact_invalid_calendar", "2026-02-31T08:23+0800", ""},
		{"explicit_zone_control", "2026-10-04T08:23+08:00", "2026-10-04T00:23:00Z"},
		{"rfc3339_seconds", "2026-10-04T08:23:41+08:00", "2026-10-04T00:23:41Z"},
		{"existing_date_only", "2026-10-04", "2026-10-04T00:00:00Z"},
		{"new_format_without_zone", "2026-10-04T08:23", ""},
		{"relative", "5 分钟前", ""},
		{"impossible_date", "2026-02-31T08:23Z", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt10-toc-time.fixture.invalid"
			const toc = origin + "/toc"
			mock := newTOCMock(map[string]string{toc: fmt.Sprintf("<ul><li><a href='/chapter'>第一章</a><time datetime='%s'>更新</time></li></ul>", tc.input)})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, username, password := seedUser(t, db)
			token := login(t, base, username, password)
			const rules = `{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href","updateTime":"time@datetime"}}`
			src := seedSource(t, db, uid, origin, rules)
			_, book := createBook(t, base, token, "目录时间验证", src, toc)
			path := base + "/books/" + book.ID.String()
			status, raw := doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var list api.ChapterList
			if err := json.Unmarshal(raw, &list); err != nil || status != http.StatusOK || list.Total != 1 || len(list.Items) != 1 || list.Items[0].Title != "第一章" {
				t.Fatalf("invalid TOC fixture: status=%d parse=%v body=%s", status, err, raw)
			}
			status, raw = doJSON(t, http.MethodGet, path, token, nil)
			var detail api.Book
			if err := json.Unmarshal(raw, &detail); err != nil || status != http.StatusOK || detail.LatestChapterTitle == nil || *detail.LatestChapterTitle != "第一章" {
				t.Fatalf("invalid book fixture: status=%d parse=%v body=%s", status, err, raw)
			}
			stamp := func(v *time.Time) string {
				if v == nil {
					return ""
				}
				return v.UTC().Format(time.RFC3339)
			}
			if row, latest := stamp(list.Items[0].PublishedAt), stamp(detail.LatestChapterAt); row != tc.utc || latest != tc.utc {
				t.Fatalf("OPT10_TOC_COMPACT_ZONE: chapter=%q latest=%q want=%q", row, latest, tc.utc)
			}
		})
	}
}
