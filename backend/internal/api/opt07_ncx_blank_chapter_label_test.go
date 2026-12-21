//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT07NCXBlankChapterLabel(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	data := buildEPUB(t, "NCX with uneven labels", "Test Author", []epubChapter{
		{Title: "", Content: "Opening prose."},
		{Title: "Middle chapter", Content: "Middle prose."},
		{Title: " &#x3000; ", Content: "Closing prose."},
	}, nil)
	status, raw := importBook(t, base, token, "ncx-blank-label.epub", nil, nil, data)
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	endpoint := base + "/books/" + book.Book.ID.String()
	status, raw = doJSON(t, http.MethodGet, endpoint+"/chapters", token, nil)
	var toc api.ChapterList
	if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK || book.ChapterCount != 3 || len(toc.Items) != 3 {
		t.Fatalf("TOC shape %d %v: %s", status, err, raw)
	}
	for i, tc := range []struct{ name, title, prose string }{
		{"empty_label", "第 1 节", "Opening prose."},
		{"named_control", "Middle chapter", "Middle prose."},
		{"whitespace_label", "第 3 节", "Closing prose."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := toc.Items[i]
			if ch.ChapterIndex == nil || *ch.ChapterIndex != i || ch.IsVolume {
				t.Fatalf("unexpected chapter position: %+v", ch)
			}
			status, body := getContent(t, base, token, book.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
			if status != http.StatusOK || !strings.HasSuffix(body.Content, tc.prose) {
				t.Fatalf("body %d %q", status, body.Content)
			}
			if ch.Title != tc.title {
				t.Fatalf("catalog label=%q want=%q", ch.Title, tc.title)
			}
		})
	}
}
