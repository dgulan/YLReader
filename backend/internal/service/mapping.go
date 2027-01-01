package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
)

// SwitchSourceResult reports the selected target chapter and relocation confidence.
type SwitchSourceResult struct {
	BookID        uuid.UUID
	SourceID      uuid.UUID
	Strategy      string
	Confidence    float64
	ChapterIndex  int32
	ChapterRatio  float64
	CharOffset    int32
	ChapterTitle  string
	TotalChapters int
	DryRun        bool
}

// MappingService 编排整本换源（含单章覆盖的级联清空）。
type MappingService struct {
	pool      *pgxpool.Pool
	books     *repository.BookRepository
	mappings  *repository.MappingRepository
	sources   *repository.SourceRepository
	overrides *repository.OverrideRepository
	progress  *repository.ProgressRepository
}

// NewMappingService 构造换源服务。
func NewMappingService(pool *pgxpool.Pool) *MappingService {
	return &MappingService{
		pool:      pool,
		books:     repository.NewBookRepository(),
		mappings:  repository.NewMappingRepository(),
		sources:   repository.NewSourceRepository(),
		overrides: repository.NewOverrideRepository(),
		progress:  repository.NewProgressRepository(),
	}
}

// ProgressConflictError signals that the book's reading progress version changed
// between preview and commit under the book row lock.
type ProgressConflictError struct {
	Current *repository.ReadingProgress
}

func (e *ProgressConflictError) Error() string { return "reading progress version conflict" }
func (e *ProgressConflictError) Unwrap() error { return repository.ErrVersionConflict }

// Switch 在单个事务内完成换源：
//  1. 校验书籍归属与目标源（属于当前用户且 enabled）；
//  2. 解析 targetBookURL（显式优先，否则继承该书在该源的历史 mapping URL；都没有 → 400）；
//  3. 在目标目录按精确/模糊/整书比例定位；
//  4. 若调用方传入 expectedProgressVersion，则在书籍行锁内比对当前进度版本，不符返回 ProgressConflictError；
//  5. 原子更新活跃源、进度与元数据，清空单章覆盖；
//  6. dry_run 回滚，否则提交；
//  7. 返回真实策略、置信度与目标位置，不在事务内发起网络抓取。
func (s *MappingService) Switch(ctx context.Context, userID, bookID, sourceID uuid.UUID, bookURL *string, dryRun bool, expectedProgressVersion ...int64) (*SwitchSourceResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return s.switchInTx(ctx, tx, userID, bookID, sourceID, bookURL, dryRun, expectedProgressVersion...)
}

func (s *MappingService) switchInTx(ctx context.Context, tx pgx.Tx, userID, bookID, sourceID uuid.UUID, bookURL *string, dryRun bool, expectedProgressVersion ...int64) (*SwitchSourceResult, error) {
	// Source before book: serialize with disable/delete and TOC publication.
	src, srcErr := s.sources.GetForShare(ctx, tx, userID, sourceID)
	if srcErr != nil && !errors.Is(srcErr, repository.ErrNotFound) {
		return nil, srcErr
	}
	if err := s.books.Lock(ctx, tx, userID, bookID); err != nil {
		return nil, err
	}
	book, err := s.books.Get(ctx, tx, userID, bookID)
	if err != nil {
		return nil, err
	}
	// 本地书没有在线源，不允许整本换源。
	if book.BookType == repository.BookTypeLocal {
		return nil, fmt.Errorf("%w: local books cannot be switched", repository.ErrInvalidArgument)
	}
	if srcErr != nil {
		return nil, fmt.Errorf("%w: target source not found", repository.ErrInvalidArgument)
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: target source disabled", repository.ErrInvalidArgument)
	}
	if src.BookSourceType == 3 {
		return nil, fmt.Errorf("%w: local source cannot be used for online books", repository.ErrInvalidArgument)
	}

	target := ""
	if bookURL != nil && strings.TrimSpace(*bookURL) != "" {
		target = strings.TrimSpace(*bookURL)
		if verr := ValidateSourceURL(target); verr != nil {
			return nil, verr
		}

	} else {
		m, merr := s.mappings.GetBySourceID(ctx, tx, userID, bookID, sourceID)
		if merr != nil {
			if errors.Is(merr, repository.ErrNotFound) {
				return nil, fmt.Errorf("%w: target source has no existing book_url, book_url is required", repository.ErrInvalidArgument)
			}
			return nil, merr
		}
		if strings.TrimSpace(m.BookURL) == "" {
			return nil, fmt.Errorf("%w: target source has no existing book_url, book_url is required", repository.ErrInvalidArgument)
		}
		target = m.BookURL
	}

	// Both explicit and inherited URLs must prove catalogue ownership.
	readable, err := repository.NewChapterRepository().HasReadable(ctx, tx, userID, bookID, sourceID)
	if err != nil {
		return nil, err
	}
	if readable {
		var count int
		var matched, synced bool
		err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(bool_or(m.book_url=$4),false), COALESCE(bool_or(m.book_url=$4 AND m.last_synced_at IS NOT NULL),false)
				FROM book_source_mappings m JOIN books b ON b.id=m.book_id
				WHERE b.user_id=$1 AND m.book_id=$2 AND m.source_id=$3`, userID, bookID, sourceID, target).Scan(&count, &matched, &synced)
		if err != nil {
			return nil, err
		}
		active := book.ActiveSourceID != nil && *book.ActiveSourceID == sourceID
		sameActive := active && book.ActiveBookURL != nil && *book.ActiveBookURL == target
		if count > 1 || (count == 1 && !matched) || (active && !sameActive) || (count == 0 && !sameActive) || (!sameActive && !synced) {
			return nil, fmt.Errorf("%w: target book URL does not identify the cached catalogue; fetch target catalogue first", ErrRelocationFailed)
		}
	}

	prog, err := s.progress.Get(ctx, tx, userID, bookID)
	if err != nil {
		return nil, err
	}
	if len(expectedProgressVersion) > 0 && prog.Version != expectedProgressVersion[0] {
		return nil, &ProgressConflictError{Current: prog}
	}
	memo := newRelocationMemo()
	ch, strategy, confidence, total, err := relocateChapterWithMemo(ctx, tx, userID, book, sourceID, prog, memo)
	if err != nil {
		return nil, err
	}
	// TOC word_count may be estimated; only the displayed body is authoritative.
	offset := int32(0)
	res := &SwitchSourceResult{BookID: bookID, SourceID: sourceID, Strategy: strategy, Confidence: confidence, ChapterIndex: *ch.ChapterIndex, ChapterRatio: prog.ChapterRatio, CharOffset: offset, ChapterTitle: ch.Title, TotalChapters: total, DryRun: dryRun}
	if book.ActiveSourceID == nil || *book.ActiveSourceID != sourceID {
		if dryRun {
			if _, err := s.planBookmarkRelocations(ctx, tx, userID, book, sourceID, false, memo); err != nil {
				return nil, err
			}
		} else {
			if err := s.relocateBookmarks(ctx, tx, userID, book, sourceID, memo); err != nil {
				return nil, err
			}
		}
	}
	if !dryRun {
		if err := s.books.UpdateActiveSource(ctx, tx, userID, bookID, sourceID, target); err != nil {
			return nil, err
		}
		if err := s.overrides.DeleteBookOverrides(ctx, tx, userID, bookID); err != nil {
			return nil, err
		}
		exists, err := s.progress.Exists(ctx, tx, userID, bookID)
		if err != nil {
			return nil, err
		}
		expected := prog.Version
		prog.ChapterIndex = *ch.ChapterIndex
		prog.ChapterTitle = ch.Title
		prog.NormalizedTitle = ch.NormalizedTitle
		prog.CharOffset = offset
		prog.ProgressPercent = (float64(prog.ChapterIndex) + prog.ChapterRatio) / float64(total) * 100
		if exists {
			err = s.progress.Update(ctx, tx, prog, expected)
		} else {
			prog.ClientUpdatedAt = time.Now().UTC()
			err = s.progress.InsertInitial(ctx, tx, prog)
		}
		if err != nil {
			return nil, err
		}
		if book.ActiveSourceID == nil || *book.ActiveSourceID != sourceID {
			// Cross-source switch changes the directory behind the book summary.
			// Use the last readable row from the new source, never the old date.
			_, err = tx.Exec(ctx, `UPDATE books SET total_chapters=$3,
				(latest_chapter_title, latest_chapter_at) = (
					SELECT title, published_at FROM chapters
					WHERE book_id=$2 AND source_id=$4 AND chapter_index IS NOT NULL
					ORDER BY chapter_index DESC LIMIT 1
				)
				WHERE user_id=$1 AND id=$2`, userID, bookID, total, sourceID)
		} else {
			_, err = tx.Exec(ctx, `UPDATE books SET total_chapters=$3 WHERE user_id=$1 AND id=$2`, userID, bookID, total)
		}
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2 AND book_url=$3`, bookID, sourceID, target); err != nil {
			return nil, err
		}
	}

	if dryRun {
		return res, nil // deferred rollback
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

// planBookmarkRelocations computes every bookmark destination and rejects any
// (chapter_index, char_offset) collision so source switching never silently
// drops bookmarks or notes.
func (s *MappingService) planBookmarkRelocations(ctx context.Context, tx pgx.Tx, uid uuid.UUID, book *repository.Book, source uuid.UUID, lock bool, memo *relocationMemo) ([]*repository.Bookmark, error) {
	if lock {
		if _, err := tx.Exec(ctx, `SELECT id FROM bookmarks WHERE user_id=$1 AND book_id=$2 FOR UPDATE`, uid, book.ID); err != nil {
			return nil, err
		}
	}
	marks, err := repository.NewBookmarkRepository().ListByBook(ctx, tx, uid, book.ID)
	if err != nil || len(marks) == 0 {
		return nil, err
	}
	if memo == nil {
		memo = newRelocationMemo()
	}
	if book.ActiveSourceID != nil {
		seenIdx := make(map[int32]struct{}, len(marks))
		indices := make([]int32, 0, len(marks))
		for _, m := range marks {
			if _, ok := seenIdx[m.ChapterIndex]; !ok {
				seenIdx[m.ChapterIndex] = struct{}{}
				indices = append(indices, m.ChapterIndex)
			}
		}
		if err := memo.preloadOld(ctx, tx, repository.NewChapterRepository(), uid, book.ID, *book.ActiveSourceID, indices); err != nil {
			return nil, err
		}
	}
	type key struct{ index, offset int32 }
	type srcKey struct {
		index int32
		title string
	}
	seen := map[key]bool{}
	resolved := make(map[srcKey]*repository.Chapter, len(marks))
	keep := make([]*repository.Bookmark, 0, len(marks))
	for _, m := range marks {
		sk := srcKey{index: m.ChapterIndex, title: m.ChapterTitle}
		ch, ok := resolved[sk]
		if !ok {
			p := &repository.ReadingProgress{ChapterIndex: m.ChapterIndex, ChapterTitle: m.ChapterTitle}
			ch, _, _, _, err = relocateChapterWithMemo(ctx, tx, uid, book, source, p, memo)
			if err != nil {
				return nil, err
			}
			resolved[sk] = ch
		}
		k := key{*ch.ChapterIndex, m.CharOffset}
		if seen[k] {
			return nil, fmt.Errorf("%w: bookmark relocation collision at chapter %d offset %d", ErrRelocationFailed, k.index, k.offset)
		}
		seen[k] = true
		m.ChapterIndex, m.ChapterTitle = k.index, ch.Title
		keep = append(keep, m)
	}
	return keep, nil
}

// relocateBookmarks computes every destination before writing, preserving IDs,
// offsets, notes and creation times. The book lock serializes creates; lock
// existing bookmark rows too, so concurrent deletes cannot be resurrected.
func (s *MappingService) relocateBookmarks(ctx context.Context, tx pgx.Tx, uid uuid.UUID, book *repository.Book, source uuid.UUID, memo *relocationMemo) error {
	keep, err := s.planBookmarkRelocations(ctx, tx, uid, book, source, true, memo)
	if err != nil || len(keep) == 0 {
		return err
	}
	// Remove original key positions before reinserting retained rows to avoid
	// transient uniqueness conflicts when two bookmarks exchange chapter keys.
	if _, err = tx.Exec(ctx, `DELETE FROM bookmarks WHERE user_id=$1 AND book_id=$2`, uid, book.ID); err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(keep))
	userIDs := make([]uuid.UUID, len(keep))
	bookIDs := make([]uuid.UUID, len(keep))
	chapterIndices := make([]int32, len(keep))
	charOffsets := make([]int32, len(keep))
	chapterTitles := make([]string, len(keep))
	excerpts := make([]*string, len(keep))
	notes := make([]*string, len(keep))
	createdAts := make([]time.Time, len(keep))
	for i, m := range keep {
		ids[i] = m.ID
		userIDs[i] = m.UserID
		bookIDs[i] = m.BookID
		chapterIndices[i] = m.ChapterIndex
		charOffsets[i] = m.CharOffset
		chapterTitles[i] = m.ChapterTitle
		excerpts[i] = m.Excerpt
		notes[i] = m.Note
		createdAts[i] = m.CreatedAt
	}
	_, err = tx.Exec(ctx, `INSERT INTO bookmarks(id,user_id,book_id,chapter_index,char_offset,chapter_title,excerpt,note,created_at)
		SELECT * FROM unnest($1::uuid[],$2::uuid[],$3::uuid[],$4::int4[],$5::int4[],$6::text[],$7::text[],$8::text[],$9::timestamptz[])`,
		ids, userIDs, bookIDs, chapterIndices, charOffsets, chapterTitles, excerpts, notes, createdAts)
	return err
}

// List 返回某本书的全部多源绑定（按 created_at 升序；无绑定返回空切片）。
func (s *MappingService) List(ctx context.Context, userID, bookID uuid.UUID) ([]*repository.BookSourceMapping, error) {
	return s.mappings.ListByBook(ctx, s.pool, userID, bookID)
}

// Add 新增一条备用源绑定（pending）。源不存在/禁用/非本人 → ErrUnprocessable(422)；
// 相同 (book, source, url) 重复，或待换源书（含锁前仍处于恢复态的书）同源已有其他书址 → ErrDuplicate(409)。
func (s *MappingService) Add(ctx context.Context, userID, bookID, sourceID uuid.UUID, bookURL string, tocURL *string) (*repository.BookSourceMapping, error) {
	// Capture pre-lock recovery state so a concurrent Switch commit cannot let a
	// queued alternate-URL add slip past the needs_source single-URL guard.
	wasNeedsSource := false
	if preBook, preErr := s.books.Get(ctx, s.pool, userID, bookID); preErr == nil &&
		preBook.BookType == repository.BookTypeOnline && preBook.ActiveSourceID == nil {
		wasNeedsSource = true
	}

	var created *repository.BookSourceMapping
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Source before book: match Switch lock ordering to avoid deadlocks.
		src, srcErr := s.sources.GetForShare(ctx, tx, userID, sourceID)
		if srcErr != nil && !errors.Is(srcErr, repository.ErrNotFound) {
			return srcErr
		}
		if err := s.books.Lock(ctx, tx, userID, bookID); err != nil {
			return err
		}
		book, err := s.books.Get(ctx, tx, userID, bookID)
		if err != nil {
			return err
		}
		if book.BookType == repository.BookTypeLocal {
			return fmt.Errorf("%w: local books cannot use alternate source mappings", repository.ErrInvalidArgument)
		}
		if srcErr != nil {
			return fmt.Errorf("%w: source not found", ErrUnprocessable)
		}
		if !src.Enabled {
			return fmt.Errorf("%w: source disabled", ErrUnprocessable)
		}
		if src.BookSourceType == 3 {
			return fmt.Errorf("%w: local source cannot be used for online books", ErrUnprocessable)
		}
		u := strings.TrimSpace(bookURL)
		if verr := ValidateSourceURL(u); verr != nil {
			return verr
		}
		var cleanTOC *string
		if tocURL != nil {
			target := strings.TrimSpace(*tocURL)
			if err := ValidateSourceURL(target); err != nil {
				return err
			}
			cleanTOC = &target
		}
		if book.ActiveSourceID == nil || wasNeedsSource {
			count, matched, cerr := s.mappings.CountBySource(ctx, tx, userID, bookID, sourceID, u)
			if cerr != nil {
				return cerr
			}
			if count > 1 || (count == 1 && !matched) {
				return fmt.Errorf("%w: target source already has a different bound book URL", repository.ErrDuplicate)
			}
		}

		srcName, authorName := book.Name, book.Author
		m := &repository.BookSourceMapping{
			BookID:     bookID,
			SourceID:   sourceID,
			BookURL:    u,
			TOCURL:     cleanTOC,
			Name:       &srcName,
			Author:     &authorName,
			SyncStatus: repository.MappingStatusPending,
		}
		if err := s.mappings.Insert(ctx, tx, userID, m); err != nil {
			return err
		}
		// The reader uses this newly created mapping before reloading the list.
		m.SourceName = &src.BookSourceName
		m.SourceURL = &src.BookSourceURL
		created = m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Delete 删除一条备用源绑定；删除当前活跃源绑定 → ErrMappingActive(409)。
func (s *MappingService) Delete(ctx context.Context, userID, bookID, mappingID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.books.Lock(ctx, tx, userID, bookID); err != nil {
			return err
		}
		book, err := s.books.Get(ctx, tx, userID, bookID)
		if err != nil {
			return err
		}
		m, err := s.mappings.GetByID(ctx, tx, userID, bookID, mappingID)
		if err != nil {
			return err
		}
		if book.ActiveSourceID != nil && m.SourceID == *book.ActiveSourceID {
			return fmt.Errorf("%w: cannot delete active source mapping", ErrMappingActive)
		}
		if err := s.mappings.DeleteByID(ctx, tx, userID, bookID, mappingID); err != nil {
			return err
		}
		return s.mappings.DeleteUnownedCatalogue(ctx, tx, userID, bookID, m.SourceID, m.LastSyncedAt != nil)
	})
}
