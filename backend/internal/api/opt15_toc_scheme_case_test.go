//go:build integration

package api_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestOPT15TOCPageSchemeCase(t *testing.T) {
	const origin = "https://catalog-scheme.fixture.invalid"
	const first = origin + "/Upper?p=1"
	for _, tc := range []struct {
		name, next string
		same       bool
	}{
		{"upper_scheme_same_page", "HTTPS://catalog-scheme.fixture.invalid/Upper?p=1", true},
		{"mixed_scheme_and_host_same_page", "hTtPs://CATALOG-SCHEME.FIXTURE.INVALID/Upper?p=1#toc", true},
		{"distinct_query_control", "HTTPS://catalog-scheme.fixture.invalid/Upper?p=2", false},
		{"distinct_path_case_control", "HTTPS://catalog-scheme.fixture.invalid/upper?p=1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{
				first:   tocPage(false, []string{"/one"}, tc.next),
				tc.next: tocPage(false, []string{"/two"}, ""),
			})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) {
				d.TOC = d.TOC.WithSleep(func(context.Context, time.Duration) error { return nil })
			})
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			tok := login(t, base, user, p)
			src := seedSource(t, db, uid, origin, tocRulesJSON("ul.list li", "a@text", "a@href", "", "a.next@href"))
			status, book := createBook(t, base, tok, tc.name, src, first)
			if status != http.StatusCreated {
				t.Fatalf("create HTTP=%d", status)
			}
			n := mock.Count()
			status, toc := getChapters(t, base, tok, book.ID.String(), "")
			calls := mock.Calls()[n:]
			if tc.same {
				if status != http.StatusUnprocessableEntity || !slices.Equal(calls, []string{first}) {
					t.Fatalf("OPT15_TOC_SCHEME_CASE: same document HTTP=%d calls=%v", status, calls)
				}
				if stored := dbInt(t, db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book.ID, src); stored != 0 {
					t.Fatalf("same-page directory published partial chapters: %d", stored)
				}
				return
			}
			if status != http.StatusOK || toc.Total != 2 || !slices.Equal(calls, []string{first, tc.next}) {
				t.Fatalf("distinct page HTTP=%d total=%d calls=%v", status, toc.Total, calls)
			}
		})
	}
}
