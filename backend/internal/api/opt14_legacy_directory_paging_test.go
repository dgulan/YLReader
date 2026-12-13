//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestOPT14LegacyDirectoryPagingWithBlankModernRule(t *testing.T) {
	const origin = "https://catalog-paging-compat.fixture.invalid"
	const first = origin + "/toc/first"
	const second = origin + "/toc/second"
	for _, c := range []struct {
		name, modern, legacy string
		want                 int
	}{
		{"blank_modern", " \n\t　 ", "a.next@href", 2},
		{"empty_modern_control", "", "a.next@href", 2},
		{"modern_rule_wins", "a.other@href", "a.next@href", 1},
		{"no_legacy_control", " \t ", "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{first: tocPage(false, []string{"/c1"}, "/toc/second"), second: tocPage(false, []string{"/c2"}, "")})
			ts, pool := newTestServerOpt(t, mock, func(d *api.Deps) { d.TOC = d.TOC.WithSleep(func(context.Context, time.Duration) error { return nil }) })
			base := ts.URL + "/api/v1"
			uid, user, pw := seedUser(t, pool)
			token := login(t, base, user, pw)
			js, err := json.Marshal(map[string]any{"toc": map[string]string{"chapterList": "ul.list li", "chapterName": "a@text", "chapterUrl": "a@href", "nextTocUrl": c.modern}, "ruleToc": map[string]string{"nextTocUrl": c.legacy}})
			if err != nil {
				t.Fatal(err)
			}
			src := seedSource(t, pool, uid, origin, string(js))
			st, b := createBook(t, base, token, "两页目录", src, first)
			if st != http.StatusCreated {
				t.Fatalf("book HTTP=%d", st)
			}
			at := mock.Count()
			st, v := getChapters(t, base, token, b.ID.String(), "")
			if st != http.StatusOK {
				t.Fatalf("TOC HTTP=%d", st)
			}
			want := []string{first, second}
			got := mock.Calls()[at:]
			if v.Total != c.want || len(v.Items) != c.want || !slices.Equal(want[:c.want], got) {
				t.Fatalf("OPT14_LEGACY_TOC_PAGING: count=%d calls=%v want count=%d calls=%v", v.Total, got, c.want, want[:c.want])
			}
			for i, it := range v.Items {
				if it.ChapterIndex == nil || *it.ChapterIndex != i || it.SortOrder != i || it.Url != origin+[]string{"/c1", "/c2"}[i] {
					t.Fatalf("wrong row %d: %+v", i, it)
				}
			}
		})
	}
}
