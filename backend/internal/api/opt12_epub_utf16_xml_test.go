//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf16"

	"yreader/backend/internal/api"
)

func TestOPT12EPUBXMLWithExplicitUTF16ByteOrder(t *testing.T) {
	for _, c := range []struct {
		name, target, decl string
		little, valid      bool
	}{
		{"utf16le_package", "OEBPS/content.opf", "UTF-16", true, true},
		{"utf16be_navigation", "OEBPS/toc.ncx", "UTF-16BE", false, true},
		{"mismatched_declaration_control", "OEBPS/content.opf", "UTF-16BE", true, false},
		{"ordinary_xml_control", "", "", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			orig := buildEPUB(t, "真书名", "作者", []epubChapter{{Title: "原来的章名", Content: "读本正文。"}}, nil)
			zr, err := zip.NewReader(bytes.NewReader(orig), int64(len(orig)))
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			changed := false
			for _, part := range zr.File {
				if part.Name != c.target {
					if err := z.Copy(part); err != nil {
						t.Fatal(err)
					}
					continue
				}
				x, err := part.Open()
				if err != nil {
					t.Fatal(err)
				}
				raw, err := io.ReadAll(x)
				closeErr := x.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("open selected doc %v %v", err, closeErr)
				}
				value := strings.TrimSpace(string(raw))
				if strings.HasPrefix(value, "<?xml") {
					_, value, _ = strings.Cut(value, "?>")
				}
				value = `<?xml version="1.0" encoding="` + c.decl + `"?>` + value
				w, err := z.Create(part.Name)
				if err != nil {
					t.Fatal(err)
				}
				var order binary.ByteOrder = binary.BigEndian
				if c.little {
					order = binary.LittleEndian
				}
				words := append([]uint16{0xFEFF}, utf16.Encode([]rune(value))...)
				encoded := make([]byte, 2*len(words))
				for i, v := range words {
					order.PutUint16(encoded[2*i:], v)
				}
				if _, err := w.Write(encoded); err != nil {
					t.Fatal(err)
				}
				changed = true
			}
			if err := z.Close(); err != nil || changed != (c.target != "") {
				t.Fatalf("archive %v changed=%t", err, changed)
			}
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			status, raw := importBook(t, base, token, c.name+".epub", nil, nil, buf.Bytes())
			if !c.valid {
				if status != http.StatusBadRequest {
					t.Fatalf("mismatched BOM was accepted: %d %s", status, raw)
				}
				return
			}
			if status != http.StatusCreated {
				t.Fatalf("OPT12_EPUB_UTF16_XML: import=%d %s", status, raw)
			}
			b := decodeImport(t, raw)
			if b.Book.Name != "真书名" || b.ChapterCount != 1 {
				t.Fatalf("book %+v", b)
			}
			url := base + "/books/" + b.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || len(toc.Items) != 1 {
				t.Fatalf("TOC %d %s %v", status, raw, err)
			}
			if toc.Items[0].Title != "原来的章名" {
				t.Fatalf("OPT12_EPUB_UTF16_XML: %s", raw)
			}
			code, body := getContent(t, base, token, b.Book.ID.String(), "?chapter_index=0")
			if code != 200 || !strings.HasSuffix(body.Content, "读本正文。") {
				t.Fatalf("body %d %q", code, body.Content)
			}
		})
	}
}
