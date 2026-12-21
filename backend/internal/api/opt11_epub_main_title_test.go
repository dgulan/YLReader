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

func TestOPT11EPUBRespectsUnambiguousMainTitle(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	uid, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	for _, c := range []struct {
		name, titles, want string
		override           *string
	}{
		{"main_with_subtitle", `<dc:title id="m">雪夜</dc:title><dc:title id="s">北方故事</dc:title><meta refines="#m" property="title-type">main</meta><meta refines="#s" property="title-type">subtitle</meta>`, "雪夜", nil},
		{"main_reference_before_title", `<meta property="title-type" refines="#book"> main </meta><dc:title id="book">风来</dc:title><dc:title>旧世界</dc:title>`, "风来", nil},
		{"ordinary_precedence_control", `<dc:title>书名甲</dc:title><dc:title>书名乙</dc:title>`, "书名乙", nil},
		{"missing_ref_control", `<dc:title id="a">远方</dc:title><dc:title id="b">故乡</dc:title><meta property="title-type" refines="#gone">main</meta>`, "故乡", nil},
		{"conflicting_ref_control", `<dc:title id="a">甲</dc:title><dc:title id="b">乙</dc:title><meta property="title-type" refines="#a">main</meta><meta property="title-type" refines="#b">main</meta>`, "乙", nil},
		{"custom_title_control", `<dc:title id="a">元数据</dc:title><dc:title>副题</dc:title><meta property="title-type" refines="#a">main</meta>`, "自定书名", newOPT09String(" 自定书名 ")},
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
				t.Fatalf("OPT11_EPUB_DECLARED_MAIN_TITLE: stored %q/SQL %q want %q", stored.Name, sqlName, c.want)
			}
		})
	}
}
