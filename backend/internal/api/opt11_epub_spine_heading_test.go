//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11SpineFallbackUsesVisibleFirstH1(t *testing.T) {
	for _, tc := range []struct{ name, nav, markup, label string }{
		{"heading_before_body", "", `<h1>夜半 <em>归途</em></h1>`, "夜半 归途"},
		{"template_before_heading", "", `<template><h1>不显示</h1></template><h1>回家</h1>`, "回家"},
		{"declared_nav_keeps_priority", `<li><a href="body.xhtml">原目录</a></li>`, `<h1>正文抬头</h1>`, "原目录"},
		{"blank_first_h1_keeps_numbering", "", `<h1> &#x3000; </h1><h1>后面的节标题</h1>`, "第 1 节"},
		{"hidden_only_heading_control", "", `<section hidden=""><h1>隐藏</h1></section>`, "第 1 节"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := resumeEPUB3Book(t, tc.nav)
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
				if _, err = w.Write([]byte("<html><body>" + tc.markup + "<p>原书正文。</p></body></html>")); err != nil {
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
			if code != http.StatusOK || !strings.HasSuffix(out.Content, "原书正文。") {
				t.Fatalf("body changed %d %q", code, out.Content)
			}
			if toc.Items[0].Title != tc.label {
				t.Fatalf("OPT11_EPUB_VISIBLE_HEADING: got %q want %q", toc.Items[0].Title, tc.label)
			}
		})
	}
}
