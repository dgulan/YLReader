//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT10EPUBLinkedDivisionHasVolumeFallback(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	for _, tc := range []struct {
		name, head, expectedHead string
		volume, readableHead     bool
	}{
		{"missing_parent_document", `<a href="missing.xhtml">上卷</a>`, "上卷", true, false},
		{"empty_parent_document", `<a href="empty.xhtml">上卷</a>`, "上卷", true, false},
		{"span_control", `<span>上卷</span>`, "上卷", true, false},
		{"readable_parent_control", `<a href="preface.xhtml">序篇</a>`, "序篇", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := resumeEPUB3Book(t, `<li>`+tc.head+`<ol><li><a href="body.xhtml">正文</a></li></ol></li>`)
			zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
			if err != nil {
				t.Fatal(err)
			}
			var blob bytes.Buffer
			zw := zip.NewWriter(&blob)
			for _, f := range zr.File {
				if err := zw.Copy(f); err != nil {
					t.Fatal(err)
				}
			}
			for _, entry := range []struct{ p, v string }{
				{"OEBPS/empty.xhtml", "<html><body> </body></html>"},
				{"OEBPS/preface.xhtml", "<html><body><p>上卷序文。</p></body></html>"},
			} {
				w, err := zw.Create(entry.p)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = io.WriteString(w, entry.v); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, blob.Bytes())
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			imported := decodeImport(t, raw)
			wantCount, child := 1, 0
			if tc.readableHead {
				wantCount, child = 2, 1
			}
			if imported.ChapterCount != wantCount {
				t.Fatalf("readable count %d want %d", imported.ChapterCount, wantCount)
			}
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+imported.Book.ID.String()+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC %d %v: %s", status, err, raw)
			}
			if len(toc.Items) != 2 || toc.Items[0].Title != tc.expectedHead || toc.Items[0].IsVolume != tc.volume {
				t.Fatalf("OPT10_LINKED_VOLUME: %s", raw)
			}
			if (toc.Items[0].ChapterIndex == nil) != tc.volume || toc.Items[1].ChapterIndex == nil || *toc.Items[1].ChapterIndex != child || toc.Items[1].Title != "正文" {
				t.Fatalf("child sequence invalid: %s", raw)
			}
			query := "?chapter_index=0"
			if child == 1 {
				query = "?chapter_index=1"
			}
			status, out := getContent(t, base, token, imported.Book.ID.String(), query)
			if status != http.StatusOK || out.Content != "本章正文。" {
				t.Fatalf("child body %d %q", status, out.Content)
			}
		})
	}
}
