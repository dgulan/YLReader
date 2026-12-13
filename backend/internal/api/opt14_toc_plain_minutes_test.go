//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
	"yreader/backend/internal/api"
)

func TestOPT14TOCPlainMinuteTimestamps(t *testing.T) {
	for _, c := range []struct{ name, input, want string }{
		{"plain_minute", "2026-11-13 06:08", "2026-11-13T06:08:00Z"},
		{"minute_with_padding", "   2026-02-17 23:59   ", "2026-02-17T23:59:00Z"},
		{"plain_seconds_control", "2026-11-13 06:08:59", "2026-11-13T06:08:59Z"},
		{"explicit_timezone_control", "2026-11-13 06:08+08:00", "2026-11-12T22:08:00Z"},
		{"relative_control", "今天 06:08", ""},
		{"invalid_control", "2026-02-31 06:08", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			const host = "https://plain-minute.fixture.invalid"
			mock := newTOCMock(map[string]string{host + "/toc": fmt.Sprintf("<li><a href='/chapter'>新章</a><time datetime='%s'>更新时刻</time></li>", c.input)})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			source := seedSource(t, db, uid, host, `{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href","updateTime":"time@datetime"}}`)
			code, b := createBook(t, base, token, "分钟样本", source, host+"/toc")
			if code != http.StatusCreated {
				t.Fatalf("create HTTP=%d", code)
			}
			code, raw := doJSON(t, http.MethodGet, base+"/books/"+b.ID.String()+"/chapters", token, nil)
			if code != http.StatusOK {
				t.Fatalf("TOC HTTP=%d: %s", code, raw)
			}
			toc := decodeWave14[api.ChapterList](t, raw)
			if len(toc.Items) != 1 {
				t.Fatalf("unexpected TOC size %d", len(toc.Items))
			}
			code, raw = doJSON(t, http.MethodGet, base+"/books/"+b.ID.String(), token, nil)
			if code != http.StatusOK {
				t.Fatalf("book HTTP=%d: %s", code, raw)
			}
			book := decodeWave14[api.Book](t, raw)
			asTime := func(v *time.Time) string {
				if v == nil {
					return ""
				}
				return v.UTC().Format(time.RFC3339)
			}
			if row, latest := asTime(toc.Items[0].PublishedAt), asTime(book.LatestChapterAt); row != c.want || latest != c.want {
				t.Fatalf("OPT14_TOC_NAIVE_MINUTES: TOC=%q shelf=%q want=%q", row, latest, c.want)
			}
		})
	}
}
