//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestDeleteOverrideAfterTOCReorder(t *testing.T) {
	const origin = "https://catalog.example.com"
	const alternate = "https://other.example.com"
	const page = origin + "/novel"
	mock := newTOCMock(map[string]string{
		page:             tocPage(false, []string{"/a", "/b"}, ""),
		alternate + "/a": "<div id='content'>alternate part A</div>",
		alternate + "/b": "<div id='content'>alternate part B</div>",
	})
	ts, pool := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	uid, user, password := seedUser(t, pool)
	token := login(t, base, user, password)
	rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", "")
	first := seedSource(t, pool, uid, origin, rules)
	second := seedSource(t, pool, uid, alternate, rules)
	var book uuid.UUID
	seedBookWithTOC(t, base, token, &book, first, page, "Override revision")
	path := base + "/books/" + book.String() + "/chapters"
	set := func(index int, end string) {
		t.Helper()
		st, body := doJSON(t, "POST", fmt.Sprintf("%s/%d/override", path, index), token, mustJSON(t, map[string]any{
			"chapter_url": alternate + end, "source_id": second.String(), "active_source_id": first.String(), "active_chapter_url": origin + end,
		}))
		if st != 200 {
			t.Fatalf("post %d %s", st, body)
		}
	}
	set(0, "/a")
	set(1, "/b")
	revision := func() string {
		t.Helper()
		st, body := doJSON(t, "GET", path+"?refresh=true", token, nil)
		var toc struct {
			Items []struct {
				Revision string `json:"override_revision"`
			} `json:"items"`
		}
		if st != 200 || json.Unmarshal(body, &toc) != nil || len(toc.Items) != 2 || toc.Items[0].Revision == "" {
			t.Fatalf("missing revision: %d %s", st, body)
		}
		return toc.Items[0].Revision
	}
	clearAtZero := func(rev string, want int) {
		t.Helper()
		st, body := doJSONH(t, "DELETE", path+"/0/override", token, nil, map[string]string{"X-YLReader-Override-Revision": rev})
		if st != want || (st == 409 && decodeAPIErrorCode(t, body) != "chapter_identity_mismatch") {
			t.Fatalf("delete got %d %s; want %d", st, body, want)
		}
	}
	a := revision()
	mock.Set(page, tocPage(false, []string{"/b", "/a"}, ""))
	b := revision()
	clearAtZero(a, 409)
	set(0, "/b")
	clearAtZero(b, 409)
	if n := dbInt(t, pool, "SELECT count(*) FROM chapter_source_overrides WHERE book_id=$1", book); n != 2 {
		t.Fatalf("stale deletes left %d overrides", n)
	}
	fresh := revision()
	clearAtZero(fresh, 204)
	clearAtZero(fresh, 204)
	if n := dbInt(t, pool, "SELECT chapter_index FROM chapter_source_overrides WHERE book_id=$1 AND chapter_url=$2", book, alternate+"/a"); n != 1 {
		t.Fatalf("A moved to %d", n)
	}
}
