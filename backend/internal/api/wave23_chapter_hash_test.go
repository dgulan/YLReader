//go:build integration

package api_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/repository"
)

func TestWave22AUDW2101(t *testing.T) {
	const host = "https://audit-wave22.invalid"
	mock := newTOCMock(map[string]string{
		host + "/u":     "<div id='text'>First chapter only</div><a class='next' href='/next1'>Next</a>",
		host + "/next1": "<div id='text'>Second chapter contamination</div>",
	})
	ts, db := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	user, name, pass := seedUser(t, db)
	peer, peerName, peerPass := seedUser(t, db)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	src := seedSource(t, db, user, host, contentRulesJSON("ul li", "a@text", "a@href", "", "", "div#text@text", "a.next@href"))
	otherSource := seedSource(t, db, user, "https://other-hash.invalid", "{}")
	newBook := func(name string) uuid.UUID {
		t.Helper()
		status, b := createBook(t, base, token, name, src, host+"/"+strings.ReplaceAll(strings.ToLower(name), " ", "-"))
		if status != 201 {
			t.Fatalf("seed book HTTP %d", status)
		}
		return b.ID
	}
	mixed, normal := newBook("Mixed"), newBook("Canonical")
	hash := func(url string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(url))) }
	insert := func(b, s uuid.UUID, i *int, order int, path, digest string) {
		t.Helper()
		if digest == "" {
			digest = hash(host + path)
		}
		execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume) VALUES($1,$2,$3,$4,'chapter','chapter',$5,$6,$3::int IS NULL)", b, s, i, order, host+path, digest)
	}
	i0, i1, i2, i3, i4, i5 := 0, 1, 2, 3, 4, 5
	insert(mixed, src, nil, 0, "/u", "volume:0")
	insert(mixed, src, &i0, 1, "/u", "historical")
	insert(mixed, src, &i1, 2, "/next1", "")
	insert(mixed, src, &i2, 3, "/u", "")
	insert(mixed, src, &i3, 4, "/next3", "")
	insert(mixed, src, &i4, 5, "/legacy", "historical-only")
	insert(mixed, src, &i5, 6, "/collision", hash(host+"/legacy"))
	insert(mixed, otherSource, &i0, 0, "/u", "")
	insert(normal, src, &i0, 0, "/u", "")
	insert(normal, src, &i1, 1, "/normal-next", "")
	ctx := t.Context()
	rows, err := db.Query(ctx, "SELECT conname,pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid='chapters'::regclass ORDER BY conname")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, definition string
		if err = rows.Scan(&name, &definition); err != nil {
			t.Fatal(err)
		}
		t.Logf("schema %s %s", name, definition)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("chapter index %s", dbString(t, db, "SELECT indexdef FROM pg_indexes WHERE indexname='uq_chapters_book_source_index'"))
	repo := repository.NewChapterRepository()
	const lower = "SELECT COALESCE((SELECT chapter_index FROM chapters WHERE book_id=$1 AND source_id=$2 AND url=$3 AND chapter_index IS NOT NULL ORDER BY chapter_index LIMIT 1),-1)::text"
	for _, tc := range []struct {
		name       string
		uid, b, s  uuid.UUID
		path, want string
	}{
		{"mixed", user, mixed, src, "/u", host + "/next1"},
		{"wrong_url_hash_then_legacy", user, mixed, src, "/legacy", host + "/collision"},
		{"canonical", user, normal, src, "/u", host + "/normal-next"},
		{"terminal", user, normal, src, "/normal-next", ""},
		{"missing", user, mixed, src, "/missing", ""},
		{"other_source", user, mixed, otherSource, "/u", ""},
		{"other_tenant", peer, mixed, src, "/u", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			early := dbString(t, db, lower, tc.b, tc.s, host+tc.path)
			got, err := repo.NextReadableURL(ctx, db, tc.uid, tc.b, tc.s, host+tc.path)
			t.Logf("earliest URL index=%s actual successor=%q expected=%q", early, got, tc.want)
			if err != nil || got != tc.want {
				t.Errorf("successor=%q err=%v want %q", got, err, tc.want)
			}
		})
	}
	before := wave22BookState(t, db, mixed)
	status, body := getContent(t, base, token, mixed.String(), "?chapter_index=0")
	foreign, _ := getContent(t, base, peerToken, mixed.String(), "?chapter_index=0")
	unchanged := before == wave22BookState(t, db, mixed)
	t.Logf("HTTP=%d body=%q foreign=%d fetches=%d unchanged=%t next_index_one=%t", status, body.Content, foreign, mock.Count(), unchanged, body.NextChapterIndex != nil && *body.NextChapterIndex == 1)
	if status != 200 || body.Content != "First chapter only" || foreign != 404 || mock.Count() != 1 || !unchanged || body.NextChapterIndex == nil || *body.NextChapterIndex != 1 {
		t.Error("pagination failed to stop at the original chapter boundary")
	}
}

func TestWave23ChapterHashMatrix(t *testing.T) {
	const host = "https://matrix-wave23.invalid"
	mock := newTOCMock(nil)
	ts, db := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	uid, name, pass := seedUser(t, db)
	token := login(t, base, name, pass)
	source := seedSource(t, db, uid, host, "{}")
	makeBook := func(path string) uuid.UUID {
		t.Helper()
		status, book := createBook(t, base, token, path, source, host+path)
		if status != 201 {
			t.Fatalf("create book HTTP=%d", status)
		}
		return book.ID
	}
	book, otherBook := makeBook("/matrix"), makeBook("/other")
	rows := []struct {
		index      int
		path, hash string
	}{
		{2, "/canonical-first", ""},
		{5, "/after-canonical", ""},
		{8, "/canonical-first", "old-after"},
		{10, "/legacy-many", "old-1"},
		{12, "/after-many", ""},
		{14, "/legacy-many", "old-2"},
		{18, "/legacy-many", "old-3"},
		{20, "/legacy-alone", "old-alone"},
		{22, "/after-alone", ""},
	}
	for _, row := range rows {
		digest := row.hash
		if digest == "" {
			digest = fmt.Sprintf("%x", sha256.Sum256([]byte(host+row.path)))
		}
		execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,$3,$3,'fixture','fixture',$4,$5)",
			book, source, row.index, host+row.path, digest)
	}
	execWave14(t, db, "INSERT INTO chapters(book_id,source_id,sort_order,title,normalized_title,url,url_hash,is_volume) VALUES($1,$2,0,'volume','volume',$3,'volume:0',true)",
		book, source, host+"/volume-only")
	execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,23,23,'other','other',$3,'other-after')",
		otherBook, source, host+"/other-next")
	// Read the expected boundary independently of the production successor query.
	const firstIndex = "SELECT COALESCE(min(chapter_index),-1)::text FROM chapters WHERE book_id=$1 AND source_id=$2 AND url=$3"
	const nextIndex = "SELECT COALESCE(min(chapter_index),-1)::text FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index>$3::int"
	repo := repository.NewChapterRepository()
	before, otherBefore := wave22BookState(t, db, book), wave22BookState(t, db, otherBook)
	for _, tc := range []struct {
		name, path, wantURL string
		book                uuid.UUID
		first, successor    int
	}{
		{"canonical_before_legacy_and_gap", "/canonical-first", host + "/after-canonical", book, 2, 5},
		{"several_legacy_rows_and_gap", "/legacy-many", host + "/after-many", book, 10, 12},
		{"single_legacy_and_gap", "/legacy-alone", host + "/after-alone", book, 20, 22},
		{"volume_has_no_index", "/volume-only", "", book, -1, -1},
		{"same_source_different_book", "/legacy-alone", "", otherBook, -1, -1},
		{"terminal", "/after-alone", "", book, 22, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := dbString(t, db, firstIndex, tc.book, source, host+tc.path)
			if first != fmt.Sprint(tc.first) {
				t.Fatalf("earliest readable index=%s want=%d", first, tc.first)
			}
			if tc.first >= 0 {
				index := dbString(t, db, nextIndex, tc.book, source, tc.first)
				if index != fmt.Sprint(tc.successor) {
					t.Fatalf("successor index=%s want=%d", index, tc.successor)
				}
				if tc.successor >= 0 {
					row, err := repo.GetByIndex(t.Context(), db, uid, tc.book, source, int32(tc.successor))
					if err != nil || row.URL != tc.wantURL {
						t.Fatalf("successor index readback row=%v err=%v", row, err)
					}
				}
			}
			got, err := repo.NextReadableURL(t.Context(), db, uid, tc.book, source, host+tc.path)
			t.Logf("earliest=%d next_index=%d next_url=%q", tc.first, tc.successor, got)
			if err != nil || got != tc.wantURL {
				t.Errorf("successor=%q err=%v want=%q", got, err, tc.wantURL)
			}
		})
	}
	if before != wave22BookState(t, db, book) || otherBefore != wave22BookState(t, db, otherBook) || mock.Count() != 0 {
		t.Fatal("repository controls changed stored state or made a source request")
	}
}
