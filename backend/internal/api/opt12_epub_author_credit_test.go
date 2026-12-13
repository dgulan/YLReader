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

func TestOPT12EPUBPrefersUniquelyCreditedAuthor(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	uid, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	for _, c := range []struct {
		name, titles, want string
		override           *string
	}{
		{"opf2_author_after_translator", `<dc:creator xmlns:opf="http://www.idpf.org/2007/opf" opf:role="trl">译者甲</dc:creator><dc:creator xmlns:opf="http://www.idpf.org/2007/opf" opf:role="aut">作者乙</dc:creator>`, "作者乙", nil},
		{"opf3_refined_author_after_editor", `<dc:creator id="ed">编者丙</dc:creator><dc:creator id="aut">小说作者</dc:creator><meta refines="#ed" property="role" scheme="marc:relators">edt</meta><meta refines="#aut" property="role" scheme="marc:relators">aut</meta>`, "小说作者", nil},
		{"ordinary_first_creator_control", `<dc:creator>默认作者</dc:creator><dc:creator>第二作者</dc:creator>`, "默认作者", nil},
		{"multiple_role_candidates_keep_legacy_control", `<dc:creator id="default">旧顺序</dc:creator><dc:creator id="one">作者一</dc:creator><dc:creator id="two">作者二</dc:creator><meta refines="#one" property="role" scheme="marc:relators">aut</meta><meta refines="#two" property="role" scheme="marc:relators">aut</meta>`, "旧顺序", nil},
		{"user_author_override_control", `<dc:creator id="c">作者</dc:creator><meta refines="#c" property="role" scheme="marc:relators">aut</meta>`, "手动指定", newOPT09String(" 手动指定 ")},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := buildEPUB(t, c.name, "METADATA-PLACEHOLDER", []epubChapter{{Title: "第一章", Content: "书页正文。"}}, nil)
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
				marker := "<dc:creator>METADATA-PLACEHOLDER</dc:creator>"
				if seen || strings.Count(string(raw), marker) != 1 {
					t.Fatal("fixture OPF identity")
				}
				seen = true
				w, err := zw.Create(f.Name)
				if err != nil {
					t.Fatal(err)
				}
				value := strings.Replace(string(raw), marker, c.titles, 1)
				if strings.Contains(c.titles, "marc:relators") {
					value = strings.Replace(value, `version="2.0"`, `version="3.0"`, 1)
				}
				if _, err := io.WriteString(w, value); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); !seen || err != nil {
				t.Fatalf("finish EPUB %v", err)
			}
			status, raw := importBook(t, base, token, c.name+".epub", nil, c.override, b.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import status %d %s", status, raw)
			}
			imported := decodeImport(t, raw)
			var sqlName string
			if err := db.QueryRow(t.Context(), "select author from books where id=$1 and user_id=$2", imported.Book.ID, uid).Scan(&sqlName); err != nil {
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
			if stored.Author != c.want || sqlName != c.want {
				t.Fatalf("OPT12_EPUB_CREDITED_AUTHOR: stored %q/SQL %q want %q", stored.Author, sqlName, c.want)
			}
		})
	}
}
