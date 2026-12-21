//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11TXTVolumeOrdinalGlyphs(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pw := seedUser(t, db)
	token := login(t, base, name, pw)
	for _, tc := range []struct {
		name     string
		headings []string
	}{
		{"ideographic_zero", []string{"第〇卷 启程", "卷一〇 归途", "第一〇卷 尾标"}},
		{"alternate_two", []string{"第两卷 启程", "卷兩 归途", "第二卷 尾标"}},
		{"fullwidth", []string{"第１卷 启程", "卷２ 归途", "第３卷 尾标"}},
		{"halfwidth_unchanged", []string{"第1卷 启程", "卷2 归途", "第3卷 尾标"}},
		{"chinese_digits_unchanged", []string{"第一卷 启程", "卷二 归途", "第三卷 尾标"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const a = "灯火落在岸边。"
			const b = "船又靠了码头。"
			source := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n", tc.headings[0], a, tc.headings[1], b, tc.headings[2])
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(source))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			endpoint := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, endpoint+"/chapters", token, nil)
			var list api.ChapterList
			if err := json.Unmarshal(raw, &list); err != nil || status != http.StatusOK {
				t.Fatalf("toc %d %v: %s", status, err, raw)
			}
			var titles []string
			for _, item := range list.Items {
				titles = append(titles, item.Title)
			}
			if !slices.Equal(titles, tc.headings) || list.Total != 2 {
				t.Fatalf("OPT11_VOLUME_ORDINAL_GLYPHS: titles=%q total=%d, want %q total=2", titles, list.Total, tc.headings)
			}
			for i, word := range []string{a, b} {
				ch := list.Items[i]
				if ch.IsVolume || ch.ChapterIndex == nil || *ch.ChapterIndex != i {
					t.Fatalf("readable position %d: %+v", i, ch)
				}
				status, body := getContent(t, base, token, book.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if status != 200 || body.Content != word {
					t.Fatalf("wrong text index=%d: %d %q", i, status, body.Content)
				}
			}
			last := list.Items[2]
			if !last.IsVolume || last.ChapterIndex != nil {
				t.Fatalf("empty marker became a readable chapter: %+v", last)
			}
		})
	}
}
