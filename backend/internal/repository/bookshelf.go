package repository

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BookshelfRepository 负责 v_bookshelf 视图的查询。
type BookshelfRepository struct{}

// NewBookshelfRepository 构造书架仓库。
func NewBookshelfRepository() *BookshelfRepository { return &BookshelfRepository{} }

// The published view omits latest_chapter_at. Filter and page the books first
// so only selected rows need the view's progress, source and override lookups.
func bookshelfWithLatest(selection string) string {
	return `SELECT v.id, v.user_id, v.name, v.author, v.book_type, v.status, v.cover_url, v.total_chapters,
		v.latest_chapter_title, b.latest_chapter_at, v.last_read_at, v.active_source_id, v.active_book_url,
		v.version, v.created_at, v.updated_at, v.needs_source, v.override_count, v.active_source_name,
		v.progress_chapter_index, v.progress_chapter_title, v.progress_ratio::float8,
		v.progress_percent::float8, v.progress_updated_at, v.progress_char_offset, v.progress_version
	FROM v_bookshelf v
	JOIN (SELECT id, user_id, latest_chapter_at FROM books WHERE ` + selection + `) b
		ON b.id = v.id AND b.user_id = v.user_id`
}

func scanBookshelf(row pgx.Row) (*BookshelfEntry, error) {
	var e BookshelfEntry
	if err := row.Scan(bookshelfScanTargets(&e)...); err != nil {
		return nil, err
	}
	return &e, nil
}

func bookshelfScanTargets(e *BookshelfEntry) []any {
	return []any{
		&e.ID, &e.UserID, &e.Name, &e.Author, &e.BookType, &e.Status, &e.CoverURL, &e.TotalChapters,
		&e.LatestChapterTitle, &e.LatestChapterAt, &e.LastReadAt, &e.ActiveSourceID, &e.ActiveBookURL, &e.Version, &e.CreatedAt, &e.UpdatedAt,
		&e.NeedsSource, &e.OverrideCount, &e.ActiveSourceName,
		&e.ProgressChapterIndex, &e.ProgressChapterTitle, &e.ProgressRatio,
		&e.ProgressPercent, &e.ProgressUpdatedAt, &e.ProgressCharOffset, &e.ProgressVersion,
	}
}

// BookshelfFilter 是 v_bookshelf 列表过滤条件。
// NeedsSource 三态：nil=不过滤；true=仅缺失活跃源；false=仅有活跃源。
type BookshelfFilter struct {
	Query       string
	Status      string
	NeedsSource *bool
	Limit       int
	Offset      int
}

// bookshelfLikeLiteral keeps user-entered titles and authors literal in ILIKE.
var bookshelfLikeLiteral = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")

// where 生成 v_bookshelf 的过滤条件与参数（参数从 $2 起，$1 固定为 userID）。
func (f BookshelfFilter) where() (string, []any) {
	conds := []string{`user_id = $1`}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args)+1)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + bookshelfLikeLiteral.Replace(q) + "%"
		conds = append(conds, `(name ILIKE `+arg(like)+` OR author ILIKE `+arg(like)+`)`)
	}
	if s := strings.TrimSpace(f.Status); s != "" {
		conds = append(conds, `status = `+arg(s))
	}
	if f.NeedsSource != nil {
		if *f.NeedsSource {
			conds = append(conds, `(book_type = 'online' AND active_source_id IS NULL)`)
		} else {
			// 严禁把 false 当作「不过滤」：false 表示只看有活跃源的书。
			conds = append(conds, `(book_type <> 'online' OR active_source_id IS NOT NULL)`)
		}
	}
	return strings.Join(conds, " AND "), args
}

// ListPage 按过滤条件分页查询书架，并返回同条件的总数。
func (r *BookshelfRepository) ListPage(ctx context.Context, q Querier, userID uuid.UUID, f BookshelfFilter) ([]*BookshelfEntry, int, error) {
	where, args := f.where()
	all := append([]any{userID}, args...)
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	pageArgs := append(all, limit, offset)
	page := bookshelfWithLatest(where + `
		ORDER BY last_read_at DESC NULLS LAST, created_at DESC, id DESC
		LIMIT $` + strconv.Itoa(len(args)+2) + ` OFFSET $` + strconv.Itoa(len(args)+3))
	// Both reads share one statement snapshot. Keep the total available even
	// when the requested page is empty.
	rows, err := q.Query(ctx, `SELECT counted.total, page.*
		FROM (SELECT count(*) AS total FROM v_bookshelf WHERE `+where+`) counted
		LEFT JOIN (`+page+`) page ON true
		ORDER BY page.last_read_at DESC NULLS LAST, page.created_at DESC, page.id DESC`, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var total int
	out := make([]*BookshelfEntry, 0, limit)
	for rows.Next() {
		var entry BookshelfEntry
		targets := append([]any{&total}, bookshelfScanTargets(&entry)...)
		hasEntry := rows.RawValues()[1] != nil // page.id is non-null for a real row.
		if !hasEntry {
			clear(targets[1:])
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, 0, err
		}
		if hasEntry {
			out = append(out, &entry)
		}
	}
	return out, total, rows.Err()
}

// List 返回某用户的书架列表（含 override_count / needs_source / 进度摘要）。
func (r *BookshelfRepository) List(ctx context.Context, q Querier, userID uuid.UUID) ([]*BookshelfEntry, error) {
	// OFFSET 0 keeps PostgreSQL from flattening this subquery and repeatedly
	// scanning the entire user's shelf for each ID when statistics are stale.
	query := bookshelfWithLatest(`user_id = $1 OFFSET 0`)
	rows, err := q.Query(ctx, query+`
		ORDER BY v.last_read_at DESC NULLS LAST, v.created_at DESC, v.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*BookshelfEntry, 0, 32)
	for rows.Next() {
		e, err := scanBookshelf(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
