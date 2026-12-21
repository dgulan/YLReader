//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT12TXTMarkdownPrefixesFollowStrongHeadingRules(t *testing.T) {
	const firstBody = "原有内文。\n#Chapter 99 is prose.\n####### 第二章 不是标题。"
	const secondBody = "只属于第二章。"
	for _, c := range []struct{ name, first, second, prefix string }{
		{"chinese_examples", "第一章 雨声", "第二章 湖岸", "## "},
		{"english_examples", "Chapter 1 Rain", "Chapter 2 Shore", "# "},
		{"plain_control", "第一章 雨声", "第二章 湖岸", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			text := c.prefix + c.first + "\n" + firstBody + "\n" + c.prefix + c.second + "\n" + secondBody
			status, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(text))
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			b := decodeImport(t, raw)
			url := base + "/books/" + b.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC %d %v %s", status, err, raw)
			}
			if len(toc.Items) != 2 || toc.Items[0].Title != c.first || toc.Items[1].Title != c.second || toc.Items[1].ChapterIndex == nil || *toc.Items[1].ChapterIndex != 1 {
				t.Fatalf("OPT12_TXT_MARKDOWN_HEADING: %s", raw)
			}
			for _, want := range []struct{ q, body string }{{"?chapter_index=0", firstBody}, {"?chapter_index=1", secondBody}} {
				code, out := getContent(t, base, token, b.Book.ID.String(), want.q)
				if code != http.StatusOK || out.Content != want.body {
					t.Fatalf("body not preserved %d %q", code, out.Content)
				}
			}
		})
	}
}
