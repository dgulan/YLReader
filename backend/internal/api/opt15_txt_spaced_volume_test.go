//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

func TestOPT15TXTSpacedVolume(t *testing.T) {
	for _, tc := range []struct {
		name, input    string
		titles, bodies []string
		vols           []bool
	}{
		{"suffix_layout", "第　１　卷 晨\n山間晨霧。\n第\t２\t卷 夜\n渡口無人。", []string{"第　１　卷 晨", "第\t２\t卷 夜"}, []string{"山間晨霧。", "渡口無人。"}, []bool{false, false}},
		{"prefix_layout", "卷　１ 晨\n卷\t２ 夜\n渡口無人。", []string{"卷　１ 晨", "卷\t２ 夜"}, []string{"渡口無人。"}, []bool{true, false}},
		{"compact_and_multiline_prose", "第一卷 晨\n山間晨霧。\n第\n三\n卷字仍是正文。\n第二卷 夜\n渡口無人。", []string{"第一卷 晨", "第二卷 夜"}, []string{"山間晨霧。\n第\n三\n卷字仍是正文。", "渡口無人。"}, []bool{false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			tok := login(t, base, user, p)
			status, raw := importBook(t, base, tok, tc.name+".txt", nil, nil, []byte(tc.input))
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, toc := getChapters(t, base, tok, book.Book.ID.String(), "")
			if status != http.StatusOK {
				t.Fatalf("TOC HTTP=%d", status)
			}
			var titles []string
			var vols []bool
			for _, row := range toc.Items {
				titles = append(titles, row.Title)
				vols = append(vols, row.IsVolume)
				if row.IsVolume && row.ChapterIndex != nil {
					t.Fatalf("empty volume acquired readable index: %+v", row)
				}
			}
			if !slices.Equal(titles, tc.titles) || !slices.Equal(vols, tc.vols) || book.ChapterCount != len(tc.bodies) {
				t.Fatalf("OPT15_SPACED_VOLUME: titles=%q volumes=%v count=%d", titles, vols, book.ChapterCount)
			}
			for i, want := range tc.bodies {
				status, content := getContent(t, base, tok, book.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if status != http.StatusOK || content.Content != want {
					t.Fatalf("content[%d] HTTP=%d got %q want %q", i, status, content.Content, want)
				}
			}
		})
	}
}
