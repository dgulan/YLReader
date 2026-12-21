//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func TestOPT09NewLatestChapterDoesNotInheritAnotherChaptersDate(t *testing.T) {
	const host = "https://opt09-latest-date.fixture.invalid"
	const path = host + "/book"
	const oldAt = "2026-01-02T00:30:00Z"
	const newAt = "2026-01-04T18:30:00Z"
	render := func(id, title, stamp string) string {
		return fmt.Sprintf("<li><a href='/c/%s'>%s</a><time>%s</time></li>", id, title, stamp)
	}
	initial := render("a", "第一章 春风", "") + render("b", "第二章 夜雨", oldAt)
	for _, c := range []struct {
		name, updated, wantTitle, wantAt string
		total                            int
	}{
		{"newest_different_url_unknown", initial + render("c", "第三章 山月", "") + "<li><i>1</i><a>下一卷</a></li>", "第三章 山月", "", 3},
		{"newest_different_url_same_title", initial + render("c", "第二章 夜雨", ""), "第二章 夜雨", "", 3},
		{"same_chapter_missing_date", render("a", "第一章 春风", "") + render("b", "第二章 夜雨 新标题", ""), "第二章 夜雨 新标题", oldAt, 2},
		{"newest_different_url_known", initial + render("c", "第三章 山月", newAt), "第三章 山月", newAt, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{path: "<ul class='list'>" + initial + "</ul>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			rules := "{\"toc\":{\"chapterList\":\"ul.list li\",\"chapterName\":\"a@text\",\"chapterUrl\":\"a@href\",\"isVolume\":\"i@text\",\"updateTime\":\"time@text\"}}"
			src := seedSource(t, db, uid, host, rules)
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, path, "末章日期身份")
			read := func(url string) api.Book {
				t.Helper()
				code, raw := doJSON(t, http.MethodGet, url, token, nil)
				if url == base+"/books" {
					var shelf struct{ Items []api.Book }
					if err := json.Unmarshal(raw, &shelf); err != nil || code != 200 || len(shelf.Items) != 1 {
						t.Fatalf("shelf %d %s", code, raw)
					}
					return shelf.Items[0]
				}
				var book api.Book
				if err := json.Unmarshal(raw, &book); err != nil || code != 200 {
					t.Fatalf("book %d %s", code, raw)
				}
				return book
			}
			bookPath := base + "/books/" + book.String()
			stamp := func(d *time.Time) string {
				if d == nil {
					return ""
				}
				return d.UTC().Format(time.RFC3339)
			}
			if start := read(bookPath); start.TotalChapters != 2 || stamp(start.LatestChapterAt) != oldAt || opt06Text(start.LatestChapterTitle) != "第二章 夜雨" {
				t.Fatalf("initial metadata %+v", start)
			}
			mock.Set(path, "<ul class='list'>"+c.updated+"</ul>")
			if code, catalog := getChapters(t, base, token, book.String(), "?refresh=true"); code != 200 || catalog.Total != c.total {
				t.Fatalf("refresh %d %+v", code, catalog)
			}
			var dbAt *time.Time
			var dbTitle string
			if err := db.QueryRow(t.Context(), "select latest_chapter_title,latest_chapter_at from books where id=$1 and user_id=$2", book, uid).Scan(&dbTitle, &dbAt); err != nil {
				t.Fatal(err)
			}
			for i, a := range []api.Book{read(bookPath), read(base + "/books")} {
				if stamp(dbAt) != c.wantAt || (i == 0 && stamp(a.LatestChapterAt) != c.wantAt) || (i == 1 && a.LatestChapterAt != nil) || dbTitle != c.wantTitle || opt06Text(a.LatestChapterTitle) != c.wantTitle || a.TotalChapters != c.total {
					t.Fatalf("OPT09_WRONG_LATEST_CHAPTER_DATE: title %q date %q (SQL %q %q), want %q %q", opt06Text(a.LatestChapterTitle), stamp(a.LatestChapterAt), dbTitle, stamp(dbAt), c.wantTitle, c.wantAt)
				}
			}
		})
	}
}
