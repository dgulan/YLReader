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

func TestOPT09EPUBBlankTrailingTitleDoesNotEraseMetadata(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	uid, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	for _, c := range []struct {
		name, titles, want string
		override           *string
	}{
		{"empty_trailing_title", "<dc:title>江南行记</dc:title><dc:title/>", "江南行记", nil},
		{"space_trailing_title", "<dc:title>远山笔记</dc:title><dc:title> &#x3000; </dc:title>", "远山笔记", nil},
		{"multiple_real_titles_keep_existing_precedence", "<dc:title>书名甲</dc:title><dc:title> 书名乙 </dc:title>", "书名乙", nil},
		{"no_metadata_uses_filename", "<dc:title/><dc:title> &#x3000; </dc:title>", "no_metadata_uses_filename", nil},
		{"explicit_title_still_wins", "<dc:title>字符保留</dc:title><dc:title/>", "自定书名", newOPT09String(" 自定书名 ")},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := buildEPUB(t, "METADATA-PLACEHOLDER", "合成作者", []epubChapter{{Title: "第一章", Content: "书页正文。"}}, nil)
			zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
			if err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			zw := zip.NewWriter(&b)
			seen := false
			for _, f := range zr.File {
				if f.Name != "OEBPS/content.opf" {
					if err := zw.Copy(f); err != nil {
						t.Fatal(err)
					}
					continue
				}
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				raw, rerr := io.ReadAll(rc)
				cerr := rc.Close()
				if rerr != nil || cerr != nil {
					t.Fatalf("read OPF %v %v", rerr, cerr)
				}
				marker := "<dc:title>METADATA-PLACEHOLDER</dc:title>"
				if seen || strings.Count(string(raw), marker) != 1 {
					t.Fatal("fixture OPF identity")
				}
				seen = true
				w, err := zw.Create(f.Name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, strings.Replace(string(raw), marker, c.titles, 1)); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); !seen || err != nil {
				t.Fatalf("finish EPUB %v", err)
			}
			status, raw := importBook(t, base, token, c.name+".epub", c.override, nil, b.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import status %d %s", status, raw)
			}
			imported := decodeImport(t, raw)
			var sqlName string
			if err := db.QueryRow(t.Context(), "select name from books where id=$1 and user_id=$2", imported.Book.ID, uid).Scan(&sqlName); err != nil {
				t.Fatal(err)
			}
			code, detail := doJSON(t, http.MethodGet, base+"/books/"+imported.Book.ID.String(), token, nil)
			var stored api.Book
			if err := json.Unmarshal(detail, &stored); err != nil || code != 200 || stored.Id != imported.Book.ID {
				t.Fatalf("details %d %s %v", code, detail, err)
			}
			if code, read := getContent(t, base, token, imported.Book.ID.String(), "?chapter_index=0"); code != 200 || !strings.Contains(read.Content, "书页正文。") {
				t.Fatalf("chapter %d %+v", code, read)
			}
			if stored.Name != c.want || sqlName != c.want {
				t.Fatalf("OPT09_EPUB_VALID_TITLE_ERASED: stored %q/SQL %q want %q", stored.Name, sqlName, c.want)
			}
		})
	}
}
func newOPT09String(v string) *string { return &v }
