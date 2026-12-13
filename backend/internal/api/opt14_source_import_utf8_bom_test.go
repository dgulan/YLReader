//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT14UTF8BOMSourceImport(t *testing.T) {
	const single = `{"bookSourceUrl":"https://novels.fixture.invalid","bookSourceName":"青山書源"}`
	const document = "https://import-bom.fixture.invalid/books.json"
	for _, c := range []struct {
		name, data   string
		fromURL      bool
		status, want int
	}{
		{"array_text_bom", "\uFEFF \r\n[" + single + "]", false, 200, 1},
		{"object_url_bom", "\uFEFF" + single, true, 200, 1},
		{"ordinary_array", "[" + single + "]", false, 200, 1},
		{"empty_bom_array", "\uFEFF[]", true, 200, 0},
		{"invalid_second_marker", "\uFEFF\uFEFF[" + single + "]", false, 400, 0},
		{"null_with_bom", "\uFEFFnull", false, 400, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			ft := newTOCMock(map[string]string{document: c.data})
			ts, db := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			tok := login(t, base, user, p)
			route, body := "/sources/import", map[string]any{"format": "legado_json", "data": c.data}
			if c.fromURL {
				route = "/sources/import-url"
				body = map[string]any{"url": document}
			}
			code, raw := doJSON(t, http.MethodPost, base+route, tok, mustJSON(t, body))
			if code != c.status {
				t.Fatalf("OPT14_IMPORT_UTF8_SIGNATURE: HTTP=%d want=%d body=%s", code, c.status, raw)
			}
			if code == http.StatusOK {
				var result api.ImportResult
				if err := json.Unmarshal(raw, &result); err != nil || result.Imported != c.want {
					t.Fatalf("import count: got=%d want=%d err=%v", result.Imported, c.want, err)
				}
			}
			status, raw := doJSON(t, http.MethodGet, base+"/sources", tok, nil)
			var page api.SourcePage
			if err := json.Unmarshal(raw, &page); status != http.StatusOK || err != nil || page.Total != c.want {
				t.Fatalf("persisted sources=%d want=%d HTTP=%d err=%v", page.Total, c.want, status, err)
			}
			if c.want == 1 && (len(page.Items) != 1 || page.Items[0].BookSourceName != "青山書源") {
				t.Fatalf("name not preserved: %s", raw)
			}
		})
	}
}
