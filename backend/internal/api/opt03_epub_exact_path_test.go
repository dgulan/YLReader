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

func TestOPT03EPUBExactArchivePath(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct {
		name  string
		exact bool
		want  string
	}{
		{"exact_wins", true, "exact chapter prose"},
		{"legacy_case_fallback", false, "alternate chapter prose"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := buildEPUB(t, "EPUB "+tc.name, "Test author", []epubChapter{{Title: "Chapter One", Content: "exact chapter prose"}}, nil)
			zr, err := zip.NewReader(bytes.NewReader(source), int64(len(source)))
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			zw := zip.NewWriter(&out)
			alt, err := zw.Create("OEBPS/CH1.xhtml")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(alt, "<html><body>alternate chapter prose</body></html>"); err != nil {
				t.Fatal(err)
			}
			for _, entry := range zr.File {
				if !tc.exact && entry.Name == "OEBPS/ch1.xhtml" {
					continue
				}
				if err := zw.Copy(entry); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, out.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
			var content api.ChapterContent
			if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK {
				t.Fatalf("read %d, %v: %s", status, err, raw)
			}
			if !strings.Contains(content.Content, tc.want) {
				t.Fatalf("archive path picked wrong chapter: got %q, want %q", content.Content, tc.want)
			}
		})
	}
}
