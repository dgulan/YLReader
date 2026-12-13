//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11EPUBFallbackDoesNotTurnAuxiliarySpineIntoChapter(t *testing.T) {
	const normal = `<itemref idref="a" linear="no"/><itemref idref="c"/>`
	const navChapter = `<li><a href="chapter.xhtml">夜读</a></li>`
	const navAppendix = `<li><a href="appendix.xhtml">附录</a></li>`
	for _, tc := range []struct {
		name, spine, nav string
		titles, contents []string
	}{
		{"spine_fallback_skips_auxiliary", normal, "", []string{"第 1 节"}, []string{"小说正文。"}},
		{"named_chapter_does_not_append_auxiliary", normal, navChapter, []string{"夜读"}, []string{"小说正文。"}},
		{"explicit_appendix_control", normal, navChapter + navAppendix, []string{"夜读", "附录"}, []string{"小说正文。", "原书附录。"}},
		{"missing_primary_legacy_control", `<itemref idref="a" linear="no"/><itemref idref="c"/>`, "", []string{"第 1 节"}, []string{"原书附录。"}},
		{"all_auxiliary_legacy_control", `<itemref idref="c" linear="no"/>`, "", []string{"第 1 节"}, []string{"小说正文。"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data bytes.Buffer
			w := zip.NewWriter(&data)
			for _, part := range []struct{ path, value string }{
				{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="OPS/main.opf"/></rootfiles></container>`},
				{"OPS/main.opf", `<package version="3.0"><metadata><title>夜读合成书</title></metadata><manifest><item id="n" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/><item id="c" href="chapter.xhtml" media-type="application/xhtml+xml"/><item id="a" href="appendix.xhtml" media-type="application/xhtml+xml"/></manifest><spine>` + tc.spine + `</spine></package>`},
				{"OPS/nav.xhtml", `<html><body><nav epub:type="toc"><ol>` + tc.nav + `</ol></nav></body></html>`},
				{"OPS/chapter.xhtml", `<html><body><p>小说正文。</p></body></html>`},
				{"OPS/appendix.xhtml", `<html><body><p>原书附录。</p></body></html>`},
			} {
				if tc.name == "missing_primary_legacy_control" && part.path == "OPS/chapter.xhtml" {
					continue
				}
				dst, err := w.Create(part.path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = dst.Write([]byte(part.value)); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, db)
			token := login(t, base, user, pass)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, data.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			result := decodeImport(t, raw)
			url := base + "/books/" + result.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("toc %d %v %s", status, err, raw)
			}
			if len(toc.Items) != len(tc.titles) || result.ChapterCount != len(tc.titles) {
				t.Fatalf("OPT11_EPUB_AUXILIARY_ORDER: chapters %d and TOC %s", result.ChapterCount, raw)
			}
			for i, item := range toc.Items {
				if item.ChapterIndex == nil || *item.ChapterIndex != i || item.Title != tc.titles[i] {
					t.Fatalf("OPT11_EPUB_AUXILIARY_ORDER: row %d: %s", i, raw)
				}
				query := "?chapter_index=0"
				if i == 1 {
					query = "?chapter_index=1"
				}
				code, c := getContent(t, base, token, result.Book.ID.String(), query)
				if code != http.StatusOK || strings.TrimSpace(c.Content) != tc.contents[i] {
					t.Fatalf("incorrect body %d %q", code, c.Content)
				}
			}
		})
	}
}
