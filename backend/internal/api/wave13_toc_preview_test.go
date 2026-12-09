//go:build integration

package api_test

import (
	"net/http"
	"testing"
)

func TestWave13TOCPreviewOverrideScope(t *testing.T) {
	mock := newTOCMock(nil)
	server, pool := newTestServer(t, mock)
	base := server.URL + "/api/v1"
	ctx := t.Context()
	user, username, password := seedUser(t, pool)
	token := login(t, base, username, password)
	book := seedMultiSourceBook(t, pool, base, token, user, "Wave 13 preview", 3, 3)
	_, noOverrides := createBook(t, base, token, "Wave 13 other book", book.ActiveSource, "http://mock-ms1.example/other")
	insertChapters(t, pool, noOverrides.ID, book.ActiveSource, 3, "http://mock-ms1.example/other/ch%d")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE chapters SET sort_order=sort_order+10 WHERE book_id=$1 AND source_id=$2`, book.BookID, book.ActiveSource)
	exec(`INSERT INTO chapters (book_id, source_id, sort_order, title, normalized_title, url, url_hash, is_volume)
		VALUES ($1,$2,0,'Volume','volume','','volume:0',true)`, book.BookID, book.ActiveSource)
	exec(`INSERT INTO chapter_source_overrides
		(user_id,book_id,chapter_index,source_id,chapter_url,chapter_title,normalized_title,status)
		VALUES ($1,$2,0,$3,'http://mock-ms2.example/overridden','Overridden','overridden','active'),
		       ($1,$2,1,$3,'http://mock-ms2.example/stale','Stale','stale','stale')`, user, book.BookID, book.OtherSource)
	read := func(id, query string) chapterListResp {
		t.Helper()
		status, list := getChapters(t, base, token, id, query)
		if status != http.StatusOK {
			t.Fatalf("directory response = %d", status)
		}
		return list
	}
	hasOverride := func(item chapterItem) bool {
		return item.IsOverridden != nil && *item.IsOverridden || item.OverrideStatus != nil || item.OverrideSourceName != nil
	}
	active := read(book.BookID.String(), "")
	if active.SourceID != book.ActiveSource || active.Total != 3 || len(active.Items) != 4 ||
		!active.Items[0].IsVolume || active.Items[0].ChapterIndex != nil || hasOverride(active.Items[0]) ||
		active.Items[1].OverrideStatus == nil || *active.Items[1].OverrideStatus != "active" ||
		active.Items[2].OverrideStatus == nil || *active.Items[2].OverrideStatus != "stale" || hasOverride(active.Items[3]) {
		t.Fatalf("active directory lost its existing cover/volume semantics: %+v", active)
	}
	preview := read(book.BookID.String(), "?source_id="+book.OtherSource.String())
	if preview.SourceID != book.OtherSource || preview.Total != 3 || len(preview.Items) != 3 {
		t.Fatalf("invalid standby layout: %+v", preview)
	}
	for i, item := range preview.Items {
		if item.ChapterIndex == nil || *item.ChapterIndex != i || hasOverride(item) {
			t.Errorf("standby chapter %d (%s) incorrectly associated with active override: %t", i, item.Url, hasOverride(item))
		}
	}
	otherBook := read(noOverrides.ID.String(), "")
	if len(otherBook.Items) != 3 || hasOverride(otherBook.Items[0]) || hasOverride(otherBook.Items[1]) {
		t.Fatal("another book inherited overrides")
	}
	_, otherUser, otherPassword := seedUser(t, pool)
	otherToken := login(t, base, otherUser, otherPassword)
	if status, _ := getChapters(t, base, otherToken, book.BookID.String(), "?source_id="+book.OtherSource.String()); status != http.StatusNotFound {
		t.Fatalf("unrelated user got status %d", status)
	}
	if mock.Count() != 0 || dbString(t, pool, "SELECT active_source_id::text FROM books WHERE id=$1", book.BookID) != book.ActiveSource.String() {
		t.Fatal("stored preview changed active source or accessed the fetcher")
	}
	t.Logf("active=%d standby=%d volume=true stale_active_metadata=true alternate_book=%d unrelated_user=404 fetches=%d",
		active.Total, preview.Total, otherBook.Total, mock.Count())
}
