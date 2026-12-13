//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT06ChapterCacheCharsetChange(t *testing.T) {
	const origin = "https://opt06-charset.fixture.invalid"
	const chapter = origin + "/chap/01.html"
	var utf, gb = "更正后的清晰正文", "旧缓存版本"
	var utf8Charset = "utf-8"
	var gbCharset = "gbk"
	var gbUpper = "GBK"
	for _, c := range []struct {
		name          string
		before, after *string
		invalidate    bool
	}{
		{"explicit_update", &gbCharset, &utf8Charset, true},
		{"automatic_to_explicit", nil, &utf8Charset, true},
		{"remove_explicit", &utf8Charset, nil, true},
		{"case_only", &gbCharset, &gbUpper, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{origin + "/book": tocPage(false, []string{"/chap/01.html"}, ""), chapter: "<p id='content'>" + gb + "</p>"})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			set := func(charset *string) {
				t.Helper()
				tag, err := pool.Exec(t.Context(), "UPDATE book_sources SET charset=$1 WHERE user_id=$2 AND id=$3", charset, uid, src)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("set fixture charset: %v (rows %d)", err, tag.RowsAffected())
				}
			}
			set(c.before)
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, origin+"/book", "编码刷新测试")
			read := func() (int, chapterContentResp) {
				return getContent(t, base, token, bookID.String(), "?chapter_index=0")
			}
			if code, res := read(); code != http.StatusOK || res.Cached || res.Content != gb {
				t.Fatalf("initial response %d %+v", code, res)
			}
			if code, res := read(); code != http.StatusOK || !res.Cached || res.Content != gb {
				t.Fatalf("unchanged encoding must hit cache %d %+v", code, res)
			}
			set(c.after)
			mock.Set(chapter, "<p id='content'>"+utf+"</p>")
			before := mock.Count()
			code, res := read()
			want, cached, fetches := gb, true, 0
			if c.invalidate {
				want, cached, fetches = utf, false, 1
			}
			if code != http.StatusOK || res.Content != want || res.Cached != cached || mock.Count()-before != fetches {
				t.Fatalf("CHARSET_CACHE: status=%d body=%q cached=%v new fetches=%d; want %q / %v / %d", code, res.Content, res.Cached, mock.Count()-before, want, cached, fetches)
			}
			if code, res := read(); code != http.StatusOK || res.Content != want || !res.Cached {
				t.Fatalf("updated result should be cached %d %+v", code, res)
			}
		})
	}
}
