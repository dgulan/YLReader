//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT12EPUBNavIgnoresExplicitlyHiddenLabels(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	for _, tc := range []struct{ name, markup, want string }{
		{"hidden_text_before_label", `Rain<span hidden>private</span>fall`, "Rainfall"},
		{"hidden_image_before_visible_image", `<span hidden><img src="hidden.png" alt="Do not use"></span><img alt="Evening rain" src="cover.png"/>`, "Evening rain"},
		{"hidden_only_uses_numbered_fallback", `<span hidden>unpublished</span>`, "第 1 节"},
		{"inline_text_control", `Rain<em>fall</em>`, "Rainfall"},
		{"image_control", `<img alt="Evening rain" src="cover.png"/>`, "Evening rain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nav := `<li><a href="body.xhtml">` + tc.markup + `</a></li>`
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, resumeEPUB3Book(t, nav))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || len(toc.Items) != 1 || book.ChapterCount != 1 {
				t.Fatalf("TOC %d: %s, %v", status, raw, err)
			}
			if got := toc.Items[0]; got.IsVolume || got.ChapterIndex == nil || *got.ChapterIndex != 0 {
				t.Fatalf("index changed: %s", raw)
			}
			status, body := getContent(t, base, token, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK || body.Content != "本章正文。" {
				t.Fatalf("body changed: %d %q", status, body.Content)
			}
			if got := toc.Items[0].Title; got != tc.want {
				t.Fatalf("OPT12_EPUB_HIDDEN_LABEL: got %q, want %q", got, tc.want)
			}
		})
	}
}
