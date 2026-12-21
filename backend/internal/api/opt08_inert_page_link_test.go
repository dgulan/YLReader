//go:build integration

package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestOPT08DefaultPagingIgnoresInertLinks(t *testing.T) {
	const origin = "https://opt08-inert-paging.fixture.invalid"
	const page = origin + "/chapter/01.html"
	const continuation = origin + "/chapter/01-2.html"
	const nav = `<div class="prenext"><a class="next" rel="next" href="01-2.html">下一页</a></div>`
	for _, tc := range []struct {
		name, head, body, rule string
		follow                 bool
	}{
		{"inert_body", "", `<template>` + nav + `</template>`, "", false},
		{"inert_head", `<template>` + nav + `</template>`, "", "", false},
		{"inert_nested", "", `<template><div><template>` + nav + `</template></div></template>`, "", false},
		{"visible_control", "", nav, "", true},
		{"visible_after_inert", "", `<template>` + nav + `</template>` + nav, "", true},
		{"explicit_rule_unchanged", "", `<template>` + nav + `</template>`, "a.next@href", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := "<html><head>" + tc.head + "</head><body><p id='content'>开头</p>" + tc.body + "</body></html>"
			mock := newTOCMock(map[string]string{origin + "/book": tocPage(false, []string{"/chapter/01.html", "/chapter/02.html"}, ""), page: html, continuation: "<p id='content'>追加样本</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", tc.rule))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, origin+"/book", "不可见翻页模板")
			before := mock.Count()
			code, out := getContent(t, base, token, book.String(), "?chapter_index=0")
			if code != http.StatusOK {
				t.Fatalf("fixture reader status=%d %+v", code, out)
			}
			want := []string{page}
			body := "开头"
			if tc.follow {
				want = append(want, continuation)
				body += "\n追加样本"
			}
			if !slices.Equal(mock.Calls()[before:], want) || strings.TrimSpace(out.Content) != body {
				t.Fatalf("OPT08_INERT_LINK_FOLLOWED: targets=%q body=%q expected=%q / %q", mock.Calls()[before:], out.Content, want, body)
			}
		})
	}
}
