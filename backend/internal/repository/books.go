package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/pkg/textnorm"
)

// BookRepository 负责 books（逻辑书）的读写。
type BookRepository struct{}

// NewBookRepository 构造书籍仓库。
func NewBookRepository() *BookRepository { return &BookRepository{} }

const bookColumns = `id, user_id, book_type, normalized_name, normalized_author, name, author,
	cover_url, custom_cover_url, intro, kind, word_count, status, active_source_id,
	active_book_url, total_chapters, latest_chapter_title, latest_chapter_at, last_read_at,
	version, created_at, updated_at, file_hash`

func bookScanDest(b *Book) []any {
	return []any{
		&b.ID, &b.UserID, &b.BookType, &b.NormalizedName, &b.NormalizedAuthor, &b.Name, &b.Author,
		&b.CoverURL, &b.CustomCoverURL, &b.Intro, &b.Kind, &b.WordCount, &b.Status, &b.ActiveSourceID,
		&b.ActiveBookURL, &b.TotalChapters, &b.LatestChapterTitle, &b.LatestChapterAt, &b.LastReadAt,
		&b.Version, &b.CreatedAt, &b.UpdatedAt, &b.FileHash,
	}
}

func scanBook(row pgx.Row) (*Book, error) {
	var b Book
	if err := row.Scan(bookScanDest(&b)...); err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &b, nil
}

// Create 插入一本逻辑书。normalized_* 由调用方（service）用 pkg/textnorm 预先算好。
// 预分配 b.ID（非 uuid.Nil）时按该 ID 落库，便于服务层先把书 ID 用于对象存储路径。
func (r *BookRepository) Create(ctx context.Context, q Querier, b *Book) error {
	if b.BookType == "" {
		b.BookType = BookTypeOnline
	}
	if b.Status == "" {
		b.Status = BookStatusUnknown
	}
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	err := q.QueryRow(ctx, `
		INSERT INTO books (
			id, user_id, book_type, normalized_name, normalized_author, name, author,
			cover_url, custom_cover_url, intro, kind, word_count, status,
			active_source_id, active_book_url, total_chapters, latest_chapter_title,
			latest_chapter_at, last_read_at, file_hash
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
		RETURNING version, created_at, updated_at`,
		b.ID, b.UserID, b.BookType, b.NormalizedName, b.NormalizedAuthor, b.Name, b.Author,
		b.CoverURL, b.CustomCoverURL, b.Intro, b.Kind, b.WordCount, b.Status,
		b.ActiveSourceID, b.ActiveBookURL, b.TotalChapters, b.LatestChapterTitle,
		b.LatestChapterAt, b.LastReadAt, b.FileHash,
	).Scan(&b.Version, &b.CreatedAt, &b.UpdatedAt)
	if isUniqueViolation(err) {
		// 多 %w：调用方既能 errors.Is(ErrDuplicate)，也能 errors.As(*pgconn.PgError) 判断具体约束。
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}

// GetByFileHash 按用户 + 文件 SHA-256 查找已导入的本地书。
func (r *BookRepository) GetByFileHash(ctx context.Context, q Querier, userID uuid.UUID, fileHash string) (*Book, error) {
	return scanBook(q.QueryRow(ctx, `SELECT `+bookColumns+`
		FROM books WHERE user_id = $1 AND file_hash = $2`, userID, fileHash))
}

// Get 按用户 + 主键读取逻辑书。
func (r *BookRepository) Get(ctx context.Context, q Querier, userID, bookID uuid.UUID) (*Book, error) {
	return scanBook(q.QueryRow(ctx, `SELECT `+bookColumns+`
		FROM books WHERE user_id = $1 AND id = $2`, userID, bookID))
}

// GetWithProgress reads book detail and progress in one database snapshot.
func (r *BookRepository) GetWithProgress(ctx context.Context, q Querier, userID, bookID uuid.UUID) (*Book, *ReadingProgress, error) {
	var b Book
	p := &ReadingProgress{UserID: userID, BookID: bookID}
	var progressID *uuid.UUID
	var client, server *time.Time
	err := q.QueryRow(ctx, `SELECT b.*, p.id,
		COALESCE(p.chapter_index, 0), COALESCE(p.char_offset, 0),
		COALESCE(p.chapter_title, ''), COALESCE(p.normalized_title, ''),
		COALESCE(p.chapter_ratio, 0)::float8, COALESCE(p.progress_percent, 0)::float8,
		p.client_updated_at, p.server_updated_at, COALESCE(p.version, 1), p.device_id
		FROM (SELECT `+bookColumns+` FROM books WHERE user_id = $1 AND id = $2) b
		LEFT JOIN reading_progress p ON p.user_id = b.user_id AND p.book_id = b.id`, userID, bookID).
		Scan(append(bookScanDest(&b), &progressID, &p.ChapterIndex, &p.CharOffset,
			&p.ChapterTitle, &p.NormalizedTitle, &p.ChapterRatio, &p.ProgressPercent,
			&client, &server, &p.Version, &p.DeviceID)...)
	if err == pgx.ErrNoRows {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if progressID != nil {
		p.ID = *progressID
	}
	if client != nil {
		p.ClientUpdatedAt = *client
	}
	if server != nil {
		p.ServerUpdatedAt = *server
	}
	return &b, p, nil
}

// FindByNormalized 按 (user_id, normalized_name, normalized_author) 读取逻辑书。
func (r *BookRepository) FindByNormalized(ctx context.Context, q Querier, userID uuid.UUID, normalizedName, normalizedAuthor string) (*Book, error) {
	return scanBook(q.QueryRow(ctx, `SELECT `+bookColumns+`
		FROM books WHERE user_id = $1 AND normalized_name = $2 AND normalized_author = $3`,
		userID, normalizedName, normalizedAuthor))
}

// UpdateActiveSource 在调用方事务内完成换源的原子流转：
//
//  1. 按 (user_id, book_id) 行锁校验逻辑书归属，更新 books.active_source_id + active_book_url；
//  2. 先将该书除目标 (newSourceID, newBookURL) 外的所有 active mapping 置为 stale
//     （涵盖原源、同源换 URL 及历史残留 active，避免激活目标时触发 uq_mappings_one_active）；
//  3. 将目标 (book_id, newSourceID, newBookURL) 置为 active（复用历史映射，不存在则新建）；
//  4. 其他非 active 备用源 mapping 保持不变。
//
// 重要：本方法要求 q 为 pgx.Tx；传 *pgxpool.Pool 会导致步骤非原子。
// 另外，v1.1 契约 §4.6.4 规定「整本书换源需在同一事务内清空
// chapter_source_overrides」；调用方应在同一 tx 中额外调用
// OverrideRepository.DeleteBookOverrides。
func (r *BookRepository) UpdateActiveSource(ctx context.Context, q Querier, userID, bookID, newSourceID uuid.UUID, newBookURL string) error {
	// 0. 锁定并校验逻辑书归属。
	var lockedID uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM books WHERE user_id = $1 AND id = $2 FOR UPDATE`,
		userID, bookID).Scan(&lockedID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return ErrNotFound
		}
		return err
	}

	// 1. 更新逻辑书的活动源（保持既有 version / updated_at 触发器合同）。
	tag, err := q.Exec(ctx, `UPDATE books SET active_source_id = $3, active_book_url = $4
		WHERE user_id = $1 AND id = $2`, userID, bookID, newSourceID, newBookURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	// 2. 先将该书所有非目标 active mapping 降级为 stale（含同源不同 URL、目标源旧 active 及残留第三源 active）；
	//    目标 (book_id, newSourceID, newBookURL) 若已是 active 则保持不变，不误删历史映射。
	if _, err := q.Exec(ctx, `UPDATE book_source_mappings SET sync_status = 'stale'
		WHERE book_id = $1 AND sync_status = 'active'
		  AND NOT (source_id = $2 AND book_url = $3)`,
		bookID, newSourceID, newBookURL); err != nil {
		return err
	}

	// 3. 目标映射置 active（按 (book_id, source_id, book_url) 复用历史映射，不存在则新建）。
	tag, err = q.Exec(ctx, `UPDATE book_source_mappings SET sync_status = 'active'
		WHERE book_id = $1 AND source_id = $2 AND book_url = $3`, bookID, newSourceID, newBookURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := q.Exec(ctx, `INSERT INTO book_source_mappings (book_id, source_id, book_url, sync_status)
			VALUES ($1, $2, $3, 'active')`, bookID, newSourceID, newBookURL); err != nil {
			return err
		}
	}
	return nil
}

// UpdateCover 仅在 cover_url 仍为空时补全详情页抓取到的封面，绝不覆盖用户自定义封面
// （custom_cover_url 在视图层优先）。
func (r *BookRepository) UpdateCover(ctx context.Context, q Querier, userID, bookID uuid.UUID, coverURL string) error {
	_, err := q.Exec(ctx, `UPDATE books SET cover_url = $1
		WHERE user_id = $2 AND id = $3 AND cover_url IS NULL`, coverURL, userID, bookID)
	return err
}

// BookPatch 是 PATCH /books/{id} 的可选字段集合。字段为 nil 表示保留旧值，
// 为 &"" 表示清空。
type BookPatch struct {
	Name           *string
	Author         *string
	CustomCoverURL *string
	Intro          *string
	Status         *BookStatus
}

// UpdateMeta 按 version 乐观锁更新书籍元数据。version 由 bump_row_version 触发器维护，
// 这里绝不写 SET version = version + 1。
// 返回 ErrNotFound（书不存在）/ ErrVersionConflict（版本不一致）。
func (r *BookRepository) UpdateMeta(ctx context.Context, q Querier, userID, bookID uuid.UUID, p BookPatch, expectedVersion int64) (*Book, error) {
	var normalizedName, normalizedAuthor *string
	if p.Name != nil {
		value := textnorm.NormalizeBook(*p.Name)
		normalizedName = &value
	}
	if p.Author != nil {
		value := textnorm.NormalizeAuthor(*p.Author)
		normalizedAuthor = &value
	}
	var status *string
	if p.Status != nil {
		s := string(*p.Status)
		status = &s
	}
	book, err := scanBook(q.QueryRow(ctx, `
		UPDATE books SET
			name = COALESCE($3, name),
			author = COALESCE($4, author),
			custom_cover_url = CASE WHEN $5::text IS NULL THEN custom_cover_url ELSE NULLIF($5, '') END,
			intro = COALESCE($6, intro),
			status = COALESCE($7::book_status, status),
			normalized_name = COALESCE($9, normalized_name),
			normalized_author = COALESCE($10, normalized_author)
		WHERE id = $1 AND user_id = $2 AND version = $8
		RETURNING `+bookColumns,
		bookID, userID, p.Name, p.Author, p.CustomCoverURL, p.Intro, status, expectedVersion, normalizedName, normalizedAuthor,
	))
	if err == nil {
		return book, nil
	}
	if err != ErrNotFound {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("%w: %w", ErrDuplicate, err)
		}
		return nil, err
	}
	// 未命中：区分「书不存在(404)」与「版本不一致(409)」。
	var cur int64
	if serr := q.QueryRow(ctx, `SELECT version FROM books WHERE id = $1 AND user_id = $2`, bookID, userID).Scan(&cur); serr != nil {
		if serr == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, serr
	}
	return nil, ErrVersionConflict
}

// TouchLastRead 刷新 books.last_read_at（进度写入后调用）。
func (r *BookRepository) TouchLastRead(ctx context.Context, q Querier, userID, bookID uuid.UUID) error {
	_, err := q.Exec(ctx, `UPDATE books SET last_read_at = now() WHERE id = $1 AND user_id = $2`, bookID, userID)
	return err
}

// Delete 删除逻辑书；不存在返回 ErrNotFound（外键级联清理 mappings/overrides/progress）。
func (r *BookRepository) Delete(ctx context.Context, q Querier, userID, bookID uuid.UUID) error {
	tag, err := q.Exec(ctx, `DELETE FROM books WHERE id = $1 AND user_id = $2`, bookID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MappingRepository 负责 book_source_mappings 的读写。该表没有 user_id 列，
// 读写均通过 JOIN books / ensureBookOwned 实施租户隔离。
type MappingRepository struct{}

// NewMappingRepository 构造源绑定仓库。
func NewMappingRepository() *MappingRepository { return &MappingRepository{} }

const mappingColumns = `m.id, m.book_id, m.source_id, m.book_url, m.toc_url, m.name, m.author, m.cover_url,
	m.latest_chapter_title, m.total_chapters, m.sync_status, m.failure_count, m.last_synced_at, m.created_at, m.updated_at`

func scanMapping(row pgx.Row) (*BookSourceMapping, error) {
	return scanMappingRow(row, false)
}

func scanMappingRow(row pgx.Row, includeSource bool) (*BookSourceMapping, error) {
	var m BookSourceMapping
	columns := []any{
		&m.ID, &m.BookID, &m.SourceID, &m.BookURL, &m.TOCURL, &m.Name, &m.Author, &m.CoverURL,
		&m.LatestChapterTitle, &m.TotalChapters, &m.SyncStatus, &m.FailureCount, &m.LastSyncedAt,
		&m.CreatedAt, &m.UpdatedAt,
	}
	if includeSource {
		columns = append(columns, &m.SourceName, &m.SourceURL)
	}
	if err := row.Scan(columns...); err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// Get 按 (book_id, source_id, book_url) 读取一条绑定（限当前用户）。
func (r *MappingRepository) Get(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, bookURL string) (*BookSourceMapping, error) {
	return scanMapping(q.QueryRow(ctx, `SELECT `+mappingColumns+`
		FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id AND b.user_id = $1
		WHERE m.book_id = $2 AND m.source_id = $3 AND m.book_url = $4`,
		userID, bookID, sourceID, bookURL))
}

// A publication may invalidate siblings and update the owner in one
// transaction, so both updated_at triggers can produce the same timestamp.
// Prefer the stamped owner only on a timestamp tie. A later Add still wins.
const mappingCatalogueOrder = `(m.sync_status = 'active') DESC, m.updated_at DESC, (m.last_synced_at IS NOT NULL) DESC, m.id`

// GetBySourceID 读取某用户某本书在某源下的任意一条绑定（active 优先，其次新近）。
func (r *MappingRepository) GetBySourceID(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (*BookSourceMapping, error) {
	return scanMapping(q.QueryRow(ctx, `SELECT `+mappingColumns+`
		FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id AND b.user_id = $1
		WHERE m.book_id = $2 AND m.source_id = $3
		ORDER BY `+mappingCatalogueOrder+`
		LIMIT 1`, userID, bookID, sourceID))
}

// GetActive 读取某用户某本书某源的 active 绑定。
func (r *MappingRepository) GetActive(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (*BookSourceMapping, error) {
	return scanMapping(q.QueryRow(ctx, `SELECT `+mappingColumns+`
		FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id AND b.user_id = $1
		WHERE m.book_id = $2 AND m.source_id = $3 AND m.sync_status = 'active'`,
		userID, bookID, sourceID))
}

// Upsert 按 (book_id, source_id, book_url) 插入或更新一条绑定（先校验书籍归属）。
func (r *MappingRepository) Upsert(ctx context.Context, q Querier, userID uuid.UUID, m *BookSourceMapping) error {
	if m.SyncStatus == "" {
		m.SyncStatus = MappingStatusPending
	}
	if err := ensureBookOwned(ctx, q, userID, m.BookID); err != nil {
		return err
	}
	err := q.QueryRow(ctx, `
		INSERT INTO book_source_mappings (book_id, source_id, book_url, toc_url, name, author, cover_url,
			latest_chapter_title, total_chapters, sync_status, failure_count, last_synced_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (book_id, source_id, book_url) DO UPDATE SET
			toc_url = EXCLUDED.toc_url, name = EXCLUDED.name, author = EXCLUDED.author,
			cover_url = EXCLUDED.cover_url, latest_chapter_title = EXCLUDED.latest_chapter_title,
			total_chapters = EXCLUDED.total_chapters, sync_status = EXCLUDED.sync_status,
			failure_count = EXCLUDED.failure_count, last_synced_at = EXCLUDED.last_synced_at
		RETURNING id, created_at, updated_at`,
		m.BookID, m.SourceID, m.BookURL, m.TOCURL, m.Name, m.Author, m.CoverURL,
		m.LatestChapterTitle, m.TotalChapters, m.SyncStatus, m.FailureCount, m.LastSyncedAt,
	).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	return err
}

// UpsertStandby 追加一条「备用源」映射（sync_status='pending'）。
// 语义：冲突（同 book_id/source_id/book_url 已存在）时不做任何变更——
// 绝不把已存在的 active 降级为 pending，也不改写已有元数据。
// 专门服务「从另一个源加入书架」场景；后续 switch-source 会把 pending 升为 active。
func (r *MappingRepository) UpsertStandby(ctx context.Context, q Querier, userID uuid.UUID, m *BookSourceMapping) error {
	if err := ensureBookOwned(ctx, q, userID, m.BookID); err != nil {
		return err
	}
	err := q.QueryRow(ctx, `
		INSERT INTO book_source_mappings (book_id, source_id, book_url, toc_url, name, author, cover_url,
			latest_chapter_title, total_chapters, sync_status, failure_count, last_synced_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending',$10,$11)
		ON CONFLICT (book_id, source_id, book_url) DO NOTHING
		RETURNING id, created_at, updated_at`,
		m.BookID, m.SourceID, m.BookURL, m.TOCURL, m.Name, m.Author, m.CoverURL,
		m.LatestChapterTitle, m.TotalChapters, m.FailureCount, m.LastSyncedAt,
	).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	if err == pgx.ErrNoRows {
		// 已存在：保持原状（可能是 active，不动）。
		return nil
	}
	return err
}

// ListByBook returns an empty list for an existing book with no mappings,\n// and ErrNotFound if that book does not exist in the same snapshot.
func (r *MappingRepository) ListByBook(ctx context.Context, q Querier, userID, bookID uuid.UUID) ([]*BookSourceMapping, error) {
	rows, err := q.Query(ctx, `SELECT `+mappingColumns+`, s.book_source_name, s.book_source_url
		FROM books b
		LEFT JOIN book_source_mappings m ON m.book_id = b.id
		LEFT JOIN book_sources s ON s.id = m.source_id AND s.user_id = $1
		WHERE b.user_id = $1 AND b.id = $2 ORDER BY m.created_at ASC, m.id`, userID, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*BookSourceMapping, 0, 4)
	owned := false
	for rows.Next() {
		owned = true
		if rows.RawValues()[0] == nil { // m.id is NULL only for an owned book with no mappings.
			continue
		}
		m, err := scanMappingRow(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !owned {
		return nil, ErrNotFound
	}
	return out, nil
}

// CountBySource reports how many mappings exist for (bookID, sourceID) and
// whether any of them matches bookURL. Caller holds the book row lock.
func (r *MappingRepository) CountBySource(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID, bookURL string) (count int, matched bool, err error) {
	err = q.QueryRow(ctx, `
		SELECT count(*), COALESCE(bool_or(m.book_url = $4), false)
		FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id
		WHERE b.user_id = $1 AND m.book_id = $2 AND m.source_id = $3`,
		userID, bookID, sourceID, bookURL,
	).Scan(&count, &matched)
	return count, matched, err
}

// UpdateTOCMeta 更新书籍目录元数据（总数 / 最新章节）。
// latestAt is the caller's resolved date (nil clears the prior date).
func (r *BookRepository) UpdateTOCMeta(ctx context.Context, q Querier, userID, bookID uuid.UUID, totalChapters int, latestTitle string, latestAt *time.Time) error {
	return r.updateTOCMeta(ctx, q, userID, bookID, totalChapters, latestTitle, latestAt, false)
}

// UpdateTOCContext invalidates cached chapter context for a changed active directory.
// The legacy trigger assigns OLD.version + 1, not NEW.version + 1, so both
// schemas advance exactly once. Call only when the actual directory/summary changed.
func (r *BookRepository) UpdateTOCContext(ctx context.Context, q Querier, userID, bookID uuid.UUID, totalChapters int, latestTitle string, latestAt *time.Time) error {
	return r.updateTOCMeta(ctx, q, userID, bookID, totalChapters, latestTitle, latestAt, true)
}

func (r *BookRepository) updateTOCMeta(ctx context.Context, q Querier, userID, bookID uuid.UUID, totalChapters int, latestTitle string, latestAt *time.Time, bumpVersion bool) error {
	_, err := q.Exec(ctx, `UPDATE books SET
			total_chapters = $3,
			latest_chapter_title = $4,
			latest_chapter_at = $5,
			version = CASE WHEN $6 THEN version + 1 ELSE version END
		WHERE id = $1 AND user_id = $2`, bookID, userID, totalChapters, latestTitle, latestAt, bumpVersion)
	return err
}

// UpdateCatalogSummary publishes the sole catalogue ownership marker without
// changing mapping status. The caller holds the book and mapping locks in the
// same transaction as ReplaceTOC; any error rolls the entire publication back.
func (r *MappingRepository) UpdateCatalogSummary(ctx context.Context, q Querier, userID, bookID, sourceID, mappingID uuid.UUID, at time.Time, total int, latestTitle string) error {
	if _, err := q.Exec(ctx, `UPDATE book_source_mappings m SET last_synced_at = NULL
		WHERE m.book_id = $1 AND m.source_id = $2 AND m.id <> $4 AND m.last_synced_at IS NOT NULL
		  AND EXISTS (SELECT 1 FROM books b WHERE b.id = $1 AND b.user_id = $3)`,
		bookID, sourceID, userID, mappingID); err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `UPDATE book_source_mappings m SET last_synced_at = $5,
		total_chapters = $6, latest_chapter_title = NULLIF($7, '')
		WHERE m.id = $4 AND m.book_id = $1 AND m.source_id = $2
		  AND EXISTS (SELECT 1 FROM books b WHERE b.id = $1 AND b.user_id = $3)`,
		bookID, sourceID, userID, mappingID, at, total, latestTitle)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// Insert 新增一条「备用源」映射（pending）。冲突（同 book_id/source_id/book_url）
// 返回 ErrDuplicate（与 Upsert 的覆盖语义区分），供 addMapping 端点使用。
func (r *MappingRepository) Insert(ctx context.Context, q Querier, userID uuid.UUID, m *BookSourceMapping) error {
	if m.SyncStatus == "" {
		m.SyncStatus = MappingStatusPending
	}
	if err := ensureBookOwned(ctx, q, userID, m.BookID); err != nil {
		return err
	}
	err := q.QueryRow(ctx, `
		INSERT INTO book_source_mappings (book_id, source_id, book_url, toc_url, name, author, cover_url,
			latest_chapter_title, total_chapters, sync_status, failure_count, last_synced_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, created_at, updated_at`,
		m.BookID, m.SourceID, m.BookURL, m.TOCURL, m.Name, m.Author, m.CoverURL,
		m.LatestChapterTitle, m.TotalChapters, m.SyncStatus, m.FailureCount, m.LastSyncedAt,
	).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	if err != nil && isUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

// GetByID 按 id 读取一条绑定（限当前用户与书）。
func (r *MappingRepository) GetByID(ctx context.Context, q Querier, userID, bookID, mappingID uuid.UUID) (*BookSourceMapping, error) {
	return scanMapping(q.QueryRow(ctx, `SELECT `+mappingColumns+`
		FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id AND b.user_id = $1
		WHERE m.id = $3 AND m.book_id = $2`, userID, bookID, mappingID))
}

// DeleteByID 删除一条绑定；未命中返回 ErrNotFound。
func (r *MappingRepository) DeleteByID(ctx context.Context, q Querier, userID, bookID, mappingID uuid.UUID) error {
	tag, err := q.Exec(ctx, `DELETE FROM book_source_mappings m
		WHERE m.id = $3 AND m.book_id = $2
		  AND EXISTS (SELECT 1 FROM books b WHERE b.id = $2 AND b.user_id = $1)`,
		userID, bookID, mappingID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUnownedCatalogue removes a standby directory if its owner was
// removed, or the remaining historical ownership markers cannot prove an
// owner. An unstamped sibling can be removed without dropping a uniquely
// stamped owner's catalogue. The caller holds the book lock across deletion.
func (r *MappingRepository) DeleteUnownedCatalogue(ctx context.Context, tx pgx.Tx, userID, bookID, sourceID uuid.UUID, removedSynced bool) error {
	var remainingOwners int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM book_source_mappings m
		JOIN books b ON b.id=m.book_id AND b.user_id=$1
		WHERE m.book_id=$2 AND m.source_id=$3 AND m.last_synced_at IS NOT NULL`,
		userID, bookID, sourceID).Scan(&remainingOwners); err != nil {
		return err
	}
	if !removedSynced && remainingOwners == 1 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE book_source_mappings m SET last_synced_at=NULL
		WHERE m.book_id=$2 AND m.source_id=$3 AND m.last_synced_at IS NOT NULL
		  AND EXISTS(SELECT 1 FROM books b WHERE b.id=$2 AND b.user_id=$1 AND b.active_source_id IS DISTINCT FROM $3)`,
		userID, bookID, sourceID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM chapters c
		USING books b
		WHERE b.id = $2 AND b.user_id = $1 AND b.active_source_id IS DISTINCT FROM $3
		  AND c.book_id = b.id AND c.source_id = $3`,
		userID, bookID, sourceID)
	return err
}

// LockChapterCount locks the same owned book needed for updating progress, and returns only its chapter count.
func (r *BookRepository) LockChapterCount(ctx context.Context, q Querier, userID, bookID uuid.UUID) (int32, error) {
	var total int32
	err := q.QueryRow(ctx, `SELECT total_chapters FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, bookID).Scan(&total)
	if err == pgx.ErrNoRows {
		return 0, ErrNotFound
	}
	return total, err
}

// Lock serializes progress and source changes using the same book-first lock order.
func (r *BookRepository) Lock(ctx context.Context, q Querier, userID, bookID uuid.UUID) error {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, bookID).Scan(&id)
	if err == pgx.ErrNoRows {
		return ErrNotFound
	}
	return err
}
