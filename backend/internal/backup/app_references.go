package backup

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// validateAppRestoreReferences supplements the foreign keys and the shared
// owner/local-object checks. It does not fetch or resolve source URLs. Unbound
// online books (both active source and URL NULL) remain valid, as do volume
// markers and stale overrides; their actual lifecycle is managed by the app.
func validateAppRestoreReferences(ctx context.Context, tx pgx.Tx) error {
	var valid bool
	err := tx.QueryRow(ctx, `SELECT
 NOT EXISTS (
   SELECT 1 FROM public.books b JOIN public.book_sources s ON s.id=b.active_source_id
   WHERE b.book_type='online' AND s.book_source_type=3
 )
 AND NOT EXISTS (
   SELECT 1 FROM public.book_source_mappings m
   JOIN public.books b ON b.id=m.book_id JOIN public.book_sources s ON s.id=m.source_id
   WHERE (b.book_type='online' AND s.book_source_type=3)
      OR (b.book_type='local' AND
          (m.source_id IS DISTINCT FROM b.active_source_id OR m.book_url IS DISTINCT FROM 'local:'||b.id::text))
 )
 AND NOT EXISTS (
   SELECT 1 FROM public.chapters c
   JOIN public.books b ON b.id=c.book_id JOIN public.book_sources s ON s.id=c.source_id
   WHERE b.book_type='online' AND s.book_source_type=3
 )
 AND NOT EXISTS (
   SELECT 1 FROM public.chapter_source_overrides o
   JOIN public.books b ON b.id=o.book_id JOIN public.book_sources s ON s.id=o.source_id
   WHERE b.book_type='local' OR s.book_source_type=3
 )`).Scan(&valid)
	if err != nil || !valid {
		return ErrObjectReferences
	}
	rows, err := tx.Query(ctx, `
 SELECT active_book_url FROM public.books WHERE book_type='online' AND active_source_id IS NOT NULL
 UNION ALL SELECT m.book_url FROM public.book_source_mappings m JOIN public.books b ON b.id=m.book_id WHERE b.book_type='online'
 UNION ALL SELECT c.url FROM public.chapters c JOIN public.books b ON b.id=c.book_id WHERE b.book_type='online' AND NOT c.is_volume
 UNION ALL SELECT chapter_url FROM public.chapter_source_overrides`)
	if err != nil {
		return ErrObjectReferences
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil || !appRestoreOnlineURL(raw) {
			return ErrObjectReferences
		}
	}
	if rows.Err() != nil {
		return ErrObjectReferences
	}
	return nil
}

func appRestoreOnlineURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return false
	}
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return false
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return false
	}
	return true
}

// validateNoPendingStorageCleanups rejects a backup while any deleted local book
// still has an unfinished storage cleanup job, surfacing a clear diagnostic
// ahead of the strict library inventory check. Exhausted cleanup rows that were
// atomically superseded by a recorded successor are excluded once the successor
// exists (the successor itself continues to block backup until it succeeds).
func validateNoPendingStorageCleanups(ctx context.Context, tx pgx.Tx) error {
	var pending int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.jobs
		WHERE type = 'full_cache'
		  AND COALESCE(payload->>'op', '') = 'cleanup_local_book'
		  AND status <> 'succeeded'
		  AND NOT (
		      status = 'failed'
		      AND error_code = 'attempts_exhausted_superseded'
		      AND EXISTS (
		          SELECT 1 FROM public.jobs succ
		          WHERE succ.id::text = jobs.result->>'superseded_by'
		            AND succ.type = 'full_cache'
		            AND COALESCE(succ.payload->>'op', '') = 'cleanup_local_book'
		      )
		  )`).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return ErrPendingStorageCleanup
	}
	return nil
}
