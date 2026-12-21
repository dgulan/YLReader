//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
	"yreader/backend/internal/api"
)

func TestOPT13TOCGlobalDateTimeSpaceSeconds(t *testing.T) {
	for _, c := range []struct{ name, in, out string }{
		{"space_seconds_east", "2026-10-04 08:23:41+08:00", "2026-10-04T00:23:41Z"},
		{"space_seconds_west_previous_day", "2026-10-03 23:55:18-04:00", "2026-10-04T03:55:18Z"},
		{"space_seconds_utc", "2026-10-04 08:23:41Z", "2026-10-04T08:23:41Z"},
		{"rfc3339_control", "2026-10-04T08:23:41+08:00", "2026-10-04T00:23:41Z"},
		{"naive_seconds_control", "2026-10-04 08:23:41", "2026-10-04T08:23:41Z"},
		{"invalid_date_control", "2026-02-31 08:23:41Z", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			const origin = "https://opt13-global-time.fixture.invalid"
			mock := newTOCMock(map[string]string{origin + "/toc": fmt.Sprintf("<li><a href='/chapter'>新章</a><time datetime='%s'>更新时间</time></li>", c.in)})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, ps := seedUser(t, db)
			tok := login(t, base, user, ps)
			rules := `{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href","updateTime":"time@datetime"}}`
			src := seedSource(t, db, uid, origin, rules)
			st, book := createBook(t, base, tok, "目录带秒样本", src, origin+"/toc")
			if st != http.StatusCreated {
				t.Fatal(st)
			}
			st, tocRaw := doJSON(t, http.MethodGet, base+"/books/"+book.ID.String()+"/chapters", tok, nil)
			toc := decodeWave14[api.ChapterList](t, tocRaw)
			if st != http.StatusOK || len(toc.Items) != 1 {
				t.Fatalf("TOC=%d %+v", st, toc)
			}
			st, body := doJSON(t, http.MethodGet, base+"/books/"+book.ID.String(), tok, nil)
			if st != http.StatusOK {
				t.Fatalf("book HTTP=%d", st)
			}
			detail := decodeWave14[api.Book](t, body)
			val := func(v *time.Time) string {
				if v == nil {
					return ""
				}
				return v.UTC().Format(time.RFC3339)
			}
			if row, latest := val(toc.Items[0].PublishedAt), val(detail.LatestChapterAt); row != c.out || latest != c.out {
				t.Fatalf("OPT13_TOC_SPACE_SECONDS: row=%q latest=%q want=%q", row, latest, c.out)
			}
		})
	}
}
