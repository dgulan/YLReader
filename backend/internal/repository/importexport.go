package repository

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/engine/fetcher"
)

// ImportExportRepository 负责 Legado 3.0 书源的导入与导出。
//
// 核心约束：不得用强类型结构体逐层反序列化。导入时以 json.RawMessage
// 保留每一条书源的完整原始 JSON，整段落库到 book_sources.rules，
// 因此顶层与嵌套的未知键都会原样透传；导出时以 rules 为基底，
// 再把数据库关系列按 Legado camelCase 字段名回写。
type ImportExportRepository struct{}

// NewImportExportRepository 构造导入导出仓库。
func NewImportExportRepository() *ImportExportRepository { return &ImportExportRepository{} }

// ImportOptions 控制导入行为。
type ImportOptions struct {
	// Overwrite 决定同 URL 已存在时的处理方式："skip"（默认）或 "update"。
	Overwrite string
	// When non-nil, only these exact source URLs may be overwritten. Empty means none.
	ConfirmedOverwriteURLs map[string]bool
	// DryRun requires an outer transaction that the caller rolls back. Each
	// valid item gets a savepoint so a database error cannot poison the preview.
	DryRun bool
}

// ImportFailure 记录单条导入失败（不中断整批）。
type ImportFailure struct {
	Index   int    `json:"index"`
	URL     string `json:"url,omitempty"`
	Message string `json:"message"`
}

// ImportReport 是导入的统计报告。
type ImportDuplicate struct {
	URL, Name string
}

type ImportReport struct {
	Duplicates []ImportDuplicate
	Total      int             `json:"total"`
	Success    int             `json:"success"`
	Failed     int             `json:"failed"`
	Skipped    int             `json:"skipped"`
	Updated    int             `json:"updated"`
	IDs        []uuid.UUID     `json:"ids"`
	Failures   []ImportFailure `json:"failures,omitempty"`
}

// Import 逐条导入书源。单条非法只计入 Failed 并继续；同 URL 存在时按
// opts.Overwrite（skip 默认 / update）分别统计。返回统计报告。
func (r *ImportExportRepository) Import(ctx context.Context, q Querier, userID uuid.UUID, sources []json.RawMessage, opts ImportOptions) (*ImportReport, error) {
	overwrite := opts.Overwrite
	if overwrite != "update" {
		overwrite = "skip"
	}
	rep := &ImportReport{Total: len(sources), IDs: make([]uuid.UUID, 0, len(sources))}
	srcRepo := NewSourceRepository()
	created := make(map[string]bool)
	duplicated := make(map[string]bool)
	var preview pgx.Tx
	if opts.DryRun {
		var ok bool
		preview, ok = q.(pgx.Tx)
		if !ok {
			return nil, errors.New("source import preview requires a transaction")
		}
		// Serialize per-user dry-run previews so concurrent A->B / B->A
		// savepoint updates cannot deadlock on reverse-ordered row locks.
		if _, err := preview.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, sourceImportPreviewLockKey(userID)); err != nil {
			return nil, fmt.Errorf("lock source import preview: %w", err)
		}
	}

	for i, raw := range sources {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s, err := parseSource(raw, userID)
		if err != nil {
			rep.Failed++
			rep.Failures = append(rep.Failures, ImportFailure{Index: i, Message: err.Error()})
			continue
		}

		itemQuerier := q
		var savepoint pgx.Tx
		if preview != nil {
			savepoint, err = preview.Begin(ctx)
			if err != nil {
				return nil, fmt.Errorf("start source import savepoint for item %d: %w", i, err)
			}
			itemQuerier = savepoint
		}
		itemMode := overwrite
		if opts.ConfirmedOverwriteURLs != nil && !opts.ConfirmedOverwriteURLs[s.BookSourceURL] {
			itemMode = "skip"
		}
		result, itemErr := r.importOne(ctx, itemQuerier, srcRepo, s, itemMode)
		if savepoint != nil {
			if itemErr != nil {
				if err := savepoint.Rollback(ctx); err != nil {
					return nil, fmt.Errorf("roll back source import savepoint for item %d: %w", i, errors.Join(itemErr, err))
				}
			} else if err := savepoint.Commit(ctx); err != nil {
				return nil, fmt.Errorf("release source import savepoint for item %d: %w", i, err)
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if itemErr != nil {
			rep.Failed++
			rep.Failures = append(rep.Failures, ImportFailure{Index: i, URL: s.BookSourceURL, Message: sourceImportWriteMessage(itemErr)})
			continue
		}
		switch result.action {
		case importCreated:
			rep.Success++
			created[s.BookSourceURL] = true
			rep.IDs = append(rep.IDs, result.id)
		case importUpdated:
			rep.Updated++
			rep.IDs = append(rep.IDs, result.id)
		case importSkipped:
			rep.Skipped++
			if !created[s.BookSourceURL] && !duplicated[s.BookSourceURL] {
				rep.Duplicates = append(rep.Duplicates, ImportDuplicate{URL: s.BookSourceURL, Name: result.existingName})
				duplicated[s.BookSourceURL] = true
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return rep, nil
}

func sourceImportPreviewLockKey(userID uuid.UUID) int64 {
	sum := sha256.Sum256([]byte("source-import-preview:" + userID.String()))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// Use the same public messages as the normal API error classification without
// putting database or cryptographic diagnostics in a per-item response.
func sourceImportWriteMessage(err error) string {
	switch {
	case errors.Is(err, ErrInvalidArgument):
		return "invalid request"
	case errors.Is(err, ErrDuplicate), errors.Is(err, ErrVersionConflict):
		return "resource conflict"
	case errors.Is(err, ErrNotFound):
		return "resource not found"
	case errors.Is(err, context.DeadlineExceeded):
		return "source timeout"
	default:
		return "internal error"
	}
}

type importAction uint8

const (
	importCreated importAction = iota
	importUpdated
	importSkipped
)

type importOutcome struct {
	action       importAction
	id           uuid.UUID
	existingName string
}

func (r *ImportExportRepository) importOne(ctx context.Context, q Querier, sources *SourceRepository, s *BookSource, overwrite string) (importOutcome, error) {
	var id uuid.UUID
	var name string
	var version int64
	const lookup = `SELECT id, book_source_name, version FROM book_sources WHERE user_id = $1 AND book_source_url = $2`
	err := q.QueryRow(ctx, lookup, s.UserID, s.BookSourceURL).Scan(&id, &name, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		const conflict = `ON CONFLICT (user_id, book_source_url) DO NOTHING`
		err = sources.create(ctx, q, s, conflict)
		if err == nil {
			return importOutcome{action: importCreated, id: s.ID}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return importOutcome{}, err
		}
		// Read the committed winner in a fresh statement. DO NOTHING keeps the
		// import transaction usable when this item is inside a preview savepoint.
		err = q.QueryRow(ctx, lookup, s.UserID, s.BookSourceURL).Scan(&id, &name, &version)
	}
	if err != nil {
		return importOutcome{}, err
	}
	if overwrite == "update" {
		err := r.updateSource(ctx, q, id, s.UserID, s, version)
		return importOutcome{action: importUpdated, id: id}, err
	}
	return importOutcome{action: importSkipped, existingName: name}, nil
}

// parseSource 把单条原始 JSON 解析为 BookSource（关系列 + 原始 rules）。
func parseSource(raw json.RawMessage, userID uuid.UUID) (*BookSource, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("invalid JSON object: %w", err)
	}
	sourceURL := rawString(obj["bookSourceUrl"])
	if sourceURL == nil || *sourceURL == "" {
		return nil, fmt.Errorf("%w: missing bookSourceUrl", ErrInvalidArgument)
	}
	// 存储契约（schema ck_book_sources_url_scheme）要求 http(s) URL；
	// 非 URL 的 Legado 自定义 bookSourceUrl 直接判为单条非法。
	if !strings.HasPrefix(*sourceURL, "http://") && !strings.HasPrefix(*sourceURL, "https://") {
		return nil, fmt.Errorf("%w: bookSourceUrl %q is not http(s)", ErrInvalidArgument, *sourceURL)
	}
	// Legacy identifiers can contain spaces; keep them, but preflight parseable
	// HTTP URLs without DNS or weakening the runtime fetcher's checks.
	u, parseErr := url.Parse(*sourceURL)
	if parseErr != nil && !strings.ContainsAny(*sourceURL, " \t\r\n") {
		return nil, ErrInvalidArgument
	}
	if parseErr == nil && u.Host != "" {
		if u.User != nil {
			return nil, ErrInvalidArgument
		}
		if port := u.Port(); port != "" {
			n, e := strconv.Atoi(port)
			if e != nil || n < 1 || n > 65535 {
				return nil, ErrInvalidArgument
			}
		} else if strings.HasSuffix(u.Host, ":") {
			return nil, ErrInvalidArgument
		}
		if ip, e := netip.ParseAddr(u.Hostname()); e == nil && fetcher.IsBlockedIP(ip) {
			return nil, fetcher.ErrSSRFBlocked
		}
	}
	name := rawString(obj["bookSourceName"])
	if name == nil || *name == "" {
		name = sourceURL
	}

	// 存储契约收敛：真实 Legado 样本存在超出 schema CHECK 的值
	// （如 bookSourceType=3、respondTime<0），入库时按契约钳制，
	// 但不修改 rules 里的原始值（未知键透传）。
	bsType := rawInt16(obj["bookSourceType"], 0)
	if bsType < 0 || bsType > 2 {
		bsType = 0
	}
	respondTime := rawInt32(obj["respondTime"], 0)
	if respondTime < 0 {
		respondTime = 0
	}

	header := extractHeader(obj)
	if len(header) > MaxSourceHeaderBytes {
		return nil, fmt.Errorf("%w: source header exceeds 64 KiB", ErrInvalidArgument)
	}
	rules := raw
	if _, hasHeader := obj["header"]; hasHeader {
		delete(obj, "header")
		sanitized, err := json.Marshal(obj)
		if err != nil {
			return nil, fmt.Errorf("marshal sanitized rules: %w", err)
		}
		rules = sanitized
	}

	return &BookSource{
		UserID:          userID,
		BookSourceURL:   *sourceURL,
		BookSourceName:  *name,
		BookSourceGroup: stringOr(obj["bookSourceGroup"], "默认"),
		BookSourceType:  bsType,
		Enabled:         rawBool(obj["enabled"], true),
		EnabledExplore:  rawBool(obj["enabledExplore"], true),
		Weight:          rawInt32(obj["weight"], 0),
		RespondTime:     respondTime,
		Charset:         rawString(obj["charset"]),
		ConcurrentRate:  rawString(obj["concurrentRate"]),
		LoginURL:        rawString(obj["loginUrl"]),
		LoginCheckJS:    rawString(obj["loginCheckJs"]),
		Header:          header,
		Rules:           rules, // 整段原始 JSON（已剥离明文 header），未知键透传
	}, nil
}

// updateSource CAS 校验已读取的 id、用户、原 URL 和版本后覆盖书源。
func (r *ImportExportRepository) updateSource(ctx context.Context, q Querier, id, userID uuid.UUID, s *BookSource, expectedVersion int64) error {
	// DEF-SEC-01 / S5-1：overwrite=update 走独立 UPDATE（不经 SourceRepository.Create），
	// 必须在此显式密封 header，否则批量导入的 Cookie/Token 会明文落库。
	s.ID = id
	header, hErr := sealSourceHeaderValue(s)
	if hErr != nil {
		return hErr
	}
	tag, err := q.Exec(ctx, `UPDATE book_sources SET
			book_source_name = $3, book_source_group = $4, book_source_type = $5,
			enabled = $6, enabled_explore = $7, weight = $8, respond_time = $9,
			charset = $10, concurrent_rate = $11, header = $12, login_url = $13,
			login_check_js = $14, rules = $15, updated_at = now()
		WHERE id = $1 AND user_id = $2 AND book_source_url = $16 AND version = $17 AND book_source_type <> 3`,
		id, userID, s.BookSourceName, s.BookSourceGroup, s.BookSourceType,
		s.Enabled, s.EnabledExplore, s.Weight, s.RespondTime,
		s.Charset, s.ConcurrentRate, header, s.LoginURL, s.LoginCheckJS, defaultJSON(s.Rules), s.BookSourceURL, expectedVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrVersionConflict
	}
	return nil
}

// Export 导出书源：以 rules 原始 JSON 为基底，把数据库关系列按 Legado 3.0
// camelCase 字段名回写（关系列权威），未知键原样保留。ids 为空导出全部在线源。
func (r *ImportExportRepository) Export(ctx context.Context, q Querier, userID uuid.UUID, ids []uuid.UUID) ([]json.RawMessage, error) {
	where := "user_id = $1 AND book_source_type <> 3"
	args := []any{userID}
	if len(ids) > 0 {
		where += " AND id = ANY($2)"
		args = append(args, ids)
	}
	rows, err := q.Query(ctx, `SELECT id, user_id, rules, book_source_url, book_source_name, book_source_group,
			book_source_type, enabled, enabled_explore, weight, respond_time,
			charset, concurrent_rate, header, login_url, login_check_js
		FROM book_sources WHERE `+where+`
		ORDER BY book_source_name, book_source_url, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]json.RawMessage, 0, 64)
	for rows.Next() {
		var raw json.RawMessage
		var s BookSource
		if err := rows.Scan(&s.ID, &s.UserID, &raw, &s.BookSourceURL, &s.BookSourceName, &s.BookSourceGroup,
			&s.BookSourceType, &s.Enabled, &s.EnabledExplore, &s.Weight, &s.RespondTime,
			&s.Charset, &s.ConcurrentRate, &s.Header, &s.LoginURL, &s.LoginCheckJS); err != nil {
			return nil, err
		}
		// DEF-SEC-01 / S5-1：Export 是独立读路径（不经 scanSource），必须显式解密；
		// 密文损坏即报错，绝不把 {"__enc": ...} 吐给客户端。
		if err := openSourceHeader(&s); err != nil {
			return nil, fmt.Errorf("export source %s: %w", s.ID, err)
		}
		out = append(out, mergeSource(raw, &s))
	}
	return out, rows.Err()
}

// mergeSource 把关系列回写到原始 JSON 对象（Legado camelCase 键名）。
func mergeSource(raw json.RawMessage, s *BookSource) json.RawMessage {
	obj := map[string]json.RawMessage{}
	if len(raw) > 0 {
		var existing map[string]json.RawMessage
		if json.Unmarshal(raw, &existing) == nil && existing != nil {
			obj = existing
		}
	}
	set := func(k string, v any) {
		if b, err := json.Marshal(v); err == nil {
			obj[k] = b
		}
	}
	set("bookSourceUrl", s.BookSourceURL)
	set("bookSourceName", s.BookSourceName)
	set("bookSourceGroup", s.BookSourceGroup)
	set("bookSourceType", s.BookSourceType)
	set("enabled", s.Enabled)
	set("enabledExplore", s.EnabledExplore)
	set("weight", s.Weight)
	set("respondTime", s.RespondTime)
	set("charset", deref(s.Charset))
	set("concurrentRate", deref(s.ConcurrentRate))
	set("loginUrl", deref(s.LoginURL))
	set("loginCheckJs", deref(s.LoginCheckJS))
	if len(s.Header) > 0 && json.Valid(s.Header) {
		obj["header"] = s.Header
	} else {
		obj["header"] = json.RawMessage(`{}`)
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func rawString(raw json.RawMessage) *string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return &s
	}
	return nil
}

func stringOr(raw json.RawMessage, def string) string {
	if s := rawString(raw); s != nil && *s != "" {
		return *s
	}
	return def
}

func rawBool(raw json.RawMessage, def bool) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return def
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	return def
}

func rawInt32(raw json.RawMessage, def int32) int32 {
	if len(raw) == 0 || string(raw) == "null" {
		return def
	}
	var n int32
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= math.MinInt32 && f <= math.MaxInt32 {
		return int32(f)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32); err == nil {
			return int32(parsed)
		}
	}
	return def
}

func rawInt16(raw json.RawMessage, def int16) int16 {
	n := rawInt32(raw, int32(def))
	if n < math.MinInt16 || n > math.MaxInt16 {
		return def
	}
	return int16(n)
}

// extractHeader 把 Legado 的 header（通常是「字符串里套 JSON」）解析为对象；
// 解析失败回退空对象，绝不阻塞导入。
func extractHeader(obj map[string]json.RawMessage) json.RawMessage {
	raw, ok := obj["header"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if sourceHeaderObject([]byte(s)) {
			return json.RawMessage(s)
		}
		return json.RawMessage(`{}`)
	}
	if sourceHeaderObject(raw) {
		return raw
	}
	return json.RawMessage(`{}`)
}
