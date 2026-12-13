//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT07EPUBBlankCreator(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	override := "  Explicit Author  "
	for _, tc := range []struct {
		name, creators, want string
		override             *string
	}{
		{"skip_empty_creator", "<dc:creator/><dc:creator>李明</dc:creator>", "李明", nil},
		{"skip_blank_creators", "<dc:creator> &#x3000; </dc:creator><dc:creator/><dc:creator>  王梅  </dc:creator><dc:creator>刘青</dc:creator>", "王梅", nil},
		{"first_real_creator_still_wins", "<dc:creator>  First Author </dc:creator><dc:creator>Second Author</dc:creator>", "First Author", nil},
		{"all_blank_remains_unknown", "<dc:creator/><dc:creator> &#x3000; </dc:creator>", "", nil},
		{"explicit_override_still_wins", "<dc:creator/><dc:creator>File Author</dc:creator>", "Explicit Author", &override},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := buildEPUB(t, "Book "+tc.name, "PLACEHOLDER", []epubChapter{{Title: "Start", Content: "Ordinary prose."}}, nil)
			zr, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			n := 0
			for _, entry := range zr.File {
				if entry.Name != "OEBPS/content.opf" {
					if err := zw.Copy(entry); err != nil {
						t.Fatal(err)
					}
					continue
				}
				r, err := entry.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(r)
				closeErr := r.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("read OPF: %v / %v", err, closeErr)
				}
				const placeholder = "<dc:creator>PLACEHOLDER</dc:creator>"
				if strings.Count(string(data), placeholder) != 1 {
					t.Fatal("fixture must contain one author placeholder")
				}
				w, err := zw.Create(entry.Name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, strings.Replace(string(data), placeholder, tc.creators, 1)); err != nil {
					t.Fatal(err)
				}
				n++
			}
			if n != 1 {
				t.Fatalf("OPF entries replaced: %d", n)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			status, raw := importBook(t, base, token, tc.name+".epub", nil, tc.override, buf.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import status %d: %s", status, raw)
			}
			var result struct{ Book api.Book }
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			status, detail := doJSON(t, http.MethodGet, base+"/books/"+result.Book.Id.String(), token, nil)
			var stored api.Book
			if err := json.Unmarshal(detail, &stored); err != nil || status != http.StatusOK || stored.Id != result.Book.Id {
				t.Fatalf("readback status %d, err %v: %s", status, err, detail)
			}
			if result.Book.Author != tc.want || stored.Author != tc.want {
				t.Fatalf("author in import and readback = %q, %q; want %q", result.Book.Author, stored.Author, tc.want)
			}
		})
	}
}
