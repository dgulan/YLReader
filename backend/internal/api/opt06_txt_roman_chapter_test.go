//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOpt06TXTRomanChapterRange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		titles   []string
		embedded string
	}{
		{"crosses_forty", []string{"Chapter XXXIX The shore", "Chapter XL The ferry", "Chapter XLI At dawn"}, "Chapter Civil War was the editor's label."},
		{"crosses_one_hundred", []string{"Chapter xcix Night", "Chapter c Day", "Chapter ci Home"}, "Chapter CCCC was scratched out."},
		{"legacy_small", []string{"Chapter III The gate", "Chapter IV The hill"}, "Chapter IXth was not the heading."},
		{"arabic", []string{"Chapter 99 Night", "Chapter 100 Day"}, "Chapter CDIC is not a number."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, pool := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			var source strings.Builder
			var text []string
			for i, h := range tc.titles {
				body := "Body for " + h + "."
				if i == 0 {
					body += "\n" + tc.embedded
				}
				source.WriteString(h + "\n" + body + "\n\n")
				text = append(text, body)
			}
			status, raw := importBook(t, base, token, "roman-range.txt", nil, nil, []byte(source.String()))
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, listing := getChapters(t, base, token, book.Book.ID.String(), "")
			if status != http.StatusOK || len(listing.Items) != len(tc.titles) || book.ChapterCount != len(tc.titles) {
				t.Fatalf("ROMAN_TOC_COUNT: status=%d got %d/%d want %d", status, len(listing.Items), book.ChapterCount, len(tc.titles))
			}
			for i, item := range listing.Items {
				if item.Title != tc.titles[i] || item.ChapterIndex == nil || *item.ChapterIndex != i {
					t.Fatalf("chapter identity %d %+v", i, item)
				}
			}
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
			var content api.ChapterContent
			if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK || content.Content != text[0] {
				t.Fatalf("body %d %v %s", status, err, raw)
			}
		})
	}
}
