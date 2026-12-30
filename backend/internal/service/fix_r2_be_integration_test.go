//go:build integration

package service

import (
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func r2Local(t *testing.T) (*pgxpool.Pool, uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	p := testutil.TestPool(t)
	u := seedUserForServiceTest(t, p)
	s, e := NewLocalSourceService(p).EnsureLocalSource(t.Context(), u)
	if e != nil {
		t.Fatal(e)
	}
	b := uuid.New()
	if _, e = p.Exec(t.Context(), `INSERT INTO books(id,user_id,book_type,name,author,active_source_id,active_book_url,total_chapters,normalized_name,normalized_author) VALUES($1,$2,'local','r2local','author',$3,'local://book',1,$4,$5)`, b, u, s.ID, textnorm.NormalizeBook("r2local"), textnorm.NormalizeAuthor("author")); e != nil {
		t.Fatal(e)
	}
	if _, e = p.Exec(t.Context(), `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'chapter','chapter','local://chapter','0123456789abcdef')`, b, s.ID); e != nil {
		t.Fatal(e)
	}
	return p, u, b, s.ID
}
func TestR2BE03LocalOnlineGuard(t *testing.T) {
	p, u, b, local := r2Local(t)
	svc := NewBookService(p, nil, nil)
	_, _, e := svc.Create(t.Context(), u, CreateBookInput{Name: "new-online", Author: "author", BookURL: "https://fixture.invalid/a", SourceID: local})
	if !errors.Is(e, repository.ErrInvalidArgument) {
		t.Errorf("type 3 accepted: %v", e)
	}
	s := &repository.BookSource{UserID: u, BookSourceURL: "https://fixture.invalid", BookSourceName: "fixture", Enabled: true, Rules: []byte("{}")}
	if e = repository.NewSourceRepository().Create(t.Context(), p, s); e != nil {
		t.Fatal(e)
	}
	cover := "https://fixture.invalid/cover"
	_, _, e = svc.Create(t.Context(), u, CreateBookInput{Name: "r2local", Author: "author", BookURL: "https://fixture.invalid/book", SourceID: s.ID, CoverURL: &cover})
	if !errors.Is(e, repository.ErrDuplicate) {
		t.Errorf("local same name accepted: %v", e)
	}
	var count int
	var got *string
	if e = p.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM book_source_mappings WHERE book_id=$1),cover_url FROM books WHERE id=$1`, b).Scan(&count, &got); e != nil || count != 0 || got != nil {
		t.Errorf("local book mutated mappings=%d cover=%v err=%v", count, got, e)
	}
}
func TestR2BE04NoURLCachedCatalogueGuard(t *testing.T) {
	f := relocationSeed(t, 50)
	s := NewMappingService(f.pool)
	// Prove pending without a successful catalogue sync is not an authority.
	if _, e := f.pool.Exec(t.Context(), `UPDATE book_source_mappings SET last_synced_at=NULL WHERE book_id=$1 AND source_id=$2`, f.book, f.b); e != nil {
		t.Fatal(e)
	}
	for _, dry := range []bool{true, false} {
		_, e := s.Switch(t.Context(), f.user, f.book, f.b, nil, dry)
		if !errors.Is(e, ErrRelocationFailed) {
			t.Errorf("unsynced cached catalogue accepted dry=%v err=%v", dry, e)
		}
	}
	var active uuid.UUID
	if e := f.pool.QueryRow(t.Context(), "SELECT active_source_id FROM books WHERE id=$1", f.book).Scan(&active); e != nil || active != f.a {
		t.Errorf("active changed %v %v", active, e)
	}
	var mid uuid.UUID
	if e := f.pool.QueryRow(t.Context(), "SELECT id FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", f.book, f.b).Scan(&mid); e != nil {
		t.Fatal(e)
	}
	if e := s.Delete(t.Context(), f.user, f.book, mid); e != nil {
		t.Fatal(e)
	}
	var count int
	if e := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", f.book, f.b).Scan(&count); e != nil || count != 0 {
		t.Fatalf("orphan catalogue %d %v", count, e)
	}
	newURL := "https://example.com/new-target"
	if _, e := s.Add(t.Context(), f.user, f.book, f.b, newURL, nil); e != nil {
		t.Fatal(e)
	}
	for _, url := range []*string{nil, &newURL} {
		for _, dry := range []bool{true, false} {
			if _, e := s.Switch(t.Context(), f.user, f.book, f.b, url, dry); !errors.Is(e, ErrRelocationFailed) {
				t.Errorf("new URL stale cache accepted dry=%v err=%v", dry, e)
			}
		}
	}
}
func TestR2BE05SwitchBookmarks(t *testing.T) {
	f := relocationSeed(t, 50)
	s := NewMappingService(f.pool)
	if _, e := f.pool.Exec(t.Context(), `UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2`, f.book, f.b); e != nil {
		t.Fatal(e)
	}
	// Two bookmarks from chapters 40 and 41 with identical offset 7 map to the same
	// target (chapter 21, offset 7): both dry-run and real switch must refuse lossy merge.
	if _, e := f.pool.Exec(t.Context(), `UPDATE chapters SET title='target bookmark',normalized_title='bookmark-key' WHERE book_id=$1 AND source_id=$2 AND chapter_index=21`, f.book, f.b); e != nil {
		t.Fatal(e)
	}
	if _, e := f.pool.Exec(t.Context(), `UPDATE chapters SET normalized_title='bookmark-key',title='bookmark-key' WHERE book_id=$1 AND source_id=$2 AND chapter_index IN (40,41)`, f.book, f.a); e != nil {
		t.Fatal(e)
	}
	if _, e := f.pool.Exec(t.Context(), `INSERT INTO bookmarks(user_id,book_id,chapter_index,char_offset,chapter_title,note) VALUES($1,$2,40,7,'bookmark-key','first'),($1,$2,41,7,'bookmark-key','second')`, f.user, f.book); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Switch(t.Context(), f.user, f.book, f.b, nil, true); !errors.Is(e, ErrRelocationFailed) {
		t.Fatalf("dry-run collision: err=%v, want ErrRelocationFailed", e)
	}
	if _, e := s.Switch(t.Context(), f.user, f.book, f.b, nil, false); !errors.Is(e, ErrRelocationFailed) {
		t.Fatalf("switch collision: err=%v, want ErrRelocationFailed", e)
	}
	marks, e := repository.NewBookmarkRepository().ListByBook(t.Context(), f.pool, f.user, f.book)
	if e != nil || len(marks) != 2 || marks[0].Note == nil || marks[1].Note == nil {
		t.Fatalf("collision modified bookmarks: %+v err=%v", marks, e)
	}

	// Separating the second bookmark's char_offset resolves the collision; both relocate with notes intact.
	if _, e := f.pool.Exec(t.Context(), `UPDATE bookmarks SET char_offset=19 WHERE user_id=$1 AND book_id=$2 AND chapter_index=41`, f.user, f.book); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Switch(t.Context(), f.user, f.book, f.b, nil, true); e != nil {
		t.Fatalf("dry-run non-colliding: %v", e)
	}
	marks, e = repository.NewBookmarkRepository().ListByBook(t.Context(), f.pool, f.user, f.book)
	if e != nil || len(marks) != 2 || marks[0].ChapterIndex != 40 {
		t.Fatalf("preview mutated bookmarks: %+v %v", marks, e)
	}
	if _, e = s.Switch(t.Context(), f.user, f.book, f.b, nil, false); e != nil {
		t.Fatalf("switch non-colliding: %v", e)
	}
	marks, e = repository.NewBookmarkRepository().ListByBook(t.Context(), f.pool, f.user, f.book)
	if e != nil || len(marks) != 2 {
		t.Fatalf("bookmarks after switch: %+v err=%v", marks, e)
	}
	notes := map[int32]string{}
	for _, m := range marks {
		if m.ChapterIndex != 21 || m.ChapterTitle != "target bookmark" || m.Note == nil {
			t.Fatalf("unexpected relocated bookmark: %+v", m)
		}
		notes[m.CharOffset] = *m.Note
	}
	if notes[7] != "first" || notes[19] != "second" {
		t.Fatalf("notes lost during relocation: %+v", notes)
	}
}
func TestR2BE06LocalChapterBoundaries(t *testing.T) {
	p, u, b, _ := r2Local(t)
	progress := NewProgressService(p)
	marks := NewBookmarkService(p, nil)
	for _, idx := range []int32{1, 99} {
		_, e := progress.Update(t.Context(), u, &repository.ReadingProgress{UserID: u, BookID: b, ChapterIndex: idx}, 1)
		if !errors.Is(e, repository.ErrInvalidArgument) {
			t.Errorf("progress idx %d accepted %v", idx, e)
		}
		_, e = marks.Create(t.Context(), u, b, CreateBookmarkInput{ChapterIndex: idx, CharOffset: 0})
		if !errors.Is(e, repository.ErrInvalidArgument) {
			t.Errorf("bookmark idx %d accepted %v", idx, e)
		}
	}
	var pcount, bcount int
	if e := p.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM reading_progress WHERE book_id=$1),(SELECT count(*) FROM bookmarks WHERE book_id=$1)`, b).Scan(&pcount, &bcount); e != nil || pcount != 0 || bcount != 0 {
		t.Errorf("rejected writes persisted %d %d %v", pcount, bcount, e)
	}
}
