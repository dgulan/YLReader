//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11EPUBDeclaredVocabularyAliasSelectsTOC(t *testing.T) {
	const child = `<ol><li><a href="body.xhtml">归途</a></li></ol>`
	for _, tc := range []struct{ name, nav, want string }{
		{"navigation_alias", `<nav xmlns:b="http://www.idpf.org/2007/ops" b:type="toc">` + child + `</nav>`, "归途"},
		{"inherited_vocabulary_alias", `<section xmlns:b="http://www.idpf.org/2007/ops"><nav b:type="toc">` + child + `</nav></section>`, "归途"},
		{"existing_prefix_control", `<nav epub:type="toc">` + child + `</nav>`, "归途"},
		{"undeclared_prefix_control", `<nav b:type="toc">` + child + `</nav>`, "第 1 节"},
		{"shadowed_prefix_control", `<section xmlns:b="http://www.idpf.org/2007/ops"><nav xmlns:b="urn:other-book-role" b:type="toc">` + child + `</nav></section>`, "第 1 节"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, db)
			token := login(t, base, user, pass)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, opt08EPUBNavDocument(t, tc.nav))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			result := decodeImport(t, raw)
			url := base + "/books/" + result.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || len(toc.Items) != 1 || toc.Total != 1 || toc.Items[0].ChapterIndex == nil || *toc.Items[0].ChapterIndex != 0 {
				t.Fatalf("toc content %d %v %s", status, err, raw)
			}
			if toc.Items[0].Title != tc.want {
				t.Fatalf("OPT11_EPUB_DECLARED_ALIAS: title=%q want %q", toc.Items[0].Title, tc.want)
			}
			status, c := getContent(t, base, token, result.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK || c.Content != "本章正文。" {
				t.Fatalf("body changed %d %q", status, c.Content)
			}
		})
	}
}
