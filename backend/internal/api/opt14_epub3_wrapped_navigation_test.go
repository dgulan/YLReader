//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT14EPUB3WrappedNavigation(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, chapter, chapterTitle, volume, volumeTitle string }{
		{"chapter_break", "Chapter One<br/><em>Rain</em>", "Chapter One Rain", "", ""},
		{"volume_break", "Rain", "Rain", "<em>Volume One</em><br/>Northern Lands", "Volume One Northern Lands"},
		{"wrapped_link", "Chapter One\r\n  <em>Harbor</em>  \n\tArrival", "Chapter One Harbor Arrival", "", ""},
		{"wrapped_volume", "Harbor", "Harbor", "Volume One\n  <em>Northern Lands</em>", "Volume One Northern Lands"},
		{"ordinary_spaces_control", "Chapter  One&nbsp;Harbor", "Chapter  One\u00a0Harbor", "", ""},
		{"inline_control", "Chapter<em>one</em>", "Chapterone", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nav := `<li><a href="body.xhtml">` + tc.chapter + "</a></li>"
			if tc.volume != "" {
				nav = "<li><span>" + tc.volume + "</span><ol>" + nav + "</ol></li>"
			}
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, resumeEPUB3Book(t, nav))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			url := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC read %d: %s, %v", status, raw, err)
			}
			wantLen := 1
			if tc.volume != "" {
				wantLen++
			}
			if book.ChapterCount != 1 || len(toc.Items) != wantLen {
				t.Fatalf("unexpected TOC shape: %s", raw)
			}
			ch := toc.Items[wantLen-1]
			if ch.Title != tc.chapterTitle || ch.ChapterIndex == nil || *ch.ChapterIndex != 0 || ch.IsVolume {
				t.Fatalf("OPT14_EPUB3_WRAP: TOC chapter label = %q, want %q: %s", ch.Title, tc.chapterTitle, raw)
			}
			if wantLen == 2 {
				v := toc.Items[0]
				if v.Title != tc.volumeTitle || !v.IsVolume || v.ChapterIndex != nil {
					t.Fatalf("OPT14_EPUB3_WRAP: TOC volume label = %q, want %q: %s", v.Title, tc.volumeTitle, raw)
				}
			}
			status, body := getContent(t, base, token, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK || body.Content != "本章正文。" {
				t.Fatalf("body changed: %d %q", status, body.Content)
			}
		})
	}
}
