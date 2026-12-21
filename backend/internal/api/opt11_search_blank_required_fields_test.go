//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11BlankSearchFieldsKeepWorkingLegacyRule(t *testing.T) {
	const origin = "https://opt11-blank-search.fixture.invalid"
	const body = `<article><a href="/novel">夜灯</a></article>`
	for _, tc := range []struct {
		name, rules string
		wantResult  bool
	}{
		{"blank_structured_url", `{"searchUrl":"/find","search":{"searchUrl":"  ","bookList":"article","name":"a@text","bookUrl":"a@href"}}`, true},
		{"blank_structured_list", `{"ruleSearchList":"article","search":{"searchUrl":"/find","bookList":"\t  ","name":"a@text","bookUrl":"a@href"}}`, true},
		{"modern_precedence_control", `{"searchUrl":"/other","ruleSearchList":"aside","search":{"searchUrl":"/find","bookList":"article","name":"a@text","bookUrl":"a@href"}}`, true},
		{"missing_legacy_still_ineligible_control", `{"search":{"searchUrl":" /find ","bookList":" ","name":"a@text","bookUrl":"a@href"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{origin + "/find?searchKey=%E5%A4%9C%E7%81%AF&page=1": body})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, tc.rules)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=%E5%A4%9C%E7%81%AF", token, nil)
			var r api.SearchResponse
			if err := json.Unmarshal(raw, &r); err != nil || status != http.StatusOK {
				t.Fatalf("search %d %v %s", status, err, raw)
			}
			if tc.wantResult {
				if r.Total != 1 || len(r.Groups) != 1 || len(r.Groups[0].Items) != 1 || len(r.Failures) != 0 || mock.Count() != 1 {
					t.Fatalf("OPT11_REQUIRED_BLANK_FALLBACK: total=%d requests=%d output=%s", r.Total, mock.Count(), raw)
				}
				if item := r.Groups[0].Items[0]; item.Name != "夜灯" || item.BookUrl != origin+"/novel" || item.SourceId != src {
					t.Fatalf("result identity %s", raw)
				}
			} else if r.Total != 0 || len(r.Groups) != 0 || mock.Count() != 0 {
				t.Fatalf("empty rule control %s calls=%d", raw, mock.Count())
			}
		})
	}
}
