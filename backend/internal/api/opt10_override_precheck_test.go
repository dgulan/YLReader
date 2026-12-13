//go:build integration

package api_test

import (
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"testing"
)

func TestOPT10OverrideChecksChapterBeforeTrial(t *testing.T) {
	const origin = "https://opt10-override.fixture.invalid"
	const catalogue = origin + "/toc"
	const replacement = origin + "/replacement"
	const broken = origin + "/no-body"
	mock := newTOCMock(map[string]string{
		catalogue:   tocPage(false, []string{"/one", "/two"}, ""),
		replacement: `<div id="content"><p>合格试取。</p></div>`,
		broken:      `<div>没有候选正文</div>`,
	})
	ts, db := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	uid, user, pass := seedUser(t, db)
	token := login(t, base, user, pass)
	source := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", ""))
	var book uuid.UUID
	seedBookWithTOC(t, base, token, &book, source, catalogue, "单章候选检查")
	for _, tc := range []struct {
		name, target         string
		index, want, fetches int
	}{
		{"invalid_index_reachable", replacement, 7, http.StatusBadRequest, 0},
		{"invalid_index_broken", broken, 7, http.StatusBadRequest, 0},
		{"valid_index_broken_control", broken, 0, http.StatusUnprocessableEntity, 1},
		{"valid_index_control", replacement, 1, http.StatusOK, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := mock.Count()
			status, raw := doJSON(t, http.MethodPost, fmt.Sprintf("%s/books/%s/chapters/%d/override", base, book, tc.index), token,
				mustJSON(t, map[string]any{"chapter_url": tc.target, "source_id": source.String()}))
			got := mock.Count() - before
			if status != tc.want || got != tc.fetches {
				t.Errorf("OPT10_OVERRIDE_PRECHECK: status=%d fetches=%d want %d/%d %s", status, got, tc.want, tc.fetches, raw)
			}
			wantRows := 0
			if tc.want == http.StatusOK {
				wantRows = 1
			}
			if n := dbInt(t, db, `SELECT count(*) FROM chapter_source_overrides WHERE user_id=$1 AND book_id=$2 AND chapter_index=$3`, uid, book, tc.index); n != wantRows {
				t.Fatalf("override rows=%d want %d", n, wantRows)
			}
		})
	}
}
