//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/storage"
)

func TestOPT13EPUBCoverManifestFallback(t *testing.T) {
	good := opt13CoverDecode(t, "R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	old := opt13CoverDecode(t, "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/l9sAAAAASUVORK5CYII=")
	for _, c := range []struct {
		name, legacy, property string
		missing                bool
		ext                    string
		want                   []byte
	}{
		{"missing_legacy_can_fall_back", "legacy", "cover-image", true, "gif", good},
		{"prefixed_property_is_not_cover", "", "vendor:cover-image", false, "gif", good},
		{"present_legacy_takes_priority", "legacy", "cover-image", false, "png", old},
		{"standard_modern_property", "", "", false, "gif", good},
	} {
		t.Run(c.name, func(t *testing.T) {
			var store storage.Provider
			ts, db := newTestServerWithPool(t, mockFetcher{}, func(_ *pgxpool.Pool, d *api.Deps) { store = d.Storage })
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, db)
			token := login(t, base, user, pass)
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			add := func(name string, data []byte) {
				t.Helper()
				w, e := z.Create(name)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = w.Write(data); e != nil {
					t.Fatal(e)
				}
			}
			add("META-INF/container.xml", []byte(`<container><rootfiles><rootfile full-path="OEBPS/b.opf"/></rootfiles></container>`))
			meta := ""
			if c.legacy != "" {
				meta = `<meta name="cover" content="` + c.legacy + `"/>`
			}
			prop := ""
			if c.property != "" {
				prop = ` properties="` + c.property + `"`
			}
			add("OEBPS/b.opf", []byte(`<package version="3.0"><metadata><title>封面样本</title>`+meta+`</metadata><manifest><item id="legacy" href="legacy.png" media-type="image/png"`+prop+`/><item id="modern" href="read.gif" media-type="image/gif" properties="remote-resources cover-image"/><item id="c1" href="body.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`))
			if !c.missing {
				add("OEBPS/legacy.png", old)
			}
			add("OEBPS/read.gif", good)
			add("OEBPS/body.xhtml", []byte(`<html><body><p>阅读正文不变</p></body></html>`))
			if e := z.Close(); e != nil {
				t.Fatal(e)
			}
			status, raw := importBook(t, base, token, c.name+".epub", nil, nil, b.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, ch := getContent(t, base, token, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK || ch.Content != "阅读正文不变" {
				t.Fatalf("read %d %q", status, ch.Content)
			}
			key := "local/" + book.Book.ID.String() + "/cover." + c.ext
			r, e := store.Get(context.Background(), key)
			if e != nil {
				t.Fatalf("OPT13_EPUB_COVER_FALLBACK: missing expected cover %s: %v", c.ext, e)
			}
			defer r.Close()
			got, e := io.ReadAll(r)
			if e != nil || !bytes.Equal(got, c.want) {
				t.Fatalf("OPT13_EPUB_COVER_FALLBACK: wrong cover identity: %d bytes %v", len(got), e)
			}
		})
	}
}
func opt13CoverDecode(t *testing.T, s string) []byte {
	t.Helper()
	v, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
