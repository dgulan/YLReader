package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProgressRepository 负责 reading_progress 的读写。
// 注意：reading_progress.version 由应用层显式维护（触发器仅刷 server_updated_at）。
type ProgressRepository struct{}

// NewProgressRepository 构造进度仓库。
func NewProgressRepository() *ProgressRepository { return &ProgressRepository{} }

const progressColumns = `id, user_id, book_id, chapter_index, char_offset, chapter_title,
	normalized_title, chapter_ratio::float8, progress_percent::float8,
	client_updated_at, server_updated_at, version, device_id`

func scanProgress(row pgx.Row) (*ReadingProgress, error) {
	var p ReadingProgress
	err := row.Scan(
		&p.ID, &p.UserID, &p.BookID, &p.ChapterIndex, &p.CharOffset, &p.ChapterTitle,
		&p.NormalizedTitle, &p.ChapterRatio, &p.ProgressPercent,
		&p.ClientUpdatedAt, &p.ServerUpdatedAt, &p.Version, &p.DeviceID,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

// Get 读取阅读进度；无记录时返回零值并置 Version=1（对齐 OpenAPI「无记录返回 0 值」）。
func (r *ProgressRepository) Get(ctx context.Context, q Querier, userID, bookID uuid.UUID) (*ReadingProgress, error) {
	p, err := scanProgress(q.QueryRow(ctx, `SELECT `+progressColumns+`
		FROM reading_progress WHERE user_id = $1 AND book_id = $2`, userID, bookID))
	if err == ErrNotFound {
		return &ReadingProgress{UserID: userID, BookID: bookID, Version: 1}, nil
	}
	return p, err
}

// GetForExistingBook reads ownership and saved progress in the same database snapshot.
func (r *ProgressRepository) GetForExistingBook(ctx context.Context, q Querier, userID, bookID uuid.UUID) (*ReadingProgress, error) {
	p := &ReadingProgress{UserID: userID, BookID: bookID}
	var id *uuid.UUID
	var client, server *time.Time
	err := q.QueryRow(ctx, `SELECT p.id,
		COALESCE(p.chapter_index, 0), COALESCE(p.char_offset, 0),
		COALESCE(p.chapter_title, ''), COALESCE(p.normalized_title, ''),
		COALESCE(p.chapter_ratio, 0)::float8, COALESCE(p.progress_percent, 0)::float8,
		p.client_updated_at, p.server_updated_at, COALESCE(p.version, 1), p.device_id
		FROM books b
		LEFT JOIN reading_progress p ON p.user_id = b.user_id AND p.book_id = b.id
		WHERE b.user_id = $1 AND b.id = $2`, userID, bookID).Scan(
		&id, &p.ChapterIndex, &p.CharOffset, &p.ChapterTitle, &p.NormalizedTitle,
		&p.ChapterRatio, &p.ProgressPercent, &client, &server, &p.Version, &p.DeviceID)
	if err == pgx.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if id != nil {
		p.ID = *id
	}
	if client != nil {
		p.ClientUpdatedAt = *client
	}
	if server != nil {
		p.ServerUpdatedAt = *server
	}
	return p, nil
}

// Update 以乐观锁更新已有阅读进度：
//   - 仅当 (user_id, book_id) 存在且 version = expectedVersion 时更新并自增 version；
//   - 记录不存在或版本不匹配（影响行数为 0）时返回 ErrVersionConflict，不隐式插入；
//   - 首次创建由 InsertInitial 承担。
func (r *ProgressRepository) Update(ctx context.Context, q Querier, p *ReadingProgress, expectedVersion int64) error {
	if p.ProgressPercent == 0 && p.ChapterRatio > 0 {
		p.ProgressPercent = p.ChapterRatio * 100
	}
	err := q.QueryRow(ctx, `
		UPDATE reading_progress SET
			chapter_index = $3,
			char_offset = $4,
			chapter_title = $5,
			normalized_title = $6,
			chapter_ratio = $7::float8::numeric(6,5),
			progress_percent = $8::float8::numeric(5,2),
			client_updated_at = $9,
			device_id = $10,
			version = version + 1
		WHERE user_id = $1 AND book_id = $2 AND version = $11
		RETURNING version, server_updated_at, chapter_ratio::float8, progress_percent::float8, client_updated_at`,
		p.UserID, p.BookID, p.ChapterIndex, p.CharOffset, p.ChapterTitle, p.NormalizedTitle,
		p.ChapterRatio, p.ProgressPercent, p.ClientUpdatedAt, p.DeviceID, expectedVersion,
	).Scan(&p.Version, &p.ServerUpdatedAt, &p.ChapterRatio, &p.ProgressPercent, &p.ClientUpdatedAt)
	if err == pgx.ErrNoRows {
		return ErrVersionConflict
	}
	return err
}

// UpdateDeferredOffset applies only the derived chapter offset. Do not
// reinterpret any saved progress fields when a content read fills the offset.
func (r *ProgressRepository) UpdateDeferredOffset(ctx context.Context, q Querier, userID, bookID uuid.UUID, offset int32, expectedVersion int64) error {
	tag, err := q.Exec(ctx, `UPDATE reading_progress SET char_offset=$3, version=version+1
		WHERE user_id=$1 AND book_id=$2 AND version=$4`, userID, bookID, offset, expectedVersion)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrVersionConflict
	}
	return err
}

// UpdateCatalogSummary updates derived chapter labels and percent without
// rewriting the saved position or client data. A zero total preserves percent.
func (r *ProgressRepository) UpdateCatalogSummary(ctx context.Context, q Querier, p *ReadingProgress, total int) error {
	var eligible bool
	err := q.QueryRow(ctx, `
		WITH matched AS (
			SELECT id, CASE WHEN $7::int > 0 THEN
				least(100, greatest(0, (chapter_index + chapter_ratio) * 100 /
					greatest($7::int, 1)))::numeric(5,2)
				ELSE progress_percent END AS percent
			FROM reading_progress
			WHERE user_id=$1 AND book_id=$2 AND chapter_index=$3 AND version=$6
			FOR UPDATE
		), updated AS (
			UPDATE reading_progress p
			SET chapter_title=$4, normalized_title=$5,
				progress_percent=m.percent, version=p.version+1
			FROM matched m WHERE p.id=m.id AND
				(p.chapter_title, p.normalized_title, p.progress_percent) IS DISTINCT FROM
				($4::text, $5::text, m.percent)
		)
		SELECT EXISTS(SELECT 1 FROM matched)`,
		p.UserID, p.BookID, p.ChapterIndex, p.ChapterTitle, p.NormalizedTitle, p.Version, total).Scan(&eligible)
	if err == nil && !eligible {
		return ErrVersionConflict
	}
	return err
}

// Exists 判断某用户某书是否已有持久化进度记录（用于区分「合成 version=1」与真实记录）。
func (r *ProgressRepository) Exists(ctx context.Context, q Querier, userID, bookID uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM reading_progress WHERE user_id = $1 AND book_id = $2)`, userID, bookID).Scan(&ok)
	return ok, err
}

// InsertInitial 为「客户端已看到合成 version=1」的首次 PUT 落库。
// 语义：无记录时插入 version=2（客户端基于 version=1 完成一次推进）；
// 并发下若记录刚被创建且仍为 version=1，则按乐观锁自增到 2；其余版本冲突。
func (r *ProgressRepository) InsertInitial(ctx context.Context, q Querier, p *ReadingProgress) error {
	if p.ProgressPercent == 0 && p.ChapterRatio > 0 {
		p.ProgressPercent = p.ChapterRatio * 100
	}
	err := q.QueryRow(ctx, `
		INSERT INTO reading_progress (
			user_id, book_id, chapter_index, char_offset, chapter_title, normalized_title,
			chapter_ratio, progress_percent, client_updated_at, version, device_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7::float8::numeric(6,5),$8::float8::numeric(5,2),$9,2,$10)
		ON CONFLICT (user_id, book_id) DO UPDATE SET
			chapter_index = EXCLUDED.chapter_index,
			char_offset = EXCLUDED.char_offset,
			chapter_title = EXCLUDED.chapter_title,
			normalized_title = EXCLUDED.normalized_title,
			chapter_ratio = EXCLUDED.chapter_ratio,
			progress_percent = EXCLUDED.progress_percent,
			client_updated_at = EXCLUDED.client_updated_at,
			device_id = EXCLUDED.device_id,
			version = reading_progress.version + 1
		WHERE reading_progress.version = 1
		RETURNING version, server_updated_at, chapter_ratio::float8, progress_percent::float8, client_updated_at`,
		p.UserID, p.BookID, p.ChapterIndex, p.CharOffset, p.ChapterTitle, p.NormalizedTitle,
		p.ChapterRatio, p.ProgressPercent, p.ClientUpdatedAt, p.DeviceID,
	).Scan(&p.Version, &p.ServerUpdatedAt, &p.ChapterRatio, &p.ProgressPercent, &p.ClientUpdatedAt)
	if err == pgx.ErrNoRows {
		return ErrVersionConflict
	}
	return err
}
