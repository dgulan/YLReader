//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT08PreserveTXTVolumeBeforeListFallback(t *testing.T) {
	list := "晨间\n1. 第一项\n2. 第二项\n3. 第三项\n尾声"
	for _, tc := range []struct {
		name, book     string
		titles, bodies []string
		vols           []bool
	}{
		{"numbered_prose", "第一卷 晨\n" + list + "\n第２卷 夜\n四更正文", []string{"第一卷 晨", "第２卷 夜"}, []string{list, "四更正文"}, []bool{false, false}},
		{"empty_heading", "第一卷 空\n第二卷 实\n" + list, []string{"第一卷 空", "第二卷 实"}, []string{list}, []bool{true, false}},
		{"unmarked_prose", "第一卷 晨\n晨间\n第一项\n第二项\n第三项\n尾声\n第２卷 夜\n四更正文", []string{"第一卷 晨", "第２卷 夜"}, []string{"晨间\n第一项\n第二项\n第三项\n尾声", "四更正文"}, []bool{false, false}},
		{"pure_numbered", "1. 一\n甲\n2. 二\n乙\n3. 三\n丙", []string{"1. 一", "2. 二", "3. 三"}, []string{"甲", "乙", "丙"}, []bool{false, false, false}},
		{"single_volume_keeps_fallback", "第一卷 独\n1. 一\n甲\n2. 二\n乙", []string{"序章", "1. 一", "2. 二"}, []string{"第一卷 独", "甲", "乙"}, []bool{false, false, false}},
		{"mixed_chapters", "第一卷 晨\n第一章 河\n河水\n第二卷 夜\n第二章 山\n远山", []string{"序章", "第一章 河", "第二章 山"}, []string{"第一卷 晨", "河水\n第二卷 夜", "远山"}, []bool{false, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
				t.Fatal("local TXT must not fetch")
				return nil, nil
			}})
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			st, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(tc.book))
			if st != http.StatusCreated {
				t.Fatalf("TXT import %d %s", st, raw)
			}
			book := decodeImport(t, raw)
			path := base + "/books/" + book.Book.ID.String()
			st, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); st != 200 || err != nil {
				t.Fatalf("TXT TOC %d %v", st, err)
			}
			var titles []string
			var vols []bool
			idx := 0
			for _, item := range toc.Items {
				titles = append(titles, item.Title)
				vols = append(vols, item.IsVolume)
				if item.IsVolume {
					if item.ChapterIndex != nil {
						t.Fatalf("volume acquired readable index")
					}
				} else {
					if item.ChapterIndex == nil || *item.ChapterIndex != idx {
						t.Fatalf("readable index at %q", item.Title)
					}
					idx++
				}
			}
			if !slices.Equal(titles, tc.titles) || !slices.Equal(vols, tc.vols) || book.ChapterCount != len(tc.bodies) {
				t.Fatalf("OPT08_VOLUME_LIST_COMPETITION: titles=%q volumes=%v count=%d expected=%q/%v/%d", titles, vols, book.ChapterCount, tc.titles, tc.vols, len(tc.bodies))
			}
			for i, w := range tc.bodies {
				st, body := getContent(t, base, token, book.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if st != 200 || strings.TrimSpace(body.Content) != w {
					t.Fatalf("body %d status=%d got=%q want=%q", i, st, body.Content, w)
				}
			}
		})
	}
}
