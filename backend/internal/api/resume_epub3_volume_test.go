//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func resumeEPUB3Book(t *testing.T, nav string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, entry := range []struct{ name, body string }{
		{"META-INF/container.xml", `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{"OEBPS/book.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">part-test</dc:identifier><dc:title>卷名保留</dc:title><dc:language>zh</dc:language><meta property="dcterms:modified">2026-01-01T00:00:00Z</meta></metadata><manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/><item id="ch" href="body.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="ch"/></spine></package>`},
		{"OEBPS/nav.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>目录</title></head><body><nav epub:type="toc"><ol>` + nav + `</ol></nav></body></html>`},
		{"OEBPS/body.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>晨</title></head><body><p>本章正文。</p></body></html>`},
	} {
		file, err := w.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestResumeEPUB3PlainVolumeLabel(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB should not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct {
		name, nav string
		volume    bool
	}{
		{"flat", `<li><a href="body.xhtml">第一章 晨</a></li>`, false},
		{"volume-label", `<li><span>上卷</span><ol><li><a href="body.xhtml">第一章 晨</a></li></ol></li>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := importBook(t, base, token, tc.name+".epub", nil, nil, resumeEPUB3Book(t, tc.nav))
			if code != http.StatusCreated {
				t.Fatalf("EPUB upload=%d: %s", code, body)
			}
			book := decodeImport(t, body)
			if book.ChapterCount != 1 {
				t.Fatalf("volume affects readable count: %d", book.ChapterCount)
			}
			code, body = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/chapters", token, nil)
			if code != http.StatusOK {
				t.Fatalf("TOC=%d: %s", code, body)
			}
			var toc api.ChapterList
			if err := json.Unmarshal(body, &toc); err != nil {
				t.Fatal(err)
			}
			if len(toc.Items) == 0 {
				t.Fatalf("empty TOC: %s", body)
			}
			readable := toc.Items[len(toc.Items)-1]
			if readable.Title != "第一章 晨" || readable.IsVolume || readable.ChapterIndex == nil || *readable.ChapterIndex != 0 {
				t.Fatalf("readable chapter invalid %s", body)
			}
			if tc.volume {
				if len(toc.Items) != 2 || !toc.Items[0].IsVolume || toc.Items[0].Title != "上卷" || toc.Items[0].ChapterIndex != nil {
					t.Errorf("EPUB3 plain volume label not retained in TOC: %s", body)
				}
			} else if len(toc.Items) != 1 {
				t.Fatalf("flat EPUB acquired a fake volume: %s", body)
			}
			var got int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM chapters c JOIN books b ON b.id=c.book_id WHERE b.user_id=$1 AND b.id=$2 AND c.is_volume AND c.chapter_index IS NULL", uid, book.Book.ID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if (got == 1) != tc.volume {
				t.Errorf("independent PG volume row = %d, expected label=%v", got, tc.volume)
			}
		})
	}
}
