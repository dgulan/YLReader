//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func opt03EPUBWithExtraNav(t *testing.T) []byte {
	t.Helper()
	base := resumeEPUB3Book(t, `<li><a href="body.xhtml">Official chapter</a></li>`)
	in, err := zip.NewReader(bytes.NewReader(base), int64(len(base)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	out := zip.NewWriter(&buf)
	for _, f := range in.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if closeErr := r.Close(); err != nil || closeErr != nil {
			t.Fatalf("fixture read %v / %v", err, closeErr)
		}
		if f.Name == "OEBPS/nav.xhtml" {
			source := string(data)
			const old = `<nav epub:type="toc">`
			if strings.Count(source, old) != 1 {
				t.Fatal("unexpected navigation fixture")
			}
			source = strings.Replace(source, "<html ", `<html epub:prefix="local: https://example.invalid/vocab#" `, 1)
			data = []byte(strings.Replace(source, old, `<nav epub:type="local:shorttoc"><ol><li><a href="body.xhtml">Auxiliary chapter</a></li></ol></nav>`+old, 1))
		}
		w, err := out.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOPT03EPUBPrimaryTocToken(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	code, raw := importBook(t, base, token, "toc-nav.epub", nil, nil, opt03EPUBWithExtraNav(t))
	if code != http.StatusCreated {
		t.Fatalf("EPUB import status %d: %s", code, raw)
	}
	book := decodeImport(t, raw)
	code, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/chapters", token, nil)
	var toc api.ChapterList
	if err := json.Unmarshal(raw, &toc); code != http.StatusOK || err != nil {
		t.Fatalf("TOC status %d, err %v: %s", code, err, raw)
	}
	if len(toc.Items) != 1 || toc.Items[0].Title != "Official chapter" {
		t.Fatalf("auxiliary nav displaced primary toc: %s", raw)
	}
}
