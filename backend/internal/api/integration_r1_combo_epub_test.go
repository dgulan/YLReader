//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestIntegrationR1EPUBVisibleAlt(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("EPUB navigation images must not be fetched")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, user, pass := seedUser(t, pool)
	token := login(t, base, user, pass)
	const image = "<img src=\"data:image/svg+xml,%3Csvg%20xmlns%3D%27http%3A%2F%2Fwww.w3.org%2F2000%2Fsvg%27%2F%3E\" alt=\"{alt}\"/>"
	img := func(alt string) string { return strings.ReplaceAll(image, "{alt}", alt) }
	for _, tc := range []struct{ name, label, volume, want, wantVolume string }{
		{"visible_image_ignores_hidden", "<template>" + img("隐藏图稿") + "</template>" + img("晨光"), "", "晨光", ""},
		{"hidden_only_spine_fallback", "<template>" + img("隐藏图稿") + "</template>", "", "第 1 节", ""},
		{"visible_words_and_break_win", "<template>" + img("隐藏图稿") + "</template>" + img("封面") + "第一章<br/>晨", "", "第一章 晨", ""},
		{"volume_visible_alt", "第一章", "<template>" + img("隐藏卷") + "</template>" + img("上卷"), "第一章", "上卷"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nav := "<li><a href=\"body.xhtml\">" + tc.label + "</a></li>"
			if tc.volume != "" {
				nav = "<li><span>" + tc.volume + "</span><ol>" + nav + "</ol></li>"
			}
			code, raw := importBook(t, base, token, tc.name+".epub", nil, nil, resumeEPUB3Book(t, nav))
			if code != http.StatusCreated {
				t.Fatalf("import status %d: %s", code, raw)
			}
			book := decodeImport(t, raw)
			if book.ChapterCount != 1 {
				t.Fatalf("readable chapter count = %d", book.ChapterCount)
			}
			path := base + "/books/" + book.Book.ID.String()
			code, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var got api.ChapterList
			if err := json.Unmarshal(raw, &got); err != nil || code != http.StatusOK {
				t.Fatalf("TOC status %d, err %v: %s", code, err, raw)
			}
			if len(got.Items) == 0 {
				t.Fatal("TOC empty")
			}
			read := got.Items[len(got.Items)-1]
			if read.IsVolume || read.ChapterIndex == nil || *read.ChapterIndex != 0 {
				t.Fatalf("readable chapter identity changed: %s", raw)
			}
			if read.Title != tc.want {
				t.Errorf("readable label = %q, want %q", read.Title, tc.want)
			}
			if tc.wantVolume != "" {
				if len(got.Items) != 2 || !got.Items[0].IsVolume || got.Items[0].ChapterIndex != nil || got.Items[0].Title != tc.wantVolume {
					t.Errorf("volume label not retained: %s", raw)
				}
			} else if len(got.Items) != 1 {
				t.Fatalf("unexpected volume: %s", raw)
			}
			code, raw = doJSON(t, http.MethodGet, path+"/content?chapter_index=0", token, nil)
			var body api.ChapterContent
			if err := json.Unmarshal(raw, &body); err != nil || code != http.StatusOK || !strings.Contains(body.Content, "本章正文。") {
				t.Fatalf("body status %d, err %v: %s", code, err, raw)
			}
		})
	}
}
