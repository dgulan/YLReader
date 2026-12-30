package repository

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type TOCReferences struct {
	Progress  *ReadingProgress
	Bookmarks []*Bookmark
	Overrides []*ChapterSourceOverride
}
type BookmarkTOCMove struct {
	ID                 uuid.UUID
	From, To           int32
	FromOffset, Offset int32
	NewTitle           *string
}

type OverrideTOCMove struct {
	ID       uuid.UUID
	From, To int32
	Stale    bool
}

// LockForTOC keeps the selected mapping stable through directory publication.
// The book lock held by the caller also blocks new FK-referencing mappings.
func (r *MappingRepository) LockForTOC(ctx context.Context, tx pgx.Tx, user, book, source uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT id FROM book_source_mappings
		WHERE book_id=$2 AND source_id=$3
		AND EXISTS(SELECT 1 FROM books WHERE id=$2 AND user_id=$1)
		ORDER BY id FOR UPDATE`, user, book, source)
	return err
}

// LockTOCSource precedes the book lock, matching source-delete FK lock order.
func (r *ChapterRepository) LockTOCSource(ctx context.Context, tx pgx.Tx, user, source uuid.UUID, version int64) error {
	var current int64
	var enabled bool
	if err := tx.QueryRow(ctx, `SELECT version,enabled FROM book_sources WHERE user_id=$1 AND id=$2 FOR SHARE`, user, source).Scan(&current, &enabled); err != nil {
		if err == pgx.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	if !enabled || current != version {
		return ErrVersionConflict
	}
	return nil
}
func (r *ChapterRepository) LockTOCReferences(ctx context.Context, tx pgx.Tx, user, book uuid.UUID) (TOCReferences, error) {
	var out TOCReferences
	p, err := scanProgress(tx.QueryRow(ctx, `SELECT `+progressColumns+` FROM reading_progress WHERE user_id=$1 AND book_id=$2 FOR UPDATE`, user, book))
	if err != nil && err != ErrNotFound {
		return out, err
	}
	if err == nil {
		out.Progress = p
	}
	rows, err := tx.Query(ctx, `SELECT `+bookmarkColumns+` FROM bookmarks WHERE user_id=$1 AND book_id=$2 ORDER BY id FOR UPDATE`, user, book)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var b Bookmark
		if err = rows.Scan(&b.ID, &b.UserID, &b.BookID, &b.ChapterIndex, &b.CharOffset, &b.ChapterTitle, &b.Excerpt, &b.Note, &b.CreatedAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Bookmarks = append(out.Bookmarks, &b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = tx.Query(ctx, `SELECT `+overrideColumns+` FROM chapter_source_overrides WHERE user_id=$1 AND book_id=$2 ORDER BY id FOR UPDATE`, user, book)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		o, e := scanOverride(rows)
		if e != nil {
			rows.Close()
			return out, e
		}
		out.Overrides = append(out.Overrides, o)
	}
	err = rows.Err()
	rows.Close()
	return out, err
}

// The published uniqueness constraints are immediate. Reserve temporary
// indices outside both the old and final sets, including stationary rows.
type tocStaging struct {
	used map[int32]bool
	next int64
}

func (s *tocStaging) take() (int32, error) {
	for s.next <= math.MaxInt32 && s.used[int32(s.next)] {
		s.next++
	}
	if s.next > math.MaxInt32 {
		return 0, ErrInvalidArgument
	}
	index := int32(s.next)
	s.next++
	return index, nil
}

func (r *ChapterRepository) MoveTOCBookmarks(ctx context.Context, tx pgx.Tx, user, book uuid.UUID, moves []BookmarkTOCMove) error {
	staging := tocStaging{used: make(map[int32]bool)}
	for _, m := range moves {
		staging.used[m.From], staging.used[m.To] = true, true
	}
	for _, m := range moves {
		if m.From == m.To && m.FromOffset == m.Offset {
			continue
		}
		temp, err := staging.take()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE bookmarks SET chapter_index=$4 WHERE user_id=$1 AND book_id=$2 AND id=$3`, user, book, m.ID, temp); err != nil {
			return err
		}
	}
	for _, m := range moves {
		if m.From == m.To && m.FromOffset == m.Offset && m.NewTitle == nil {
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE bookmarks SET chapter_index=$4, char_offset=$5, chapter_title=COALESCE($6,chapter_title)
			WHERE user_id=$1 AND book_id=$2 AND id=$3`, user, book, m.ID, m.To, m.Offset, m.NewTitle)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("bookmark disappeared during TOC relocation")
		}
	}
	return nil
}

func (r *ChapterRepository) MoveTOCOverrides(ctx context.Context, tx pgx.Tx, user, book uuid.UUID, moves []OverrideTOCMove) error {
	staging := tocStaging{used: make(map[int32]bool)}
	for _, m := range moves {
		staging.used[m.From], staging.used[m.To] = true, true
	}
	for _, m := range moves {
		if m.From == m.To {
			continue
		}
		temp, err := staging.take()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE chapter_source_overrides SET chapter_index=$4
			WHERE user_id=$1 AND book_id=$2 AND id=$3 AND status='active'`, user, book, m.ID, temp); err != nil {
			return err
		}
	}
	for _, m := range moves {
		if m.From == m.To && !m.Stale {
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE chapter_source_overrides SET chapter_index=$4,
			status=CASE WHEN $5 THEN 'stale' ELSE status END
			WHERE user_id=$1 AND book_id=$2 AND id=$3 AND status='active'`, user, book, m.ID, m.To, m.Stale)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("override disappeared during TOC relocation")
		}
	}
	return nil
}
