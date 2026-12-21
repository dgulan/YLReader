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

func opt06EPUBTextPages(t *testing.T, first, second string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range []struct{ path, body string }{
		{"META-INF/container.xml", `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`},
		{"book.opf", `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>空白页阅读</dc:title></metadata><manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="one" href="a.xhtml" media-type="application/xhtml+xml"/><item id="two" href="b.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="one"/><itemref idref="two"/></spine></package>`},
		{"nav.xhtml", `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><a href="a.xhtml">封面页</a></li><li><a href="b.xhtml">正文页</a></li></ol></nav></body></html>`},
		{"a.xhtml", "<html><head><title>不可作为正文</title></head><body>" + first + "</body></html>"},
		{"b.xhtml", "<html><body>" + second + "</body></html>"},
	} {
		w, err := z.Create(p.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(p.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOpt06EPUBEmptyTOCPage(t *testing.T) {
	for _, tc := range []struct {
		name, one, two, wantTitle, wantBody string
		count                               int
	}{
		{"empty_link_target", `<p>　</p><img src="decor.png" alt=""/>`, "<p>有正文。</p>", "正文页", "有正文。", 1},
		{"image_with_alt_remains", `<p><img src="map.png" alt="地图说明"/></p>`, "<p>有正文。</p>", "封面页", "地图说明", 2},
		{"all_empty", "<p> </p>", "<br/>", "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, pool := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, opt06EPUBTextPages(t, tc.one, tc.two))
			if tc.count == 0 {
				if status != http.StatusBadRequest {
					t.Fatalf("EMPTY_EPUB_IMPORTED: %d %s", status, raw)
				}
				return
			}
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			book := decodeImport(t, raw)
			if book.ChapterCount != tc.count {
				t.Errorf("EMPTY_PAGE_COUNT: got %d, want %d", book.ChapterCount, tc.count)
			}
			status, toc := getChapters(t, base, token, book.Book.ID.String(), "")
			if status != http.StatusOK || len(toc.Items) != tc.count || toc.Items[0].Title != tc.wantTitle || toc.Items[0].ChapterIndex == nil || *toc.Items[0].ChapterIndex != 0 {
				t.Errorf("EMPTY_PAGE_TOC: %d %+v", status, toc)
			}
			code, body := doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
			var content api.ChapterContent
			if err := json.Unmarshal(body, &content); err != nil || code != http.StatusOK || content.Content != tc.wantBody {
				t.Errorf("EMPTY_PAGE_BODY: %d %v %s", code, err, body)
			}
		})
	}
}
