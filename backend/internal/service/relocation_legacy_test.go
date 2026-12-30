package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/repository"
)

type legacyMatchRow func(...any) error

func (r legacyMatchRow) Scan(dest ...any) error { return r(dest...) }

type legacyMatchRows struct {
	pgx.Rows
	data []legacyMatchChapter
	next int
}

func (r *legacyMatchRows) Close()     {}
func (r *legacyMatchRows) Err() error { return nil }
func (r *legacyMatchRows) Next() bool {
	r.next++
	return r.next <= len(r.data)
}
func (r *legacyMatchRows) Scan(dest ...any) error { return r.data[r.next-1].scan(dest...) }

type legacyMatchChapter struct {
	index int32
	title string
	key   string
}

func (r legacyMatchChapter) scan(dest ...any) error {
	*dest[3].(**int32) = &r.index
	*dest[5].(*string) = r.title
	*dest[6].(*string) = r.key
	return nil
}

type legacyMatchTx struct {
	pgx.Tx
	t              *testing.T
	user, book     uuid.UUID
	active, target uuid.UUID
	old            legacyMatchChapter
	candidates     []legacyMatchChapter
	progress       repository.ReadingProgress
	windows, exact int
	writeCalls     int
	commitCalls    int
}

func (tx *legacyMatchTx) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if !strings.Contains(sql, "c.chapter_index >= $4") || !strings.Contains(sql, "c.chapter_index <= $5") ||
		args[0] != tx.user || args[1] != tx.book || args[2] != tx.target || *args[3].(*int) != 0 || *args[4].(*int) != 30 {
		tx.t.Fatalf("unexpected scoped query %s args=%v", sql, args)
	}
	tx.windows++
	var inWindow []legacyMatchChapter
	for _, ch := range tx.candidates {
		if ch.index <= 30 {
			inWindow = append(inWindow, ch)
		}
	}
	return &legacyMatchRows{data: inWindow}, nil
}

func (tx *legacyMatchTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	switch {
	case strings.HasPrefix(sql, "SELECT active_source_id FROM books"):
		return legacyMatchRow(func(dest ...any) error { *dest[0].(**uuid.UUID) = &tx.active; return nil })
	case strings.Contains(sql, "FOR UPDATE"):
		return legacyMatchRow(func(dest ...any) error { *dest[0].(*uuid.UUID) = tx.book; return nil })
	case strings.Contains(sql, "FROM book_sources WHERE"):
		return legacyMatchRow(func(dest ...any) error { *dest[6].(*bool) = true; return nil })
	case strings.Contains(sql, "FROM books WHERE"):
		return legacyMatchRow(func(dest ...any) error {
			*dest[0].(*uuid.UUID) = tx.book
			*dest[13].(**uuid.UUID) = &tx.active
			*dest[15].(*int32) = 40
			return nil
		})
	case strings.Contains(sql, "FROM reading_progress WHERE"):
		return legacyMatchRow(func(dest ...any) error {
			*dest[3].(*int32) = tx.progress.ChapterIndex
			*dest[4].(*int32) = tx.progress.CharOffset
			*dest[5].(*string) = tx.progress.ChapterTitle
			*dest[6].(*string) = tx.progress.NormalizedTitle
			*dest[11].(*int64) = tx.progress.Version
			return nil
		})
	case strings.Contains(sql, "SELECT EXISTS(SELECT 1 FROM chapters c"):
		if args[0] != tx.user || args[1] != tx.book || args[2] != tx.target {
			tx.t.Fatalf("unexpected catalogue scope %v", args)
		}
		return legacyMatchRow(func(dest ...any) error { *dest[0].(*bool) = true; return nil })
	case strings.Contains(sql, "COALESCE(bool_or(m.book_url=$4),false)"):
		if args[0] != tx.user || args[1] != tx.book || args[2] != tx.target || args[3] != "https://fixture.invalid/book" {
			tx.t.Fatalf("unexpected mapping scope %v", args)
		}
		return legacyMatchRow(func(dest ...any) error {
			*dest[0].(*int), *dest[1].(*bool), *dest[2].(*bool) = 1, true, true
			return nil
		})
	case strings.HasPrefix(sql, "SELECT count(*)"):
		return legacyMatchRow(func(dest ...any) error { *dest[0].(*int) = 40; return nil })
	case strings.Contains(sql, "normalized_title=$3"):
		tx.exact++
		for _, ch := range tx.candidates {
			if ch.index <= 30 && ch.key == args[2] {
				return legacyMatchRow(func(dest ...any) error { *dest[0].(*int32) = ch.index; return nil })
			}
		}
	case strings.Contains(sql, "AND c.chapter_index = $4"):
		if args[2] == tx.active && args[3] == tx.old.index {
			return legacyMatchRow(tx.old.scan)
		}
		for _, ch := range tx.candidates {
			if args[2] == tx.target && args[3] == ch.index {
				return legacyMatchRow(ch.scan)
			}
		}
	case strings.Contains(sql, "similarity(normalized_title"):
		for _, ch := range tx.candidates {
			if ch.key == "fuzzy fixture" {
				return legacyMatchRow(func(dest ...any) error {
					*dest[0].(*int32), *dest[1].(*float64) = ch.index, .8
					return nil
				})
			}
		}
		return legacyMatchRow(func(...any) error { return pgx.ErrNoRows })
	default:
		tx.t.Fatalf("unexpected query %s", sql)
	}
	return legacyMatchRow(func(...any) error { return pgx.ErrNoRows })
}

func (tx *legacyMatchTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(sql, "SET LOCAL ") {
		return pgconn.CommandTag{}, nil
	}
	tx.writeCalls++
	return pgconn.CommandTag{}, errors.New("unexpected write")
}

func (tx *legacyMatchTx) Commit(context.Context) error {
	tx.commitCalls++
	return errors.New("unexpected commit")
}

func newLegacyMatchTx(t *testing.T, raw, key, activeRaw, activeKey string, candidates []legacyMatchChapter) *legacyMatchTx {
	return &legacyMatchTx{
		t: t, user: uuid.New(), book: uuid.New(), active: uuid.New(), target: uuid.New(),
		old: legacyMatchChapter{10, activeRaw, activeKey}, candidates: candidates,
		progress: repository.ReadingProgress{ChapterIndex: 10, ChapterTitle: raw, NormalizedTitle: key, CharOffset: 24, Version: 7},
	}
}

func TestLegacyChapterRelocation(t *testing.T) {
	const title = "第一〇八章"
	bad := legacyMatchChapter{10, "第八章", "n:8"}
	fresh := legacyMatchChapter{11, "第108章", "n:108"}
	old := legacyMatchChapter{11, title, "n:8"}
	duplicate := legacyMatchChapter{12, title, "n:8"}
	outside := legacyMatchChapter{31, title, "n:108"}
	for _, test := range []struct {
		name, raw, key, activeRaw, activeKey string
		rows                                 []legacyMatchChapter
		want                                 int32
		window                               bool
	}{
		{"polluted_progress", title, "n:8", title, "n:108", []legacyMatchChapter{bad, fresh}, 11, true},
		{"polluted_source_directory", "", "", title, "n:8", []legacyMatchChapter{bad, fresh}, 11, true},
		{"missing_progress_title_current_directory_key", "", "", title, "n:108", []legacyMatchChapter{bad, fresh}, 11, false},
		{"correct_key", title, "n:108", title, "n:108", []legacyMatchChapter{bad, fresh}, 11, false},
		{"old_and_new_target_keys", title, "n:8", title, "n:8", []legacyMatchChapter{bad, old}, 11, true},
		{"ambiguous_current_title", title, "n:8", title, "n:8", []legacyMatchChapter{bad, fresh, duplicate}, -1, true},
		{"ratio_would_select_conflict", title, "n:8", title, "n:8", []legacyMatchChapter{bad, outside}, -1, true},
		{"missing_raw_title", "", "n:8", "", "n:8", []legacyMatchChapter{bad, fresh}, -1, false},
		{"missing_candidate_title", title, "n:8", title, "n:8", []legacyMatchChapter{fresh, {12, "", "n:8"}}, -1, true},
		{"source_disagrees_with_progress", title, "n:8", "第八章", "n:8", []legacyMatchChapter{bad, fresh}, -1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			tx := newLegacyMatchTx(t, test.raw, test.key, test.activeRaw, test.activeKey, test.rows)
			book := &repository.Book{ID: tx.book, ActiveSourceID: &tx.active, TotalChapters: 40}
			progress := tx.progress
			chapter, strategy, confidence, _, err := relocateChapter(context.Background(), tx, tx.user, book, tx.target, &progress)
			if test.want < 0 {
				if !errors.Is(err, ErrRelocationFailed) || chapter != nil || tx.writeCalls != 0 || progress != tx.progress {
					t.Fatalf("got chapter=%+v, err=%v, progress=%+v, writes=%d", chapter, err, progress, tx.writeCalls)
				}
			} else if err != nil || chapter == nil || *chapter.ChapterIndex != test.want || chapter.NormalizedTitle != "n:108" || strategy != "exact" || confidence != 1 {
				t.Fatalf("got chapter=%+v strategy=%q confidence=%v error=%v, want chapter %d and n:108", chapter, strategy, confidence, err, test.want)
			}
			if (tx.windows == 1) != test.window || (test.window && tx.exact != 0) {
				t.Fatalf("window queries=%d, legacy exact queries=%d", tx.windows, tx.exact)
			}
		})
	}
}

func TestRelocationKeepsNormalFallbacks(t *testing.T) {
	for _, tc := range []struct {
		strategy string
		target   legacyMatchChapter
	}{
		{"fuzzy", legacyMatchChapter{11, "第九章", "fuzzy fixture"}},
		{"ratio", legacyMatchChapter{10, "第九章", "n:9"}},
	} {
		t.Run(tc.strategy, func(t *testing.T) {
			tx := newLegacyMatchTx(t, "第八章", "n:8", "第八章", "n:8", []legacyMatchChapter{tc.target})
			book := &repository.Book{ID: tx.book, ActiveSourceID: &tx.active, TotalChapters: 40}
			ch, strategy, _, _, err := relocateChapter(context.Background(), tx, tx.user, book, tx.target, &tx.progress)
			if err != nil || ch == nil || *ch.ChapterIndex != tc.target.index || strategy != tc.strategy || tx.windows != 0 {
				t.Fatalf("got chapter=%+v strategy=%q err=%v windows=%d", ch, strategy, err, tx.windows)
			}
		})
	}
}

func TestRelocationRatioMemoHits(t *testing.T) {
	tx := newLegacyMatchTx(t, "风起", "风起", "风起", "风起", nil)
	book := &repository.Book{ID: tx.book, ActiveSourceID: &tx.active, TotalChapters: 40}
	memo := newRelocationMemo()
	idx := tx.progress.ChapterIndex
	target := &repository.Chapter{ChapterIndex: &idx, Title: "归途"}
	memo.targetByIndex[idx] = target
	ch, strategy, confidence, _, err := relocateChapterWithMemo(t.Context(), tx, tx.user, book, tx.target, &tx.progress, memo)
	if err != nil || ch != target || strategy != "ratio" || confidence != 0.3 {
		t.Fatalf("cached ratio result=%+v strategy=%q confidence=%v err=%v", ch, strategy, confidence, err)
	}
	memo.targetByIndex[idx] = nil
	ch, _, _, _, err = relocateChapterWithMemo(t.Context(), tx, tx.user, book, tx.target, &tx.progress, memo)
	if ch != nil || !errors.Is(err, ErrRelocationFailed) {
		t.Fatalf("cached missing chapter=%+v err=%v", ch, err)
	}
}

func TestRelocationUsesBookmarkTitleWithoutCatalogue(t *testing.T) {
	for _, tc := range []struct {
		title, strategy string
		want            int32
	}{
		{"第十一章", "exact", 11},
		{"归途", "fuzzy", 12},
		{"  ", "ratio", 5},
	} {
		t.Run(tc.strategy, func(t *testing.T) {
			tx := newLegacyMatchTx(t, tc.title, "", "", "", []legacyMatchChapter{
				{5, "第六章", "n:6"}, {11, "第11章", "n:11"}, {12, "归途上", "fuzzy fixture"},
			})
			book := &repository.Book{ID: tx.book, TotalChapters: 80}
			ch, strategy, _, _, err := relocateChapter(t.Context(), tx, tx.user, book, tx.target, &tx.progress)
			if err != nil || ch == nil || *ch.ChapterIndex != tc.want || strategy != tc.strategy {
				t.Fatalf("chapter=%+v strategy=%q err=%v", ch, strategy, err)
			}
		})
	}
}

func TestRelocationRechecksPollutedTargetExactHit(t *testing.T) {
	// A current progress key can still hit a legacy target row for a different chapter.
	for _, tc := range []struct {
		name string
		rows []legacyMatchChapter
		want int32
	}{
		{"alternate_verified", []legacyMatchChapter{{10, "第一〇八章", "n:8"}, {11, "第八章", "n:8"}}, 11},
		{"only_polluted_target", []legacyMatchChapter{{10, "第一〇八章", "n:8"}}, -1},
		{"target_title_missing", []legacyMatchChapter{{10, "", "n:8"}}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := newLegacyMatchTx(t, "第八章", "n:8", "第八章", "n:8", tc.rows)
			book := &repository.Book{ID: tx.book, ActiveSourceID: &tx.active, TotalChapters: 40}
			ch, strategy, _, _, err := relocateChapter(context.Background(), tx, tx.user, book, tx.target, &tx.progress)
			if tc.want < 0 {
				if ch != nil || !errors.Is(err, ErrRelocationFailed) {
					t.Fatalf("chapter=%+v err=%v, want safe stop", ch, err)
				}
			} else if err != nil || ch == nil || *ch.ChapterIndex != tc.want || strategy != "exact" {
				t.Fatalf("chapter=%+v err=%v strategy=%q, want index %d", ch, err, strategy, tc.want)
			}
		})
	}
}

func TestSwitchLegacyAmbiguityDoesNotWrite(t *testing.T) {
	for _, rows := range [][]legacyMatchChapter{
		{{10, "第八章", "n:8"}},
		{{10, "第八章", "n:8"}, {11, "第108章", "n:108"}, {12, "第一〇八章", "n:8"}},
	} {
		tx := newLegacyMatchTx(t, "第一〇八章", "n:8", "第一〇八章", "n:8", rows)
		service := NewMappingService(nil)
		target := "https://fixture.invalid/book"
		result, err := service.switchInTx(context.Background(), tx, tx.user, tx.book, tx.target, &target, false)
		if !errors.Is(err, ErrRelocationFailed) || result != nil || tx.writeCalls != 0 || tx.commitCalls != 0 || tx.windows != 1 || tx.exact != 0 {
			t.Fatalf("result=%+v err=%v writes=%d commits=%d window queries=%d exact=%d", result, err, tx.writeCalls, tx.commitCalls, tx.windows, tx.exact)
		}
	}
}

func TestSwitchLegacySourceKeyDoesNotOverrideProgressTitle(t *testing.T) {
	rows := []legacyMatchChapter{{10, "第八章", "n:8"}, {11, "第108章", "n:108"}}
	service := NewMappingService(nil)
	target := "https://fixture.invalid/book"
	for _, directory := range []struct{ name, key string }{
		{"polluted_directory_key", "n:8"},
		{"current_directory_key", "n:108"},
	} {
		t.Run(directory.name, func(t *testing.T) {
			for _, mode := range []struct {
				name   string
				dryRun bool
			}{
				{"preview", true},
				{"commit", false},
			} {
				t.Run(mode.name, func(t *testing.T) {
					tx := newLegacyMatchTx(t, "第八章", "", "第一〇八章", directory.key, rows)
					result, err := service.switchInTx(t.Context(), tx, tx.user, tx.book, tx.target, &target, mode.dryRun)
					if !errors.Is(err, ErrRelocationFailed) || result != nil || tx.writeCalls != 0 || tx.commitCalls != 0 {
						t.Fatalf("result=%+v err=%v writes=%d commits=%d, want relocation failure before any write", result, err, tx.writeCalls, tx.commitCalls)
					}
					t.Logf("relocation refused before mutation: writes=%d commits=%d", tx.writeCalls, tx.commitCalls)
				})
			}
		})
	}
}
