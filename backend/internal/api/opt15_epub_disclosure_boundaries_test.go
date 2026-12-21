//go:build integration

package api_test

import (
	"net/http"
	"testing"
)

func TestOPT15EPUBDisclosureTextBoundaries(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, user, pw := seedUser(t, db)
	tok := login(t, base, user, pw)
	for _, tc := range []struct{ name, markup, want string }{
		{"inline_notes_in_open_details", `</p><section>正文前<details open=""><summary>譯者<em>註</em></summary>原文詞義</details>正文後</section><p>結尾`, "正文前\n\n譯者註\n\n原文詞義\n\n正文後\n\n結尾"},
		{"compact_structured_note", `</p><section>正文前<details><summary>參考</summary><p>第一資料</p><p>第二資料</p></details>正文後</section><p>結尾`, "正文前\n\n參考\n\n第一資料\n\n第二資料\n\n正文後\n\n結尾"},
		{"ordinary_inline_control", `正文前<span>譯者<em>註</em></span>正文後`, "正文前譯者註正文後"},
		{"ordinary_block_control", `</p><section>正文前<p>參考資料</p>正文後</section><p>結尾`, "正文前\n\n參考資料\n\n正文後\n\n結尾"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := buildEPUB(t, tc.name, "合成樣書", []epubChapter{{Title: "正文", Content: tc.markup}}, nil)
			status, raw := importBook(t, base, tok, tc.name+".epub", nil, nil, archive)
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			if book.ChapterCount != 1 {
				t.Fatalf("book unexpectedly had %d readable chapters", book.ChapterCount)
			}
			status, got := getContent(t, base, tok, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK {
				t.Fatalf("content HTTP=%d", status)
			}
			if want := "正文\n\n" + tc.want; got.Content != want {
				t.Fatalf("OPT15_EPUB_DISCLOSURE: got=%q want=%q", got.Content, want)
			}
		})
	}
}
