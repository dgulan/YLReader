//go:build integration

package api_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT10BodyCacheRecognizesEstablishedDecoderAliases(t *testing.T) {
	const host = "https://opt10-decoder-alias.fixture.invalid"
	const target = host + "/chapter"
	for _, c := range []struct {
		name, before, after string
		hit                 bool
	}{
		{"gbk_to_gb2312", "gbk", "GB2312", true},
		{"gb2312_to_gbk", "gb2312", "GBK", true},
		{"utf8_to_hyphen", "UTF8", "utf-8", true},
		{"hyphen_to_utf8", "utf-8", "UTF8", true},
		{"case_control", "gbk", "GBK", true},
		{"real_new_decoder", "gbk", "gb18030", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{target}, ""), target: "<p id='content'>缓存原文。</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			path := base + "/sources/" + src.String()
			set := func(label string) {
				t.Helper()
				code, raw := doJSON(t, http.MethodGet, path, token, nil)
				var old api.Source
				if err := json.Unmarshal(raw, &old); err != nil || code != 200 {
					t.Fatalf("source %d %s", code, raw)
				}
				code, raw = doJSON(t, http.MethodPut, path, token, mustJSON(t, map[string]any{"version": old.Version, "charset": label}))
				var saved string
				if err := db.QueryRow(t.Context(), "select charset from book_sources where user_id=$1 and id=$2", uid, src).Scan(&saved); err != nil || code != 200 || saved != label {
					t.Fatalf("config %d %s SQL=%q err=%v", code, raw, saved, err)
				}
			}
			set(c.before)
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "等价编码缓存")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			if code, r := read(); code != 200 || r.Cached || r.Content != "缓存原文。" {
				t.Fatalf("first %d %+v", code, r)
			}
			if code, r := read(); code != 200 || !r.Cached || r.Content != "缓存原文。" {
				t.Fatalf("warm %d %+v", code, r)
			}
			set(c.after)
			mock.Set(target, "<p id='content'>刷新后的正文。</p>")
			n := mock.Count()
			code, r := read()
			want, more := "缓存原文。", 0
			if !c.hit {
				want, more = "刷新后的正文。", 1
			}
			if code != 200 || r.Content != want || r.Cached != c.hit || mock.Count()-n != more {
				t.Fatalf("OPT10_EQUIVALENT_DECODER_CACHE_MISS: got %d %+v %d want %q cached=%t new=%d", code, r, mock.Count()-n, want, c.hit, more)
			}
			if code, r := read(); code != 200 || !r.Cached || r.Content != want {
				t.Fatalf("final warm %d %+v", code, r)
			}
		})
	}
}
