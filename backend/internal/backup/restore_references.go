package backup

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func validateRestoreOwnership(ctx context.Context, tx pgx.Tx) error {
	var valid bool
	e := tx.QueryRow(ctx, `SELECT
 NOT EXISTS(SELECT 1 FROM books b JOIN book_sources s ON s.id=b.active_source_id WHERE s.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM chapters c JOIN books b ON b.id=c.book_id JOIN book_sources s ON s.id=c.source_id WHERE s.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM book_source_mappings m JOIN books b ON b.id=m.book_id JOIN book_sources s ON s.id=m.source_id WHERE s.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM reading_progress p JOIN books b ON b.id=p.book_id WHERE p.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM bookmarks p JOIN books b ON b.id=p.book_id WHERE p.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM chapter_source_overrides o JOIN books b ON b.id=o.book_id JOIN book_sources s ON s.id=o.source_id WHERE o.user_id<>b.user_id OR s.user_id<>b.user_id)
 AND NOT EXISTS(SELECT 1 FROM source_failures f JOIN book_sources s ON s.id=f.source_id WHERE f.user_id<>s.user_id)
 AND NOT EXISTS(SELECT 1 FROM books b LEFT JOIN book_sources s ON s.id=b.active_source_id WHERE b.book_type='local' AND (s.id IS NULL OR s.book_source_type<>3 OR s.book_source_url<>'local://'||b.user_id::text OR b.active_book_url IS DISTINCT FROM 'local:'||b.id::text))
 AND NOT EXISTS(SELECT 1 FROM chapters c JOIN books b ON b.id=c.book_id WHERE b.book_type='local' AND (c.source_id IS DISTINCT FROM b.active_source_id OR (NOT c.is_volume AND (c.chapter_index IS NULL OR c.url IS DISTINCT FROM 'local:'||b.id::text||':'||c.chapter_index::text))))
 AND NOT EXISTS(SELECT 1 FROM reading_progress p JOIN books b ON b.id=p.book_id WHERE b.book_type='local' AND NOT EXISTS(SELECT 1 FROM chapters c WHERE c.book_id=b.id AND c.source_id=b.active_source_id AND NOT c.is_volume AND c.chapter_index=p.chapter_index))
 AND NOT EXISTS(SELECT 1 FROM bookmarks p JOIN books b ON b.id=p.book_id WHERE b.book_type='local' AND NOT EXISTS(SELECT 1 FROM chapters c WHERE c.book_id=b.id AND c.source_id=b.active_source_id AND NOT c.is_volume AND c.chapter_index=p.chapter_index))`).Scan(&valid)
	if e != nil || !valid {
		return ErrObjectReferences
	}
	return nil
}
