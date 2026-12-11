//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT03EPUBTableCellBoundaries(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	content := `Before <em>ordinary</em> prose.</p><table><thead><tr><th>Station</th><th>Time</th></tr></thead><tbody><tr><td>East <b>Pier</b></td><td>08:30</td></tr><tr><td>West</td><td>09:00</td></tr></tbody></table><p>After ordinary prose.`
	data := buildEPUB(t, "Railway timetable", "Test author", []epubChapter{{Title: "Timetable", Content: content}}, nil)
	status, raw := importBook(t, base, token, "epub-table-boundaries.epub", nil, nil, data)
	if status != http.StatusCreated {
		t.Fatalf("import status %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
	var body api.ChapterContent
	if err := json.Unmarshal(raw, &body); err != nil || status != http.StatusOK {
		t.Fatalf("body status %d, err %v: %s", status, err, raw)
	}
	if !strings.Contains(body.Content, "Before ordinary prose.") || !strings.HasSuffix(body.Content, "After ordinary prose.") {
		t.Fatalf("ordinary inline text changed: %q", body.Content)
	}
	if !strings.Contains(body.Content, "Station\nTime\n\nEast Pier\n08:30\n\nWest\n09:00") {
		t.Fatalf("table cells lost their boundaries: %q", body.Content)
	}
}
