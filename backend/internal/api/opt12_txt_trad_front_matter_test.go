//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT12TXTTraditionalFrontMatterDoesNotShiftChapterPositions(t *testing.T) {
	const main = "第一章 河畔\n案上有書。\n第二章 遠舟\n正文中寫下了書名：仍是一行故事。"
	for _, c := range []struct{ name, meta, preface string }{
		{"traditional_metadata_not_a_chapter", "書名：河畔故事\n作者：匿名\n簡介：未完成的故事\n", ""},
		{"traditional_metadata_real_preface", "書名：讀本\n簡介：舊版重印\n", "這是一段作者留下的引言。\n"},
		{"simplified_control", "书名：读本\n作者：匿名\n简介：从未发表\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			status, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(c.meta+c.preface+main))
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
			count := 2
			if c.preface != "" {
				count++
			}
			if len(toc.Items) != count || toc.Items[count-2].Title != "第一章 河畔" || toc.Items[count-1].Title != "第二章 遠舟" {
				t.Fatalf("OPT12_TXT_TRAD_FRONT_MATTER: %s", raw)
			}
			if c.preface != "" {
				code, x := getContent(t, base, token, b.Book.ID.String(), "?chapter_index=0")
				if code != http.StatusOK || x.Content != "這是一段作者留下的引言。" {
					t.Fatalf("OPT12_TXT_TRAD_FRONT_MATTER: preface %d %q", code, x.Content)
				}
			}
			q := "?chapter_index=1"
			if count == 3 {
				q = "?chapter_index=2"
			}
			code, x := getContent(t, base, token, b.Book.ID.String(), q)
			if code != http.StatusOK || x.Content != "正文中寫下了書名：仍是一行故事。" {
				t.Fatalf("author text changed %d %q", code, x.Content)
			}
		})
	}
}
