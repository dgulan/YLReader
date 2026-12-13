//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT12EPUBNavUsesAuthoredAccessibleLabelAsLastFallback(t *testing.T) {
	const chapter = `<li><a href="body.xhtml">晨读</a></li>`
	for _, tc := range []struct {
		name, nav, want string
		volume          bool
	}{
		{"icon_link_has_aria_label", `<li><a href="body.xhtml" aria-label="灯火"><span class="glyph"></span></a></li>`, "灯火", false},
		{"unlinked_volume_has_aria_label", `<li><span aria-label="第一卷"><span class="glyph"></span></span><ol>` + chapter + `</ol></li>`, "第一卷", true},
		{"visible_title_control", `<li><a href="body.xhtml" aria-label="不要替代">晨读</a></li>`, "晨读", false},
		{"author_image_alt_control", `<li><a href="body.xhtml" aria-label="不要替代"><img src="glyph.png" alt="晨读"/></a></li>`, "晨读", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, resumeEPUB3Book(t, tc.nav))
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			b := decodeImport(t, raw)
			url := base + "/books/" + b.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || toc.Total != 1 || len(toc.Items) < 1 {
				t.Fatalf("TOC %d %s %v", status, raw, err)
			}
			n := 1
			if tc.volume {
				n = 2
			}
			if len(toc.Items) != n || toc.Items[0].Title != tc.want || toc.Items[0].IsVolume != tc.volume {
				t.Fatalf("OPT12_EPUB_ARIA_LABEL: %s", raw)
			}
			last := toc.Items[n-1]
			if last.ChapterIndex == nil || *last.ChapterIndex != 0 || last.IsVolume {
				t.Fatalf("chapter changed %s", raw)
			}
			code, c := getContent(t, base, token, b.Book.ID.String(), "?chapter_index=0")
			if code != http.StatusOK || c.Content != "本章正文。" {
				t.Fatalf("body %d %q", code, c.Content)
			}
		})
	}
}
