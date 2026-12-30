//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"
)

func countCallsForURL(calls []string, target string) int {
	n := 0
	for _, u := range calls {
		if u == target {
			n++
		}
	}
	return n
}

func decodeAPIErrorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode error envelope: %v (raw=%s)", err, raw)
	}
	return resp.Error.Code
}

func TestV204ChapterIdentityGuardsRejectShiftedTOCAndSourceSwitch(t *testing.T) {
	const (
		s1BookURL   = "https://id-s1.example.com/book/1"
		s2BookURL   = "https://id-s2.example.com/book/1"
		s2Override  = "https://id-s2.example.com/override/b"
		chAURL      = "https://id-s1.example.com/c/a"
		chBURL      = "https://id-s1.example.com/c/b"
		chNoticeURL = "https://id-s1.example.com/c/notice"
	)

	mock := newTOCMock(map[string]string{
		s1BookURL:  tocPage(false, []string{"/c/a", "/c/b"}, ""),
		s2BookURL:  tocPage(false, []string{"/s2/a", "/s2/b", "/s2/c"}, ""),
		s2Override: `<html><body><div id="content"><p>单章换源试抓正文内容</p></div></body></html>`,
	})
	ts, pool := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	s1 := seedSource(t, pool, userID, "https://id-s1.example.com",
		contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", ""))
	s2 := seedSource(t, pool, userID, "https://id-s2.example.com",
		contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", ""))

	var bookID uuid.UUID
	seedBookWithTOC(t, base, token, &bookID, s1, s1BookURL, "章节身份校验书")

	// 先在设备甲正常写入第 0 章（a）进度，使其标题与目录一致，再获取当前版本号。
	st, raw := doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/progress", token, nil)
	if st != http.StatusOK {
		t.Fatalf("get progress status=%d body=%s", st, raw)
	}
	var initProg struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &initProg); err != nil {
		t.Fatalf("decode init progress: %v", err)
	}
	st, raw = doJSONH(t, http.MethodPut, base+"/books/"+bookID.String()+"/progress", token,
		mustJSON(t, map[string]any{
			"chapter_index": 0,
			"char_offset":   12,
			"chapter_title": "第1章",
			"source_id":     s1.String(),
			"chapter_url":   chAURL,
		}),
		map[string]string{"If-Match": `"` + strconv.Itoa(initProg.Version) + `"`})
	if st != http.StatusOK {
		t.Fatalf("seed progress on ch0 status=%d body=%s", st, raw)
	}
	var prog struct {
		ChapterIndex int `json:"chapter_index"`
		Version      int `json:"version"`
	}
	if err := json.Unmarshal(raw, &prog); err != nil {
		t.Fatalf("decode progress: %v", err)
	}
	if prog.ChapterIndex != 0 {
		t.Fatalf("initial chapter_index=%d want 0", prog.ChapterIndex)
	}

	// 场景 A：另一设备刷新目录，在 a 与 b 之间插入公告；因第 0 章未移动，进度版本号不变。
	mock.Set(s1BookURL, tocPage(false, []string{"/c/a", "/c/notice", "/c/b"}, ""))
	st, raw = doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/chapters?refresh=true", token, nil)
	if st != http.StatusOK {
		t.Fatalf("refresh chapters status=%d body=%s", st, raw)
	}
	st, raw = doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/progress", token, nil)
	if st != http.StatusOK {
		t.Fatalf("get progress after refresh status=%d body=%s", st, raw)
	}
	var progAfterRefresh struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &progAfterRefresh); err != nil {
		t.Fatalf("decode progress after refresh: %v", err)
	}
	if progAfterRefresh.Version != prog.Version {
		t.Fatalf("progress version changed unexpectedly: got %d want %d", progAfterRefresh.Version, prog.Version)
	}

	// A1. 旧设备沿用旧序号 1 + 旧 URL (/c/b) 写进度 -> 即使 If-Match 匹配，也必须 409 chapter_identity_mismatch。
	st, raw = doJSONH(t, http.MethodPut, base+"/books/"+bookID.String()+"/progress", token,
		mustJSON(t, map[string]any{
			"chapter_index": 1,
			"char_offset":   42,
			"chapter_title": "第2章",
			"source_id":     s1.String(),
			"chapter_url":   chBURL,
		}),
		map[string]string{"If-Match": `"` + strconv.Itoa(prog.Version) + `"`})
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("stale progress PUT = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}
	if gotIdx := dbInt(t, pool, `SELECT chapter_index FROM reading_progress WHERE book_id = $1`, bookID); gotIdx != 0 {
		t.Fatalf("progress mutated on mismatch: chapter_index=%d want 0", gotIdx)
	}

	// A2. 旧设备沿用旧序号 1 + 旧 URL (/c/b) 建书签 -> 409 chapter_identity_mismatch，不落库。
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/bookmarks", token,
		mustJSON(t, map[string]any{
			"chapter_index": 1,
			"char_offset":   10,
			"chapter_title": "第2章",
			"source_id":     s1.String(),
			"chapter_url":   chBURL,
		}))
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("stale bookmark POST = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}
	if n := dbInt(t, pool, `SELECT count(*) FROM bookmarks WHERE book_id = $1`, bookID); n != 0 {
		t.Fatalf("bookmark count = %d, want 0", n)
	}

	// A3. 旧设备沿用旧序号 1 + 旧 active_chapter_url (/c/b) 做单章换源 -> 409 且不得触发试抓请求。
	beforeOverrideFetches := countCallsForURL(mock.Calls(), s2Override)
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/chapters/1/override", token,
		mustJSON(t, map[string]any{
			"chapter_url":        s2Override,
			"source_id":          s2.String(),
			"active_source_id":   s1.String(),
			"active_chapter_url": chBURL,
		}))
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("stale override POST = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}
	if countCallsForURL(mock.Calls(), s2Override) != beforeOverrideFetches {
		t.Fatalf("override trial fetch ran despite mismatched active chapter identity")
	}
	if n := dbInt(t, pool, `SELECT count(*) FROM chapter_source_overrides WHERE book_id = $1`, bookID); n != 0 {
		t.Fatalf("override count = %d, want 0", n)
	}

	// A4. 校验通过的新序号 2 + /c/b（以及第 1 章 /c/notice）全部正常写入。
	st, raw = doJSONH(t, http.MethodPut, base+"/books/"+bookID.String()+"/progress", token,
		mustJSON(t, map[string]any{
			"chapter_index": 2,
			"char_offset":   42,
			"chapter_title": "第3章",
			"source_id":     s1.String(),
			"chapter_url":   chBURL,
		}),
		map[string]string{"If-Match": `"` + strconv.Itoa(prog.Version) + `"`})
	if st != http.StatusOK {
		t.Fatalf("matching progress PUT = (%d, %s), want 200", st, raw)
	}
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/bookmarks", token,
		mustJSON(t, map[string]any{
			"chapter_index": 1,
			"char_offset":   5,
			"chapter_title": "公告",
			"source_id":     s1.String(),
			"chapter_url":   chNoticeURL,
		}))
	if st != http.StatusCreated {
		t.Fatalf("matching bookmark POST = (%d, %s), want 201", st, raw)
	}
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/chapters/2/override", token,
		mustJSON(t, map[string]any{
			"chapter_url":        s2Override,
			"source_id":          s2.String(),
			"active_source_id":   s1.String(),
			"active_chapter_url": chBURL,
		}))
	if st != http.StatusOK {
		t.Fatalf("matching override POST = (%d, %s), want 200", st, raw)
	}

	// 场景 B：另一设备已切换到书源 s2；旧设备拿着最新版本号 + 旧 source_id 强写进度必须被 409 拒绝。
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/mappings", token,
		mustJSON(t, map[string]any{
			"source_id": s2.String(),
			"book_url":  s2BookURL,
		}))
	if st != http.StatusCreated {
		t.Fatalf("add s2 mapping status=%d body=%s", st, raw)
	}
	insertChapters(t, pool, bookID, s2, 3, "https://id-s2.example.com/s2/c%d")
	execWave14(t, pool, "UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2 AND book_url=$3", bookID, s2, s2BookURL)

	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/switch-source", token,
		mustJSON(t, map[string]any{
			"source_id": s2.String(),
			"book_url":  s2BookURL,
		}))
	if st != http.StatusOK {
		t.Fatalf("switch-source status=%d body=%s", st, raw)
	}
	st, raw = doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/progress", token, nil)
	if st != http.StatusOK {
		t.Fatalf("get progress after switch status=%d body=%s", st, raw)
	}
	var progAfterSwitch struct {
		ChapterIndex int `json:"chapter_index"`
		Version      int `json:"version"`
	}
	if err := json.Unmarshal(raw, &progAfterSwitch); err != nil {
		t.Fatalf("decode progress after switch: %v", err)
	}

	st, raw = doJSONH(t, http.MethodPut, base+"/books/"+bookID.String()+"/progress", token,
		mustJSON(t, map[string]any{
			"chapter_index": 0,
			"char_offset":   99,
			"chapter_title": "旧源第1章",
			"source_id":     s1.String(),
			"chapter_url":   chAURL,
		}),
		map[string]string{"If-Match": `"` + strconv.Itoa(progAfterSwitch.Version) + `"`})
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("cross-source progress PUT = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}
	if gotOffset := dbInt(t, pool, `SELECT char_offset FROM reading_progress WHERE book_id = $1`, bookID); gotOffset == 99 {
		t.Fatalf("cross-source PUT overwrote reading_progress char_offset")
	}

	// 跨源创建书签和单章换源同样被拒绝。
	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/bookmarks", token,
		mustJSON(t, map[string]any{
			"chapter_index": 0,
			"char_offset":   3,
			"source_id":     s1.String(),
			"chapter_url":   chAURL,
		}))
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("cross-source bookmark POST = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}

	st, raw = doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/chapters/0/override", token,
		mustJSON(t, map[string]any{
			"chapter_url":        s2Override,
			"source_id":          s2.String(),
			"active_source_id":   s1.String(),
			"active_chapter_url": chAURL,
		}))
	if st != http.StatusConflict || decodeAPIErrorCode(t, raw) != "chapter_identity_mismatch" {
		t.Fatalf("cross-source override POST = (%d, %s), want (409, chapter_identity_mismatch)", st, raw)
	}
}
