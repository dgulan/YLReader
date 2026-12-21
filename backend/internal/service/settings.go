package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
)

// ErrInvalidSettingsKey 表示 settings 的 key 不符合契约约束。
var ErrInvalidSettingsKey = errors.New("invalid settings key")

// settingsKeyRe 与 schema.sql 的 CHECK 约束保持一致。
var settingsKeyRe = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)

// SettingsService 读写用户设置（app_settings 逐 key 一行）。
type SettingsService struct {
	pool *pgxpool.Pool
	repo *repository.SettingsRepository
	log  *slog.Logger
}

// NewSettingsService 构造 SettingsService。
func NewSettingsService(pool *pgxpool.Pool, log *slog.Logger) *SettingsService {
	if log == nil {
		log = slog.Default()
	}
	return &SettingsService{pool: pool, repo: repository.NewSettingsRepository(), log: log}
}

// Get 返回全部设置；无记录时返回空 map（不返回 nil）。
func (s *SettingsService) Get(ctx context.Context, userID uuid.UUID) (map[string]json.RawMessage, error) {
	values, err := s.repo.ListAll(ctx, s.pool, userID)
	if err != nil {
		return nil, fmt.Errorf("list settings: %w", err)
	}
	if values == nil {
		values = map[string]json.RawMessage{}
	}
	return values, nil
}

// Patch 浅合并：值为 null 表示删除，其余为写入/覆盖；返回更新后的全量设置。
func (s *SettingsService) Patch(ctx context.Context, userID uuid.UUID, patch map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	// An empty patch has no writes to protect: one read supplies the snapshot.
	if len(patch) == 0 {
		return s.Get(ctx, userID)
	}
	keys := make([]string, 0, len(patch))
	for key, raw := range patch {
		if !settingsKeyRe.MatchString(key) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidSettingsKey, key)
		}
		if !json.Valid(raw) {
			return nil, fmt.Errorf("%w: %q has invalid json value", ErrInvalidSettingsKey, key)
		}
		if err := ValidateJSONNoNUL(raw); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	for _, key := range keys {
		raw := patch[key]
		if string(raw) == "null" {
			if err := s.repo.Delete(ctx, tx, userID, key); err != nil {
				return nil, fmt.Errorf("delete setting %q: %w", key, err)
			}
			continue
		}
		if err := s.repo.Set(ctx, tx, userID, key, raw); err != nil {
			return nil, fmt.Errorf("set setting %q: %w", key, err)
		}
	}
	// Read the response in this transaction so it represents this write,
	// not a separate write that commits after it.
	values, err := s.repo.ListAll(ctx, tx, userID)
	if err != nil {
		return nil, fmt.Errorf("list settings: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return values, nil
}

// ValidateJSONNoNUL checks JSON headed to a PostgreSQL text or JSONB write.
// Scan the raw escapes so duplicate keys cannot hide a NUL and a literal
// backslash followed by u0000 remains valid.
func ValidateJSONNoNUL(raw json.RawMessage) error {
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0 {
			return fmt.Errorf("%w: JSON contains NUL", repository.ErrInvalidArgument)
		}
		if raw[i] == '\\' {
			if bytes.HasPrefix(raw[i+1:], []byte("u0000")) {
				return fmt.Errorf("%w: JSON contains NUL", repository.ErrInvalidArgument)
			}
			i++
		}
	}
	return nil
}
