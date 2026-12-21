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

func TestOpt06TOCPageHostIdentity(t *testing.T) {
	const root = "https://catalog.example.com"
	const first = root + "/Books?p=1"
	for _, tc := range []struct {
		name, next string
		loop       bool
	}{
		{"same_document_host_case", "https://CATALOG.EXAMPLE.COM/Books?p=1", true},
		{"same_document_fragment", first + "#start", true},
		{"distinct_query", "https://CATALOG.EXAMPLE.COM/Books?p=2", false},
		{"distinct_path_case", "https://CATALOG.EXAMPLE.COM/books?p=1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{first: tocPage(false, []string{"/c1"}, tc.next)})
			if tc.next != first {
				mock.Set(tc.next, tocPage(false, []string{"/c2"}, ""))
			}
			ts, pool := newTestServerOpt(t, mock, func(deps *api.Deps) {
				deps.TOC = deps.TOC.WithSleep(func(context.Context, time.Duration) error { return nil })
			})
			base := ts.URL + "/api/v1"
			uid, username, password := seedUser(t, pool)
			token := login(t, base, username, password)
			source := seedSource(t, pool, uid, root, tocRulesJSON("ul.list li", "a@text", "a@href", "", "a.next@href"))
			status, book := createBook(t, base, token, "目录翻页"+tc.name, source, first)
			if status != http.StatusCreated {
				t.Fatalf("create %d", status)
			}
			pre := mock.Count()
			status, list := getChapters(t, base, token, book.ID.String(), "")
			got := mock.Calls()[pre:]
			if tc.loop {
				if status != http.StatusUnprocessableEntity || !slices.Equal(got, []string{first}) {
					t.Errorf("same page must stop before refetch: status=%d requests=%v", status, got)
				}
				if n := dbInt(t, pool, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book.ID, source); n != 0 {
					t.Errorf("cyclic directory must not publish chapters: count=%d", n)
				}
				return
			}
			if status != http.StatusOK || list.Total != 2 || len(list.Items) != 2 || !slices.Equal(got, []string{first, tc.next}) {
				t.Fatalf("distinct page must retain requested URL and both rows: status=%d total=%d requests=%v", status, list.Total, got)
			}
			for i, it := range list.Items {
				if it.ChapterIndex == nil || *it.ChapterIndex != i || it.SortOrder != i {
					t.Errorf("chapter %d out of order: %+v", i, it)
				}
			}
		})
	}
}
