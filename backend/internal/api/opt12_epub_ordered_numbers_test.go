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

func TestOPT12EPUBOrderedListRetainsNumbers(t *testing.T) {
	for _, tc := range []struct{ name, markup, want string }{
		{"start_and_value", `<ol start="4"><li>先观察。</li><li value="9">再记下。</li></ol>`, "4. 先观察。\n\n9. 再记下。"},
		{"reversed_defaults", `<ol reversed><li>先收书。</li><li>后熄灯。</li></ol>`, "2. 先收书。\n\n1. 后熄灯。"},
		{"bullets_control", `<ul><li>放下。</li><li>出门。</li></ul>`, "放下。\n\n出门。"},
		{"non_decimal_control", `<ol type="A"><li>写信。</li><li>投递。</li></ol>`, "写信。\n\n投递。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := resumeEPUB3Book(t, `<li><a href="body.xhtml">正文</a></li>`)
			zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
			if err != nil {
				t.Fatal(err)
			}
			var data bytes.Buffer
			zw := zip.NewWriter(&data)
			replaced := false
			for _, z := range zr.File {
				if z.Name != "OEBPS/body.xhtml" {
					if err := zw.Copy(z); err != nil {
						t.Fatal(err)
					}
					continue
				}
				w, err := zw.Create(z.Name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = w.Write([]byte("<html><body>" + tc.markup + "</body></html>")); err != nil {
					t.Fatal(err)
				}
				replaced = true
			}
			if err := zw.Close(); err != nil || !replaced {
				t.Fatalf("book creation %v %t", err, replaced)
			}
			ts, db := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			_, user, pass := seedUser(t, db)
			token := login(t, base, user, pass)
			status, preview := importBook(t, base, token, tc.name+".epub", nil, nil, data.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d %s", status, preview)
			}
			b := decodeImport(t, preview)
			url := base + "/books/" + b.Book.ID.String()
			status, preview = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(preview, &toc); err != nil || status != http.StatusOK || len(toc.Items) != 1 || toc.Total != 1 || toc.Items[0].ChapterIndex == nil || *toc.Items[0].ChapterIndex != 0 {
				t.Fatalf("toc %d %v: %s", status, err, preview)
			}
			code, out := getContent(t, base, token, b.Book.ID.String(), "?chapter_index=0")
			if code != http.StatusOK || toc.Items[0].Title != "正文" {
				t.Fatalf("identity changed %d %s", code, preview)
			}
			if out.Content != tc.want {
				t.Fatalf("OPT12_EPUB_ORDERED_NUMBERS: got %q want %q", out.Content, tc.want)
			}
		})
	}
}
