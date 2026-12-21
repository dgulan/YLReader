//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOPT14EPUBTableCaptionBoundary(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, user, p := seedUser(t, db)
	tok := login(t, base, user, p)
	cases := []struct{ name, body, want string }{
		{"caption_with_rows", `引言</p><section>編者按<table><caption>附表<em>一</em></caption><tr><td>東站</td><td>八點</td></tr></table>下文</section><p>結尾`, "引言\n\n編者按\n\n附表一\n\n東站\n八點\n\n下文\n\n結尾"},
		{"caption_only", `引言</p><section>編者按<table><caption>附表待補</caption></table>下文</section><p>結尾`, "引言\n\n編者按\n\n附表待補\n\n下文\n\n結尾"},
		{"uncaptioned_control", `引言</p><section>編者按<table><tr><td>東站</td><td>八點</td></tr></table>下文</section><p>結尾`, "引言\n\n編者按\n\n東站\n八點\n\n下文\n\n結尾"},
		{"inline_control", `編者按<em>附表</em><span>如下</span>`, "編者按附表如下"},
	}
	var chapters []epubChapter
	for _, c := range cases {
		chapters = append(chapters, epubChapter{Title: c.name, Content: c.body})
	}
	status, raw := importBook(t, base, tok, "table-caption.epub", nil, nil, buildEPUB(t, "附表的讀法", "樣本", chapters, nil))
	if status != http.StatusCreated {
		t.Fatalf("import HTTP=%d: %s", status, raw)
	}
	id := decodeImport(t, raw).Book.ID
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, got := getContent(t, base, tok, id.String(), fmt.Sprintf("?chapter_index=%d", i))
			if status != http.StatusOK {
				t.Fatalf("content HTTP=%d", status)
			}
			if want := c.name + "\n\n" + c.want; got.Content != want {
				t.Fatalf("OPT14_EPUB_CAPTION: got=%q want=%q", got.Content, want)
			}
		})
	}
}
