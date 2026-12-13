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

func TestOPT12EPUBGroupedRubyKeepsReadingDistinct(t *testing.T) {
	for _, tc := range []struct{ name, markup, want string }{
		{"grouped_ruby", `读<ruby>海<rtc><rt>hǎi</rt></rtc></ruby>。`, "读海(hǎi)。"},
		{"multiple_annotations", `读<ruby>行<rtc><rt>xíng</rt><rt>háng</rt></rtc></ruby>。`, "读行(xíng)(háng)。"},
		{"direct_annotation_control", `读<ruby>海<rt>hǎi</rt></ruby>。`, "读海(hǎi)。"},
		{"explicit_delimiters_control", `读<ruby>海<rp>〔</rp><rt>hǎi</rt><rp>〕</rp></ruby>。`, "读海〔hǎi〕。"},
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
				if _, err = w.Write([]byte("<html><body><p>" + tc.markup + "</p></body></html>")); err != nil {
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
				t.Fatalf("OPT12_EPUB_GROUPED_RUBY: got %q want %q", out.Content, tc.want)
			}
		})
	}
}
