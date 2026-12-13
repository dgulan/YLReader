//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/textnorm"
)

func TestOPT09UnmovedReadingLabelSurvivesOtherChapterReorder(t *testing.T) {
	const origin = "https://opt09-unmoved-label.fixture.invalid"
	const catalog = origin + "/catalog"
	const original = "第一章 初雪"
	const renamed = "第一章 山雪"
	const custom = "读者手记标题"
	page := func(order []string, title string) string {
		titles := map[string]string{"a": title, "b": "第二章 薄雾", "c": "第三章 日色", "d": "第四章 归途"}
		out := "<ul class='list'>"
		for _, k := range order {
			out += fmt.Sprintf("<li><a href='/c/%s'>%s</a></li>", k, titles[k])
		}
		return out + "</ul>"
	}
	for _, c := range []struct {
		name, saveTitle, saveKey, newTitle string
		order                              []string
		idx, delta                         int
	}{
		{"unrelated_reorder_preserves_custom", custom, "reader:manual", renamed, []string{"a", "c", "b"}, 0, 0},
		{"reorder_append_preserves_custom_updates_percent", custom, "reader:manual", renamed, []string{"a", "c", "b", "d"}, 0, 1},
		{"pure_rename_preserves_custom", custom, "reader:manual", renamed, []string{"a", "b", "c"}, 0, 0},
		{"reorder_renames_matching_catalog", original, textnorm.NormalizeChapter(original), renamed, []string{"a", "c", "b"}, 0, 1},
		{"real_move_keeps_existing_relocation_contract", custom, "reader:manual", renamed, []string{"b", "a", "c"}, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{catalog: page([]string{"a", "b", "c"}, original), origin + "/c/a": "<p id='content'>初雪正文</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var id uuid.UUID
			seedBookWithTOC(t, base, token, &id, src, catalog, "目录与读者标签")
			path := base + "/books/" + id.String()
			put := func(v, i int) (int, []byte) {
				return doJSONH(t, http.MethodPut, path+"/progress", token, mustJSON(t, map[string]any{"chapter_index": i, "char_offset": 17, "chapter_ratio": .25, "chapter_title": c.saveTitle, "normalized_title": c.saveKey, "device_id": "fixture", "client_updated_at": "2025-01-01T00:00:00Z"}), map[string]string{"If-Match": fmt.Sprintf("\"%d\"", v)})
			}
			read := func() api.Progress {
				t.Helper()
				code, b := doJSON(t, http.MethodGet, path+"/progress", token, nil)
				var p api.Progress
				if err := json.Unmarshal(b, &p); code != 200 || err != nil {
					t.Fatalf("progress read %d %v", code, err)
				}
				return p
			}
			if s, b := put(1, 0); s != 200 {
				t.Fatalf("seed %d %s", s, b)
			}
			s, b := doJSON(t, http.MethodPost, path+"/bookmarks", token, mustJSON(t, map[string]any{"chapter_index": 1, "char_offset": 6, "chapter_title": "读者书签", "note": "记住这段", "excerpt": "原有摘录"}))
			var mark api.Bookmark
			if err := json.Unmarshal(b, &mark); s != 201 || err != nil {
				t.Fatalf("bookmark %d %v", s, err)
			}
			before := read()
			if opt06Text(before.ChapterTitle) != c.saveTitle || opt06Text(before.NormalizedTitle) != c.saveKey {
				t.Fatal("write did not preserve fixture identity")
			}
			mock.Set(catalog, page(c.order, c.newTitle))
			if code, cat := getChapters(t, base, token, id.String(), "?refresh=true"); code != 200 || cat.Total != len(c.order) {
				t.Fatalf("refresh %d %+v", code, cat)
			}
			after := read()
			wantTitle, wantKey := c.saveTitle, c.saveKey
			if c.idx != 0 || c.saveTitle == original {
				wantTitle, wantKey = c.newTitle, textnorm.NormalizeChapter(c.newTitle)
			}
			wantPct := float64(8.33)
			if len(c.order) == 4 {
				wantPct = 6.25
			}
			if c.idx == 1 {
				wantPct = 41.67
			}
			if after.ChapterIndex != c.idx || after.CharOffset != 17 || after.ChapterRatio != before.ChapterRatio || after.ProgressPercent == nil || *after.ProgressPercent != wantPct {
				t.Fatalf("unrelated position drift: before=%+v after=%+v want percent=%v", before, after, wantPct)
			}
			var actualTitle, actualKey string
			var actualVersion int
			if err := db.QueryRow(t.Context(), "select chapter_title,normalized_title,version from reading_progress where user_id=$1 and book_id=$2", uid, id).Scan(&actualTitle, &actualKey, &actualVersion); err != nil {
				t.Fatal(err)
			}
			if opt06Text(after.ChapterTitle) != wantTitle || opt06Text(after.NormalizedTitle) != wantKey || actualTitle != wantTitle || actualKey != wantKey || after.Version != before.Version+c.delta || actualVersion != after.Version {
				t.Errorf("OPT09_UNMOVED_READER_LABEL_CHANGED: got title=%q key=%q version=%d, want %q %q %d", actualTitle, actualKey, actualVersion, wantTitle, wantKey, before.Version+c.delta)
			}
			status, raw := doJSON(t, http.MethodGet, base+"/books", token, nil)
			var shelf struct{ Items []api.Book }
			if err := json.Unmarshal(raw, &shelf); status != 200 || err != nil || len(shelf.Items) != 1 || shelf.Items[0].Progress == nil || shelf.Items[0].Progress.Version != after.Version {
				t.Fatalf("shelf drift %d %s", status, raw)
			}
			var bidx, boff int
			var title, note, excerpt string
			if err := db.QueryRow(t.Context(), "select chapter_index,char_offset,chapter_title,note,excerpt from bookmarks where id=$1", mark.Id).Scan(&bidx, &boff, &title, &note, &excerpt); err != nil || bidx < 0 || bidx >= len(c.order) || c.order[bidx] != "b" || boff != 6 || title != "读者书签" || note != "记住这段" || excerpt != "原有摘录" {
				t.Fatalf("bookmark drift %d %d %s %s %s %v", bidx, boff, title, note, excerpt, err)
			}
			code, body := getContent(t, base, token, id.String(), fmt.Sprintf("?chapter_index=%d", after.ChapterIndex))
			if code != 200 || body.Content != "初雪正文" {
				t.Fatalf("reading continuity %d %s", code, body.Content)
			}
			wantStatus := 200
			if c.delta != 0 {
				wantStatus = 409
			}
			if code, raw := put(before.Version, c.idx); code != wantStatus {
				t.Errorf("OPT09_UNMOVED_READER_LABEL_CHANGED: old version status=%d want=%d %s", code, wantStatus, raw)
			}
		})
	}
}
