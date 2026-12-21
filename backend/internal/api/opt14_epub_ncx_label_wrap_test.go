//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOPT14EPUBNCXLineWrappedLabel(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, user, p := seedUser(t, db)
	token := login(t, base, user, p)
	cases := []struct{ name, label, want, body string }{
		{"literal_wrap", "第一章\n    After the rain", "第一章 After the rain", "庭院裡有風。"},
		{"xml_line_entity", "第二章&#10;&#9;Morning", "第二章 Morning", "清晨有人來。"},
		{"plain_label", "第三章  Two spaces", "第三章  Two spaces", "門外正天亮。"},
		{"nonbreaking_space", "第四章&#160;A title", "第四章\u00a0A title", "有人坐在窗邊。"},
	}
	var chapters []epubChapter
	for _, c := range cases {
		chapters = append(chapters, epubChapter{Title: c.label, Content: c.body})
	}
	status, raw := importBook(t, base, token, "wrapped-ncx.epub", nil, nil, buildEPUB(t, "折行目錄", "樣本", chapters, nil))
	if status != http.StatusCreated {
		t.Fatalf("import HTTP=%d: %s", status, raw)
	}
	b := decodeImport(t, raw)
	status, toc := getChapters(t, base, token, b.Book.ID.String(), "")
	if status != http.StatusOK || b.ChapterCount != len(cases) || len(toc.Items) != len(cases) {
		t.Fatalf("TOC HTTP=%d count=%d rows=%d", status, b.ChapterCount, len(toc.Items))
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if row := toc.Items[i]; row.Title != c.want {
				t.Fatalf("OPT14_NCX_LABEL_WRAP: got %q want %q", row.Title, c.want)
			}
			status, text := getContent(t, base, token, b.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
			if status != http.StatusOK || len(text.Content) < len(c.body) || text.Content[len(text.Content)-len(c.body):] != c.body {
				t.Fatalf("wrong linked chapter HTTP=%d: %q", status, text.Content)
			}
		})
	}
}
