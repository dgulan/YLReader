//go:build integration

package api_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"slices"
	"testing"
	"time"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/service"
)

func TestOPT09DefaultPagingUsesVisibleAnchorLabel(t *testing.T) {
	const origin = "https://opt09-visible-page.fixture.invalid"
	const page = origin + "/chapter/01.html"
	const continuation = origin + "/chapter/01-2.html"
	for _, tc := range []struct {
		name, nav, rule, next string
		follow, legacy        bool
	}{
		{"section_plus_template", "<a rel='next' href='01-2.html'>下一节<template>下一页</template></a>", "", "02.html", false, false},
		{"visible_page_plus_template", "<div class='prenext'><a href='01-2.html'>下<span>一页</span><template>下一节</template></a></div>", "", "02.html", true, false},
		{"icon_aria_section", "<a rel='next' aria-label='下一节' href='01-2.html'><svg></svg><template>下一页</template></a>", "", "02.html", false, false},
		{"icon_aria_page", "<div class='prenext'><a aria-label='下一页' href='01-2.html'><svg></svg><template>下一节</template></a></div>", "", "02.html", true, false},
		{"nested_templates", "<a rel='next' href='01-2.html'><span>下一节</span><span><template><template>下一页</template></template></span></a>", "", "02.html", false, false},
		{"known_next_wins", "<a rel='next' href='01-2.html'>下一页<template>其他</template></a>", "", "01-2.html", false, false},
		{"visible_control", "<a rel='next' href='01-2.html'>下一页</a>", "", "02.html", true, false},
		{"foreign_host", "<a rel='next' href='https://other.fixture.invalid/chapter/01-2.html'>下一页<template>其他</template></a>", "", "02.html", false, false},
		{"explicit_rule_unchanged", "<a class='candidate' rel='next' href='01-2.html'>下一节<template>下一页</template></a>", "a.candidate@href", "02.html", true, false},
		{"old_v4_payload", "<a rel='next' href='01-2.html'>下一节<template>下一页</template></a>", "", "02.html", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := "<html><body><p id='content'>开头</p>" + tc.nav + "</body></html>"
			mock := newTOCMock(map[string]string{origin + "/book": tocPage(false, []string{"/chapter/01.html", "/chapter/" + tc.next}, ""), page: html, continuation: "<p id='content'>后段样本</p>"})
			mem := cache.NewMemory()
			ts, db := newTestServerWithPool(t, mock, func(pool *pgxpool.Pool, d *api.Deps) {
				sb := sandbox.New(sandbox.Config{ScriptTimeout: 400 * time.Millisecond}, nil)
				d.Content = service.NewContentService(pool, mock, sb, mem, d.Storage, d.Log)
			})
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", tc.rule))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, origin+"/book", "可见翻页标签")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			key := fmt.Sprintf("yreader:cache:content:%s:%s:0", book, src)
			if tc.legacy {
				var rules json.RawMessage
				if err := db.QueryRow(t.Context(), "SELECT rules FROM book_sources WHERE id=$1", src).Scan(&rules); err != nil {
					t.Fatal(err)
				}
				v, err := json.Marshal(struct {
					Pagination string
					Source     json.RawMessage
					Rules      []json.RawMessage
				}{"complete-pages-v4", rules, []json.RawMessage{}})
				if err != nil {
					t.Fatal(err)
				}
				payload := mustJSON(t, map[string]any{"target_url": page, "rules_fingerprint": fmt.Sprintf("%x", sha256.Sum256(v)), "content": "开头\n不应出现的卷末推荐", "source_id": src, "response_charset": "", "word_count": 12})
				if err := mem.SetEX(t.Context(), key, payload, time.Hour); err != nil {
					t.Fatal(err)
				}
			}
			before := mock.Count()
			code, out := read()
			if code != http.StatusOK {
				t.Fatalf("fixture reader status=%d %+v", code, out)
			}
			want := []string{page}
			body := "开头"
			if tc.follow {
				want = append(want, continuation)
				body += "\n后段样本"
			}
			if !slices.Equal(mock.Calls()[before:], want) || out.Content != body || out.Cached {
				t.Fatalf("OPT09_WRONG_PAGE_LABEL: targets=%q body=%q cache=%t expected=%q / %q", mock.Calls()[before:], out.Content, out.Cached, want, body)
			}
			before = mock.Count()
			code, out = read()
			if code != 200 || !out.Cached || out.Content != body || mock.Count() != before {
				t.Fatalf("new payload was not reused: %d %+v", code, out)
			}
		})
	}
}
