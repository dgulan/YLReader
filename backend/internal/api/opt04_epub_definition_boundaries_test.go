//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT04EPUBDefinitionBoundaries(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local book must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, html, want string }{
		{"compact_glossary", `<dl><dt><em>航标</em></dt><dd>引导航行的标志</dd><dt>泊位</dt><dd>停船的位置</dd></dl>`, "航标\n引导航行的标志\n泊位\n停船的位置"},
		{"glossary_between_paragraphs", `<p>前文</p><dl><dt>航标</dt><dd>海上标识</dd></dl><p>后文</p>`, "前文\n\n航标\n海上标识\n\n后文"},
		{"inline_prose", `<p>航<em>标</em>发光</p>`, "航标发光"},
		{"surrounding_paragraphs", `<p>前文</p><p>后文</p>`, "前文\n\n后文"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := buildEPUB(t, tc.name, "Test author", []epubChapter{{Title: "正文", Content: tc.html}}, nil)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, data)
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
			var body api.ChapterContent
			if err := json.Unmarshal(raw, &body); err != nil || status != http.StatusOK {
				t.Fatalf("content %d %v: %s", status, err, raw)
			}
			want := "正文\n\n" + tc.want
			if body.Content != want {
				t.Fatalf("EPUB_DEFINITION_BOUNDARIES: got %q; want %q", body.Content, want)
			}
		})
	}
}
