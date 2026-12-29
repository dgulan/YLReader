package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/pkg/crypto"
)

// SourceRepository 负责 book_sources 的 CRUD、分页检索与乐观锁更新。
type SourceRepository struct{}

// NewSourceRepository 构造无状态的书源仓库。
func NewSourceRepository() *SourceRepository { return &SourceRepository{} }

const sourceColumns = `id, user_id, book_source_url, book_source_name, book_source_group,
	book_source_type, enabled, enabled_explore, weight, respond_time,
	charset, concurrent_rate, header, login_url, login_check_js, rules,
	failure_count, last_checked_at, last_success_at, version, created_at, updated_at`

func sourceScanTargets(s *BookSource) []any {
	return []any{
		&s.ID, &s.UserID, &s.BookSourceURL, &s.BookSourceName, &s.BookSourceGroup,
		&s.BookSourceType, &s.Enabled, &s.EnabledExplore, &s.Weight, &s.RespondTime,
		&s.Charset, &s.ConcurrentRate, &s.Header, &s.LoginURL, &s.LoginCheckJS, &s.Rules,
		&s.FailureCount, &s.LastCheckedAt, &s.LastSuccessAt, &s.Version, &s.CreatedAt, &s.UpdatedAt}
}

func scanSource(row pgx.Row) (*BookSource, error) {
	var s BookSource
	err := row.Scan(sourceScanTargets(&s)...)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	// v1.4（ADR-010）：header 落库为 AES-GCM 信封，读取时按 AAD=user_id|source_id 透明解密。
	if err := openSourceHeader(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

// sealSourceHeaderValue 返回「写库用」的 header 值：配置了密钥环时封装为
// {"__enc":"v1:<kid>:<b64>"}；未配置或为空则原样（defaultJSON 兜底 '{}'）。
// 注意：不修改 s.Header —— API 响应必须回明文，客户端永远不该看到信封。
const MaxSourceHeaderBytes = 64 << 10

func sealSourceHeaderValue(s *BookSource) (json.RawMessage, error) {
	if len(s.Header) > MaxSourceHeaderBytes {
		return nil, fmt.Errorf("%w: source header exceeds 64 KiB", ErrInvalidArgument)
	}
	if !sourceHeaderObject(defaultJSON(s.Header)) {
		return nil, fmt.Errorf("%w: header must be a JSON object", ErrInvalidArgument)
	}
	ring := crypto.DefaultKeyring()
	if ring == nil {
		raw := defaultJSON(s.Header)
		if hasReservedEnvelopeKey(raw) {
			return nil, fmt.Errorf("%w: reserved header key %q", ErrInvalidArgument, crypto.EnvelopeKey)
		}
		return raw, nil
	}
	if len(s.Header) == 0 {
		return defaultJSON(s.Header), nil
	}
	if !json.Valid(s.Header) {
		return nil, fmt.Errorf("%w: header is not valid json", ErrInvalidArgument)
	}
	sealed, err := ring.Seal(s.Header, crypto.AAD(s.UserID, s.ID))
	if err != nil {
		return nil, fmt.Errorf("seal header: %w", err)
	}
	wrapped, err := json.Marshal(map[string]string{crypto.EnvelopeKey: sealed})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(wrapped), nil
}

// encoding/json replaces unpaired UTF-16 escapes with U+FFFD. Reject those
// inputs rather than silently changing an object key or a secret-file path.
func ValidHeaderUnicode(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	inside := false
	for i := 0; i < len(data); i++ {
		if data[i] == '"' {
			inside = !inside
			continue
		}
		if !inside || data[i] != '\\' {
			continue
		}
		i++
		if i >= len(data) {
			return false
		}
		if data[i] != 'u' {
			continue
		}
		if i+5 > len(data) {
			return false
		}
		value, e := strconv.ParseUint(string(data[i+1:i+5]), 16, 16)
		if e != nil {
			return false
		}
		i += 4
		if value >= 0xdc00 && value <= 0xdfff {
			return false
		}
		if value >= 0xd800 && value <= 0xdbff {
			if i+7 > len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
				return false
			}
			low, e := strconv.ParseUint(string(data[i+3:i+7]), 16, 16)
			if e != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func sourceHeaderObject(raw []byte) bool {
	if !ValidHeaderUnicode(raw) {
		return false
	}
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields != nil
}

func hasReservedEnvelopeKey(raw []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	_, reserved := fields[crypto.EnvelopeKey]
	return reserved
}

// openSourceHeader 把信封还原为明文；未加密的历史行原样返回（迁移前兼容），
// 但「有 __enc 却解不开」必须报错，严禁静默回退明文。
func openSourceHeader(s *BookSource) error {
	if len(s.Header) == 0 {
		return nil
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(s.Header, &fields); err != nil {
		return fmt.Errorf("%w: header is not a JSON object", crypto.ErrMalformed)
	}
	raw, ok := fields[crypto.EnvelopeKey]
	if !ok {
		return nil // 历史明文（迁移前写入）原样返回
	}
	var envelope string
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope == "" {
		return fmt.Errorf("%w: %s is not a non-empty string", crypto.ErrMalformed, crypto.EnvelopeKey)
	}
	ring := crypto.DefaultKeyring()
	if ring == nil {
		return fmt.Errorf("%w: encrypted header but no YREADER_HEADER_KEY_* configured", crypto.ErrNoKey)
	}
	plain, err := ring.Open(envelope, crypto.AAD(s.UserID, s.ID))
	if err != nil {
		return fmt.Errorf("open header: %w", err)
	}
	if !json.Valid(plain) {
		return crypto.ErrMalformed
	}
	s.Header = json.RawMessage(plain)
	return nil
}

func defaultJSON(v json.RawMessage) json.RawMessage {
	if len(v) == 0 {
		return json.RawMessage(`{}`)
	}
	return v
}

// Create 插入一条书源并回填 id/version/时间戳。
// id 由调用方（或此处）预生成：AAD 需要 id，因此不允许依赖 DB DEFAULT。
func (r *SourceRepository) Create(ctx context.Context, q Querier, s *BookSource) error {
	return r.create(ctx, q, s, "")
}

// create keeps the ordinary insert strict. Import can opt into its tenant/URL
// conflict target while leaving all other insertion failures observable.
func (r *SourceRepository) create(ctx context.Context, q Querier, s *BookSource, onConflict string) error {
	if s.BookSourceGroup == "" {
		s.BookSourceGroup = "默认"
	}
	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}
	header, err := sealSourceHeaderValue(s)
	if err != nil {
		return err
	}
	err = q.QueryRow(ctx, `
		INSERT INTO book_sources (
			id, user_id, book_source_url, book_source_name, book_source_group,
			book_source_type, enabled, enabled_explore, weight, respond_time,
			charset, concurrent_rate, header, login_url, login_check_js, rules,
			failure_count, last_checked_at, last_success_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		`+onConflict+` RETURNING version, created_at, updated_at`,
		s.ID, s.UserID, s.BookSourceURL, s.BookSourceName, s.BookSourceGroup,
		s.BookSourceType, s.Enabled, s.EnabledExplore, s.Weight, s.RespondTime,
		s.Charset, s.ConcurrentRate, header, s.LoginURL, s.LoginCheckJS, defaultJSON(s.Rules),
		s.FailureCount, s.LastCheckedAt, s.LastSuccessAt,
	).Scan(&s.Version, &s.CreatedAt, &s.UpdatedAt)
	if err != nil && isUniqueViolation(err) {
		// 多 %w：既可用 errors.Is(ErrDuplicate) 判断，也可用 errors.As(*pgconn.PgError) 取约束名。
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}

// GetByURL 按用户 + book_source_url 读取书源（本地书库虚拟源自愈用）。
func (r *SourceRepository) GetByURL(ctx context.Context, q Querier, userID uuid.UUID, rawURL string) (*BookSource, error) {
	return scanSource(q.QueryRow(ctx, `SELECT `+sourceColumns+`
		FROM book_sources WHERE user_id = $1 AND book_source_url = $2`, userID, rawURL))
}

// Get 按用户 + 主键读取一条书源。
func (r *SourceRepository) Get(ctx context.Context, q Querier, userID, id uuid.UUID) (*BookSource, error) {
	return scanSource(q.QueryRow(ctx, `SELECT `+sourceColumns+`
		FROM book_sources WHERE user_id = $1 AND id = $2`, userID, id))
}

// GetForShare snapshots the current tenant's source while a derived write is validated.
func (r *SourceRepository) GetForShare(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID) (*BookSource, error) {
	return scanSource(tx.QueryRow(ctx, `SELECT `+sourceColumns+`
		FROM book_sources WHERE user_id = $1 AND id = $2 FOR SHARE`, userID, id))
}

// ListEnabledForMatch 返回该用户启用的在线书源，供章节覆盖按 host 自动匹配
// （v1.1 §4.6.2：多源同 host 取 weight 最高、同权重取 updated_at 最新）。
func (r *SourceRepository) ListEnabledForMatch(ctx context.Context, q Querier, userID uuid.UUID) ([]*BookSource, error) {
	return r.listEnabledOnline(ctx, q, userID)
}

// ListEnabledForSearch loads all enabled online sources for the tenant.
func (r *SourceRepository) ListEnabledForSearch(ctx context.Context, q Querier, userID uuid.UUID) ([]*BookSource, error) {
	return r.listEnabledOnline(ctx, q, userID)
}

func (r *SourceRepository) listEnabledOnline(ctx context.Context, q Querier, userID uuid.UUID) ([]*BookSource, error) {
	rows, err := q.Query(ctx, `SELECT `+sourceColumns+`
		FROM book_sources WHERE user_id = $1 AND enabled = true AND book_source_type <> 3
		ORDER BY weight DESC, updated_at DESC, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*BookSource, 0, 16)
	for rows.Next() {
		s, serr := scanSource(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SourceListFilter 是书源列表检索的过滤条件。
type SourceListFilter struct {
	Query   string      // 名称模糊或 URL 前缀
	Group   *string     // 分组精确匹配
	Enabled *bool       // 启用状态精确匹配
	IDs     []uuid.UUID // 主键集合（空切片不参与过滤）
	Sort    string      // weight_desc(默认) / name_asc / updated_desc / created_desc
	Limit   int
	Offset  int
	// ExcludeLocal 为 true 时排除本地书库虚拟源（book_source_type = 3）。
	ExcludeLocal bool
}

// List 按用户 + 动态过滤条件分页检索书源，返回当前页记录与总条数。
// 参数化占位符由 $n 动态拼接，排序走固定 switch，杜绝任意字符串注入。
func (r *SourceRepository) List(ctx context.Context, q Querier, userID uuid.UUID, f SourceListFilter) ([]*BookSource, int, error) {
	where := "user_id = $1"
	args := []any{userID}
	n := 2
	if f.Query != "" {
		literal := bookshelfLikeLiteral.Replace(f.Query)
		where += fmt.Sprintf(` AND (book_source_name ILIKE '%%' || $%d || '%%' ESCAPE '\'`, n)
		if strings.HasPrefix(f.Query, "http://") || strings.HasPrefix(f.Query, "https://") {
			where += fmt.Sprintf(` OR book_source_url LIKE $%d || '%%' ESCAPE '\'`, n)
		}
		where += ")"
		args = append(args, literal)
		n++
	}
	if len(f.IDs) > 0 {
		where += fmt.Sprintf(` AND id = ANY($%d)`, n)
		args = append(args, f.IDs)
		n++
	}
	if f.Group != nil {
		where += fmt.Sprintf(` AND book_source_group = $%d`, n)
		args = append(args, *f.Group)
		n++
	}
	if f.Enabled != nil {
		where += fmt.Sprintf(` AND enabled = $%d`, n)
		args = append(args, *f.Enabled)
		n++
	}
	if f.ExcludeLocal {
		where += ` AND book_source_type <> 3`
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	// 搜索场景需要一次取回全部启用源（可达 200）；列表接口仍由调用方传小 limit。
	if limit > 300 {
		limit = 300
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	orderBy := "weight DESC, book_source_name, id"
	switch f.Sort {
	case "", "weight_desc":
		orderBy = "weight DESC, book_source_name, id"
	case "name_asc":
		orderBy = "book_source_name, id"
	case "updated_desc":
		orderBy = "updated_at DESC, id"
	case "created_desc":
		orderBy = "created_at DESC, id"
	}

	queryArgs := append(append([]any{}, args...), limit, offset)
	// Count and page use one snapshot; retain the count even for an empty page.
	rows, err := q.Query(ctx, fmt.Sprintf(`SELECT counted.total, page.*
		FROM (SELECT count(*) AS total FROM book_sources WHERE %s) counted
		LEFT JOIN (
			SELECT %s FROM book_sources WHERE %s
			ORDER BY %s LIMIT $%d OFFSET $%d
		) page ON true
		ORDER BY %s`, where, sourceColumns, where, orderBy, n, n+1, orderBy), queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var total int
	out := make([]*BookSource, 0, limit)
	for rows.Next() {
		var source BookSource
		targets := append([]any{&total}, sourceScanTargets(&source)...)
		hasSource := rows.RawValues()[1] != nil // page.id is non-null for a real row.
		if !hasSource {
			clear(targets[1:])
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, 0, err
		}
		if !hasSource {
			continue
		}
		if err := openSourceHeader(&source); err != nil {
			return nil, 0, err
		}
		out = append(out, &source)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

const sourceConfigUpdate = `
		UPDATE book_sources SET
			book_source_url = $3, book_source_name = $4, book_source_group = $5,
			book_source_type = $6, enabled = $7, enabled_explore = $8, weight = $9,
			charset = $10, concurrent_rate = $11, header = $12,
			login_url = $13, login_check_js = $14, rules = $15
		WHERE user_id = $1 AND id = $2 AND version = $16`

func sourceEditError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		pgErr.TableName == "book_sources" && pgErr.ConstraintName == "uq_book_sources_user_url" {
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}

// Update 以乐观锁更新公开可编辑的在线书源配置，健康遥测由独立写入路径维护。
// version 由数据库触发器维护，Update 不修改 s。
// 版本不匹配（或记录不存在）时返回 ErrVersionConflict。
func (r *SourceRepository) Update(ctx context.Context, q Querier, s *BookSource, expectedVersion int64) error {
	header, err := sealSourceHeaderValue(s)
	if err != nil {
		return err
	}
	tag, err := q.Exec(ctx, sourceConfigUpdate+` AND book_source_type <> 3`,
		s.UserID, s.ID, s.BookSourceURL, s.BookSourceName, s.BookSourceGroup,
		s.BookSourceType, s.Enabled, s.EnabledExplore, s.Weight,
		s.Charset, s.ConcurrentRate, header, s.LoginURL, s.LoginCheckJS, defaultJSON(s.Rules), expectedVersion)
	if err != nil {
		return sourceEditError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrVersionConflict
	}
	return nil
}

// UpdateVersioned 更新成功后将数据库版本、更新时间和当前健康遥测回读进 s。
func (r *SourceRepository) UpdateVersioned(ctx context.Context, q Querier, s *BookSource, expectedVersion int64) error {
	header, err := sealSourceHeaderValue(s)
	if err != nil {
		return err
	}
	err = q.QueryRow(ctx, sourceConfigUpdate+` AND book_source_type <> 3
		RETURNING version, updated_at, respond_time, failure_count, last_checked_at, last_success_at`,
		s.UserID, s.ID, s.BookSourceURL, s.BookSourceName, s.BookSourceGroup,
		s.BookSourceType, s.Enabled, s.EnabledExplore, s.Weight,
		s.Charset, s.ConcurrentRate, header, s.LoginURL, s.LoginCheckJS, defaultJSON(s.Rules), expectedVersion,
	).Scan(&s.Version, &s.UpdatedAt, &s.RespondTime, &s.FailureCount, &s.LastCheckedAt, &s.LastSuccessAt)
	if err == pgx.ErrNoRows {
		return ErrVersionConflict
	}
	return sourceEditError(err)
}

// DetachOnlineBooksForDelete serializes deletion with source references and
// clears the pair on the owner's online books. The caller must delete the
// source in the same transaction to retain the existing foreign-key actions.
func (r *SourceRepository) DetachOnlineBooksForDelete(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID) error {
	var virtual bool
	err := tx.QueryRow(ctx, `
		SELECT book_source_type = 3 FROM book_sources
		WHERE user_id = $1 AND id = $2 FOR UPDATE NOWAIT`, userID, id).Scan(&virtual)
	if err == pgx.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return sourceDeleteLockError(err)
	}
	if virtual {
		return ErrNotFound
	}

	// TOC publication also locks the source before the book. If a concurrent
	// switch already holds an affected book, fail before waiting on its lock.
	_, err = tx.Exec(ctx, `
		WITH affected AS (
			SELECT id FROM books
			WHERE user_id = $1 AND active_source_id = $2 AND book_type = 'online'
			ORDER BY id FOR UPDATE NOWAIT
		)
		UPDATE books b SET active_source_id = NULL, active_book_url = NULL
		FROM affected
		WHERE b.id = affected.id AND b.user_id = $1 AND b.active_source_id = $2`, userID, id)
	return sourceDeleteLockError(err)
}

func sourceDeleteLockError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return fmt.Errorf("%w: %w", ErrVersionConflict, err)
	}
	return err
}

// Delete 删除一条书源（其 mappings/chapters/overrides 由外键级联清理）。
func (r *SourceRepository) Delete(ctx context.Context, q Querier, userID, id uuid.UUID) error {
	tag, err := q.Exec(ctx, `DELETE FROM book_sources WHERE user_id = $1 AND id = $2`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
