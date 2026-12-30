package repository

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ChapterRepository 负责 chapters 目录的读写。chapters 没有 user_id 列，
// 所有读写都通过 JOIN books ON books.id = chapters.book_id AND books.user_id = $1
// 或先做 ensureBookOwned 守护，实施租户隔离。
type ChapterRepository struct{}

// NewChapterRepository 构造目录仓库。
func NewChapterRepository() *ChapterRepository { return &ChapterRepository{} }

const chapterColumns = `c.id, c.book_id, c.source_id, c.chapter_index, c.sort_order, c.title, c.normalized_title,
	c.url, c.url_hash, c.is_volume, c.is_vip, c.word_count, c.published_at, c.created_at, c.updated_at`

func scanChapter(row pgx.Row) (*Chapter, error) {
	var c Chapter
	err := row.Scan(chapterScanTargets(&c)...)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func chapterScanTargets(c *Chapter) []any {
	return []any{
		&c.ID, &c.BookID, &c.SourceID, &c.ChapterIndex, &c.SortOrder, &c.Title, &c.NormalizedTitle,
		&c.URL, &c.URLHash, &c.IsVolume, &c.IsVIP, &c.WordCount, &c.PublishedAt, &c.CreatedAt, &c.UpdatedAt,
	}
}

// ReplaceTOC 在同一事务内先删后批量插入目录（每片 500 行），返回可读章节数
// （chapter_index IS NOT NULL 的行数）。本方法不触碰 chapter_source_overrides。
// 写操作前先用 ensureBookOwned 校验书籍归属，防止跨租户写入。
func (r *ChapterRepository) ReplaceTOC(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, chapters []Chapter) (int, error) {
	if err := ensureBookOwned(ctx, q, userID, bookID); err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `DELETE FROM chapters WHERE book_id = $1 AND source_id = $2`, bookID, sourceID); err != nil {
		return 0, err
	}

	ordered := make([]Chapter, len(chapters))
	copy(ordered, chapters)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].SortOrder < ordered[j].SortOrder })
	// Each plain INSERT either writes its entire batch or returns an error.
	// Count readable rows during preparation; the final result needs no rescan.
	total := 0
	for i := range ordered {
		ordered[i].BookID = bookID
		ordered[i].SourceID = sourceID
		if ordered[i].ChapterIndex != nil {
			total++
		}
	}

	const batchSize = 500
	for i := 0; i < len(ordered); i += batchSize {
		end := i + batchSize
		if end > len(ordered) {
			end = len(ordered)
		}
		if err := r.insertBatch(ctx, q, ordered[i:end]); err != nil {
			return 0, err
		}
	}

	return total, nil
}

func (r *ChapterRepository) insertBatch(ctx context.Context, q Querier, rows []Chapter) error {
	const cols = 12
	sql := make([]byte, 0, 256+len(rows)*64)
	sql = append(sql, `INSERT INTO chapters (book_id, source_id, chapter_index, sort_order, title, normalized_title, url, url_hash, is_volume, is_vip, word_count, published_at) VALUES `...)
	args := make([]any, 0, len(rows)*cols)
	for i, c := range rows {
		if i > 0 {
			sql = append(sql, ',')
		}
		base := i * cols
		sql = append(sql, '(')
		for j := 0; j < cols; j++ {
			if j > 0 {
				sql = append(sql, ',')
			}
			sql = append(sql, '$')
			sql = appendUint(sql, uint(base+j+1))
		}
		sql = append(sql, ')')
		args = append(args,
			c.BookID, c.SourceID, c.ChapterIndex, c.SortOrder, c.Title, c.NormalizedTitle,
			c.URL, c.URLHash, c.IsVolume, c.IsVIP, c.WordCount, c.PublishedAt,
		)
	}
	_, err := q.Exec(ctx, string(sql), args...)
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}

func appendUint(dst []byte, v uint) []byte {
	if v == 0 {
		return append(dst, '0')
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return append(dst, buf[i:]...)
}

// GetTOC 读取某用户某本书在某源下的完整目录（按 sort_order 升序）。
func (r *ChapterRepository) GetTOC(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) ([]*Chapter, error) {
	rows, err := q.Query(ctx, `SELECT `+chapterColumns+`
		FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3
		ORDER BY c.sort_order`, userID, bookID, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Chapter, 0, 256)
	for rows.Next() {
		c, err := scanChapter(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetByIndex 读取某用户某源下指定 chapter_index 的章节。
func (r *ChapterRepository) GetByIndex(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, chapterIndex int32) (*Chapter, error) {
	return scanChapter(q.QueryRow(ctx, `SELECT `+chapterColumns+`
		FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index = $4`,
		userID, bookID, sourceID, chapterIndex))
}

// GetByIndices 批量按 chapter_index 加载可读章节，避免换源重定位等场景对同源目录逐条 N+1 查询。
func (r *ChapterRepository) GetByIndices(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, indices []int32) (map[int32]*Chapter, error) {
	out := make(map[int32]*Chapter, len(indices))
	if len(indices) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT `+chapterColumns+`
		FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index = ANY($4::int4[])`,
		userID, bookID, sourceID, indices)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		ch, err := scanChapter(rows)
		if err != nil {
			return nil, err
		}
		if ch.ChapterIndex != nil {
			out[*ch.ChapterIndex] = ch
		}
	}
	return out, rows.Err()
}

// CountReadable 返回某用户某源下可读章节数。
func (r *ChapterRepository) CountReadable(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index IS NOT NULL`,
		userID, bookID, sourceID).Scan(&n)
	return n, err
}

// HasReadable stops at the first readable row when the caller needs no count.
func (r *ChapterRepository) HasReadable(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM chapters c
  JOIN books b ON b.id = c.book_id AND b.user_id = $1
  WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index IS NOT NULL)`,
		userID, bookID, sourceID).Scan(&exists)
	return exists, err
}

// TOCChapter 是目录行 + 单章覆盖关联（override 通过 chapter_index 关联）。
type TOCChapter struct {
	Chapter
	IsOverridden          bool
	OverrideStatus        *string
	OverrideSourceID      *uuid.UUID
	OverrideSourceName    *string
	OverrideSourceVersion *int64
	OverrideURL           *string
	OverrideID            *uuid.UUID
	OverrideUpdatedAt     *time.Time
}

// ListWithOverrides 读取某源完整目录（按 sort_order 升序）并 LEFT JOIN
// chapter_source_overrides 与 book_sources，供 ChapterList 组装覆盖字段。
// 仅活跃源目录按 (book_id, chapter_index) 关联覆盖；卷名行 chapter_index 为 NULL 不参与关联。
func (r *ChapterRepository) ListWithOverrides(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) ([]*TOCChapter, error) {
	items, _, err := r.ListWithOverridesAndRefreshTime(ctx, q, userID, bookID, sourceID)
	return items, err
}

// ListWithOverridesAndRefreshTime keeps the directory and its freshness marker
// in one read snapshot. Match GetBySourceID's active-first mapping precedence.
func (r *ChapterRepository) ListWithOverridesAndRefreshTime(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) ([]*TOCChapter, *time.Time, error) {
	rows, err := q.Query(ctx, `SELECT stamp.last_synced_at, toc.*
		FROM (SELECT (
			SELECT m.last_synced_at FROM book_source_mappings m
			JOIN books b ON b.id = m.book_id AND b.user_id = $1
			WHERE m.book_id = $2 AND m.source_id = $3
			ORDER BY `+mappingCatalogueOrder+`
			LIMIT 1
		) AS last_synced_at) stamp
		LEFT JOIN LATERAL (
		SELECT `+chapterColumns+`,
			COALESCE(o.status = 'active', false) AS is_overridden,
			o.status,
			o.source_id,
			o.chapter_url,
			s.book_source_name, s.version, o.id AS override_id, o.updated_at AS override_updated_at
		FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		LEFT JOIN chapter_source_overrides o
			ON o.book_id = c.book_id AND o.chapter_index = c.chapter_index AND o.user_id = $1
			AND c.source_id = b.active_source_id
		LEFT JOIN book_sources s ON s.id = o.source_id AND s.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3
		  AND (b.active_source_id = $3 OR b.book_type = 'local' OR (
			stamp.last_synced_at IS NOT NULL AND
			(SELECT count(*) FROM book_source_mappings m WHERE m.book_id=$2 AND m.source_id=$3 AND m.last_synced_at IS NOT NULL)=1
		  ))
		) toc ON TRUE
		ORDER BY toc.sort_order`, userID, bookID, sourceID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := make([]*TOCChapter, 0, 256)
	var refreshedAt *time.Time
	for rows.Next() {
		var row TOCChapter
		targets := append([]any{&refreshedAt}, chapterScanTargets(&row.Chapter)...)
		targets = append(targets, &row.IsOverridden, &row.OverrideStatus,
			&row.OverrideSourceID, &row.OverrideURL, &row.OverrideSourceName, &row.OverrideSourceVersion, &row.OverrideID, &row.OverrideUpdatedAt)
		// A TOC with no rows still carries the possibly null mapping timestamp.
		hasChapter := rows.RawValues()[1] != nil
		if !hasChapter {
			clear(targets[1:])
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, nil, err
		}
		if hasChapter {
			out = append(out, &row)
		}
	}
	return out, refreshedAt, rows.Err()
}

// A source-only cache job may use the active catalogue or a standby
// catalogue with exactly one ownership marker. An ambiguous old catalogue
// must not be warmed. Keep this predicate inside the same snapshot as rows
// (and the last readable index), not as a separate preflight.
const catalogueOwnerScope = ` AND (b.active_source_id = c.source_id OR
	(SELECT count(*) FROM book_source_mappings owner
	 WHERE owner.book_id=c.book_id AND owner.source_id=c.source_id AND owner.last_synced_at IS NOT NULL)=1)`

// HasOwnedReadable checks cache admission; HasReadable remains the raw
// physical witness used for stricter URL-specific switch validation.
func (r *ChapterRepository) HasOwnedReadable(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1`+readableChapterScope+`)`, userID, bookID, sourceID).Scan(&exists)
	return exists, err
}

const readableChapterScope = ` FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index IS NOT NULL` + catalogueOwnerScope

const readableChapterRange = readableChapterScope + `
		  AND ($4::int IS NULL OR c.chapter_index >= $4)
		  AND ($5::int IS NULL OR c.chapter_index <= $5)`

// ListByBookSourceRange 读取可读章节（chapter_index 非空），可选 [from, to] 区间过滤。
// from/to 为 nil 时表示不限。结果按 chapter_index 升序。
func (r *ChapterRepository) ListByBookSourceRange(
	ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, from, to *int,
) ([]*Chapter, error) {
	rows, err := q.Query(ctx, `SELECT `+chapterColumns+readableChapterRange+`
		ORDER BY c.chapter_index`, userID, bookID, sourceID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Chapter, 0, 64)
	for rows.Next() {
		ch, err := scanChapter(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// ListByBookSourceRangeWithLastIndex reads the requested chapters and the
// catalogue's last readable index in one statement snapshot. The left join
// keeps the index available even when no chapter falls inside the range.
func (r *ChapterRepository) ListByBookSourceRangeWithLastIndex(
	ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, from *int, to int,
) ([]*Chapter, int32, error) {
	rows, err := q.Query(ctx, `SELECT last.index, requested.*
		FROM (SELECT COALESCE((SELECT c.chapter_index`+readableChapterScope+`
		ORDER BY c.chapter_index DESC LIMIT 1), -1) AS index) last
		LEFT JOIN (SELECT `+chapterColumns+readableChapterRange+`) requested ON true
		ORDER BY requested.chapter_index`, userID, bookID, sourceID, from, to)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var last int32
	chapters := make([]*Chapter, 0, 64)
	for rows.Next() {
		var chapter Chapter
		targets := append([]any{&last}, chapterScanTargets(&chapter)...)
		// The first chapter column is its non-null primary key.
		hasChapter := rows.RawValues()[1] != nil
		if !hasChapter {
			clear(targets[1:])
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, 0, err
		}
		if hasChapter {
			chapters = append(chapters, &chapter)
		}
	}
	return chapters, last, rows.Err()
}

// GetByID 按章节自增 ID 读取章节，且强制限定为 book 的活跃源。
// 传入非活跃源的 chapter_id 一律不命中（用于杜绝目录穿透）。
func (r *ChapterRepository) GetByID(ctx context.Context, q Querier, userID, bookID uuid.UUID, chapterID int64, sourceID uuid.UUID) (*Chapter, error) {
	return scanChapter(q.QueryRow(ctx, `SELECT `+chapterColumns+`
		FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.id = $3 AND c.source_id = $4`,
		userID, bookID, chapterID, sourceID))
}

// NeighborIndexes 返回同源下当前章节的前后可读章节序号（跳过卷名行）。
func (r *ChapterRepository) NeighborIndexes(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, curIndex int32) (prev, next *int32, err error) {
	var p, n *int32
	err = q.QueryRow(ctx, `SELECT
			(SELECT c.chapter_index FROM chapters c
			   JOIN books b ON b.id = c.book_id AND b.user_id = $1
			  WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index < $4
			  ORDER BY c.chapter_index DESC LIMIT 1) AS prev,
			(SELECT c.chapter_index FROM chapters c
			   JOIN books b ON b.id = c.book_id AND b.user_id = $1
			  WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index > $4
			  ORDER BY c.chapter_index ASC LIMIT 1) AS next`,
		userID, bookID, sourceID, curIndex).Scan(&p, &n)
	if err != nil {
		return nil, nil, err
	}
	return p, n, nil
}

// NeighborIndexesAndNextReadableURL reads both existing navigation facts in
// one statement for a paginated body cache hit on the active source.
func (r *ChapterRepository) NeighborIndexesAndNextReadableURL(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, curIndex int32, currentURL string) (prev, next *int32, nextURL string, err error) {
	err = q.QueryRow(ctx, `SELECT
		(SELECT c.chapter_index FROM chapters c
		 JOIN books b ON b.id = c.book_id AND b.user_id = $1
		 WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index < $4
		 ORDER BY c.chapter_index DESC LIMIT 1),
		(SELECT c.chapter_index FROM chapters c
		 JOIN books b ON b.id = c.book_id AND b.user_id = $1
		 WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index > $4
		 ORDER BY c.chapter_index ASC LIMIT 1),
		COALESCE((SELECT c.url FROM chapters c
		 JOIN books b ON b.id = c.book_id AND b.user_id = $1
		 WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index > (
			SELECT cur.chapter_index FROM chapters cur
			WHERE cur.book_id = $2 AND cur.source_id = $3 AND cur.url = $5 AND cur.chapter_index IS NOT NULL
			ORDER BY cur.chapter_index LIMIT 1
		 )
		 ORDER BY c.chapter_index ASC LIMIT 1), '')`,
		userID, bookID, sourceID, curIndex, currentURL).Scan(&prev, &next, &nextURL)
	return
}

// NextReadableURL 返回同一书源中下一可读章节的地址。
func (r *ChapterRepository) NextReadableURL(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, currentURL string) (string, error) {
	var next string
	err := q.QueryRow(ctx, `SELECT COALESCE((
		SELECT c.url FROM chapters c
		JOIN books b ON b.id = c.book_id AND b.user_id = $1
		WHERE c.book_id = $2 AND c.source_id = $3 AND c.chapter_index > (
			SELECT cur.chapter_index FROM chapters cur
			WHERE cur.book_id = $2 AND cur.source_id = $3 AND cur.url = $4 AND cur.chapter_index IS NOT NULL
			ORDER BY cur.chapter_index LIMIT 1
		)
		ORDER BY c.chapter_index ASC LIMIT 1
	), '')`, userID, bookID, sourceID, currentURL).Scan(&next)
	return next, err
}
