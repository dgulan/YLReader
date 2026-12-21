//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT12EPUBTriesLaterDeclaredNavWhenEarlierHasNoTOC(t *testing.T) {
	const named = `<html><body><nav epub:type="toc"><ol><li><a href="body.xhtml">林中信</a></li></ol></nav></body></html>`
	const earlierName = `<html><body><nav epub:type="toc"><ol><li><a href="body.xhtml">初版目录</a></li></ol></nav></body></html>`
	const empty = `<html><body><nav epub:type="landmarks"></nav></body></html>`
	for _, c := range []struct{ name, primary, secondary, want string }{
		{"first_nav_missing", "", named, "林中信"},
		{"first_nav_has_no_toc", empty, named, "林中信"},
		{"first_valid_toc_wins_control", earlierName, named, "初版目录"},
		{"no_valid_nav_spine_control", empty, empty, "第 1 节"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			for _, part := range []struct{ path, body string }{
				{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="OPS/package.opf"/></rootfiles></container>`},
				{"OPS/package.opf", `<package version="3.0"><metadata><title>林中书</title></metadata><manifest><item id="earlier" href="earlier.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="later" href="later.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="text" href="body.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="text"/></spine></package>`},
				{"OPS/earlier.xhtml", c.primary},
				{"OPS/later.xhtml", c.secondary},
				{"OPS/body.xhtml", `<html><body><p>行至林边，灯火尚亮。</p></body></html>`},
			} {
				if part.body == "" {
					continue
				}
				w, err := zw.Create(part.path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write([]byte(part.body)); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			status, raw := importBook(t, base, token, c.name+".epub", nil, nil, buf.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			result := decodeImport(t, raw)
			bookURL := base + "/books/" + result.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, bookURL+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || toc.Total != 1 || len(toc.Items) != 1 || toc.Items[0].ChapterIndex == nil || *toc.Items[0].ChapterIndex != 0 {
				t.Fatalf("toc status %d, err %v %s", status, err, raw)
			}
			if toc.Items[0].Title != c.want {
				t.Fatalf("OPT12_LATER_NAV: got %q want %q", toc.Items[0].Title, c.want)
			}
			code, chapter := getContent(t, base, token, result.Book.ID.String(), "?chapter_index=0")
			if code != 200 || chapter.Content != "行至林边，灯火尚亮。" {
				t.Fatalf("chapter %d %q", code, chapter.Content)
			}
		})
	}
}
