package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
)

// ErrChapterIdentityMismatch 表示写入请求携带的激活源或章节 URL 与当前目录不一致（→409 chapter_identity_mismatch）。
var ErrChapterIdentityMismatch = errors.New("service: chapter identity mismatch")

// ExpectedChapterIdentity 记录客户端打开章节时观测到的激活源与章节 URL，
// 用于在书籍行锁内核验目录或书源未发生漂移。
type ExpectedChapterIdentity struct {
	SourceID   *uuid.UUID
	ChapterURL string
}

// ProgressService 编排阅读进度读写（乐观锁 + books.last_read_at 刷新）。
type ProgressService struct {
	pool     *pgxpool.Pool
	books    *repository.BookRepository
	progress *repository.ProgressRepository
}

// NewProgressService 构造进度服务。
func NewProgressService(pool *pgxpool.Pool) *ProgressService {
	return &ProgressService{
		pool:     pool,
		books:    repository.NewBookRepository(),
		progress: repository.NewProgressRepository(),
	}
}

// Get 读取进度：书籍不存在 → ErrNotFound(404)；无进度记录 → 0 值 + Version=1（200，不得 404）。
func (s *ProgressService) Get(ctx context.Context, userID, bookID uuid.UUID) (*repository.ReadingProgress, error) {
	return s.progress.GetForExistingBook(ctx, s.pool, userID, bookID)
}

// Update 按 expectedVersion 乐观锁推进进度，并在同一事务内刷新 last_read_at。
func (s *ProgressService) Update(ctx context.Context, userID uuid.UUID, p *repository.ReadingProgress, expectedVersion int64) (*repository.ReadingProgress, error) {
	return s.UpdateWithIdentity(ctx, userID, p, expectedVersion, ExpectedChapterIdentity{})
}

// UpdateWithIdentity 在书籍行锁内同时校验可选的章节身份与乐观锁版本。
func (s *ProgressService) UpdateWithIdentity(ctx context.Context, userID uuid.UUID, p *repository.ReadingProgress, expectedVersion int64, expected ExpectedChapterIdentity) (*repository.ReadingProgress, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	total, err := s.books.LockChapterCount(ctx, tx, userID, p.BookID)
	if err != nil {
		return nil, err
	}
	if err := validateProgressChapterWithIdentity(ctx, tx, s.books, userID, p.BookID, p.ChapterIndex, expected); err != nil {
		return nil, err
	}
	p.ProgressPercent = math.Min(100, math.Max(0, (float64(p.ChapterIndex)+p.ChapterRatio)/float64(max(total, 1))*100))
	// 无持久化记录时，GET 对外承诺的是合成 version=1；首次 PUT 视为基于
	// 该状态的一次推进，落库为 version=2（与契约 1→2 对齐）。
	exists, err := s.progress.Exists(ctx, tx, userID, p.BookID)
	if err != nil {
		return nil, err
	}
	if exists {
		if err := s.progress.Update(ctx, tx, p, expectedVersion); err != nil {
			return nil, err
		}
	} else {
		if expectedVersion != 1 {
			return nil, repository.ErrVersionConflict
		}
		if err := s.progress.InsertInitial(ctx, tx, p); err != nil {
			return nil, err
		}
	}
	if err := s.books.TouchLastRead(ctx, tx, userID, p.BookID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// validateProgressChapter runs under the owned book row lock; only local
// catalogues require an existing readable chapter. Online catalogues may shift.
func validateProgressChapter(ctx context.Context, tx pgx.Tx, books *repository.BookRepository, uid, bid uuid.UUID, index int32) error {
	return validateProgressChapterWithIdentity(ctx, tx, books, uid, bid, index, ExpectedChapterIdentity{})
}

func validateProgressChapterWithIdentity(ctx context.Context, tx pgx.Tx, books *repository.BookRepository, uid, bid uuid.UUID, index int32, expected ExpectedChapterIdentity) error {
	if index < 0 {
		return fmt.Errorf("%w: chapter_index must be non-negative", repository.ErrInvalidArgument)
	}
	b, err := books.Get(ctx, tx, uid, bid)
	if err != nil {
		return err
	}
	expectedURL := strings.TrimSpace(expected.ChapterURL)
	if b.BookType == repository.BookTypeLocal {
		if b.ActiveSourceID == nil {
			return fmt.Errorf("%w: local book missing active source", repository.ErrInvalidArgument)
		}
		if expected.SourceID != nil && *b.ActiveSourceID != *expected.SourceID {
			return ErrChapterIdentityMismatch
		}
		var actualURL string
		err = tx.QueryRow(ctx, `SELECT url FROM chapters WHERE book_id=$1 AND source_id=$2 AND NOT is_volume AND chapter_index=$3`, bid, *b.ActiveSourceID, index).Scan(&actualURL)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: local chapter_index does not exist", repository.ErrInvalidArgument)
		}
		if err != nil {
			return err
		}
		if expectedURL != "" && actualURL != expectedURL {
			return ErrChapterIdentityMismatch
		}
		return nil
	}
	if expected.SourceID == nil && expectedURL == "" {
		return nil
	}
	if b.ActiveSourceID == nil {
		return ErrChapterIdentityMismatch
	}
	if expected.SourceID != nil && *b.ActiveSourceID != *expected.SourceID {
		return ErrChapterIdentityMismatch
	}
	if expectedURL != "" {
		var actualURL string
		err = tx.QueryRow(ctx, `SELECT url FROM chapters WHERE book_id=$1 AND source_id=$2 AND NOT is_volume AND chapter_index=$3`, bid, *b.ActiveSourceID, index).Scan(&actualURL)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrChapterIdentityMismatch
		}
		if err != nil {
			return err
		}
		if actualURL != expectedURL {
			return ErrChapterIdentityMismatch
		}
	}
	return nil
}
