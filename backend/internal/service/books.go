package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/html"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

// CreateBookInput 是 POST /books 的领域入参。
type CreateBookInput struct {
	Name     string
	Author   string
	SourceID uuid.UUID
	BookURL  string
	CoverURL *string
}

// BookService 编排书架读写：v_bookshelf 分页、CRUD 与多源合并。
type BookService struct {
	pool             transactionPool
	books            *repository.BookRepository
	mappings         *repository.MappingRepository
	shelf            *repository.BookshelfRepository
	sources          *repository.SourceRepository
	jobs             *repository.JobRepository
	storage          storage.Provider
	log              *slog.Logger
	ft               Fetcher
	sb               *sandbox.Sandbox
	localCovers      bool
	coverCache       *coverCache
	notifyJobs       func()
	searchCoversMu   sync.Mutex
	searchCoverAllow map[searchCoverPermitKey]time.Time
}

type searchCoverPermitKey struct {
	userID   uuid.UUID
	sourceID uuid.UUID
	target   string
}

const (
	searchCoverPermitTTL  = 30 * time.Minute
	maxSearchCoverPermits = 4096
)

// AllowSearchCover records a server-observed search result cover target so
// FetchSearchCover can safely route only verified search covers through the
// fast cover pacing bucket.
func (s *BookService) AllowSearchCover(userID, sourceID uuid.UUID, targetURL string) {
	targetURL = strings.TrimSpace(targetURL)
	if userID == uuid.Nil || sourceID == uuid.Nil || targetURL == "" {
		return
	}
	now := time.Now()
	key := searchCoverPermitKey{userID: userID, sourceID: sourceID, target: targetURL}
	s.searchCoversMu.Lock()
	defer s.searchCoversMu.Unlock()
	if s.searchCoverAllow == nil {
		s.searchCoverAllow = make(map[searchCoverPermitKey]time.Time)
	}
	if _, exists := s.searchCoverAllow[key]; !exists && len(s.searchCoverAllow) >= maxSearchCoverPermits {
		for k, exp := range s.searchCoverAllow {
			if !exp.After(now) {
				delete(s.searchCoverAllow, k)
			}
		}
		if len(s.searchCoverAllow) >= maxSearchCoverPermits {
			var oldestKey searchCoverPermitKey
			var oldestExp time.Time
			for k, exp := range s.searchCoverAllow {
				if oldestExp.IsZero() || exp.Before(oldestExp) {
					oldestKey, oldestExp = k, exp
				}
			}
			delete(s.searchCoverAllow, oldestKey)
		}
	}
	s.searchCoverAllow[key] = now.Add(searchCoverPermitTTL)
}

func (s *BookService) isAllowedFastSearchCover(userID, sourceID uuid.UUID, targetURL string) bool {
	s.searchCoversMu.Lock()
	defer s.searchCoversMu.Unlock()
	if len(s.searchCoverAllow) == 0 {
		return false
	}
	key := searchCoverPermitKey{userID: userID, sourceID: sourceID, target: targetURL}
	exp, ok := s.searchCoverAllow[key]
	if !ok {
		return false
	}
	if !exp.After(time.Now()) {
		delete(s.searchCoverAllow, key)
		return false
	}
	return true
}

// NewBookService 构造书架服务；storage 为 nil 时删除本地书不会清理文件。
func NewBookService(pool *pgxpool.Pool, st storage.Provider, log *slog.Logger) *BookService {
	if log == nil {
		log = slog.Default()
	}
	s := &BookService{
		books:    repository.NewBookRepository(),
		mappings: repository.NewMappingRepository(),
		shelf:    repository.NewBookshelfRepository(),
		sources:  repository.NewSourceRepository(),
		jobs:     repository.NewJobRepository(),
		storage:  st,
		log:      log,
	}
	if pool != nil {
		s.pool = pool
	}
	return s
}

// WithJobNotifier 注入后台任务唤醒函数，用于在本地书同步清理失败时及时触发后台重试。
func (s *BookService) WithJobNotifier(fn func()) *BookService {
	s.notifyJobs = fn
	return s
}

// WithFetcher 注入 SSRF 安全的抓取器与规则沙箱，用于加入书架时补全详情封面。
// 保持与 NewSearchService/NewDebugService 相同的依赖形态；未注入时自动补全静默跳过。
func (s *BookService) WithFetcher(ft Fetcher, sb *sandbox.Sandbox) *BookService {
	s.ft = ft
	s.sb = sb
	return s
}

// ShelfList 单查询 v_bookshelf 分页（返回当前页 + total）。
func (s *BookService) ShelfList(ctx context.Context, userID uuid.UUID, f repository.BookshelfFilter) ([]*repository.BookshelfEntry, int, error) {
	return s.shelf.ListPage(ctx, s.pool, userID, f)
}

// Get 读取书籍详情并附带进度（无进度记录时 Progress 为 0 值）。
func (s *BookService) Get(ctx context.Context, userID, bookID uuid.UUID) (*repository.Book, *repository.ReadingProgress, error) {
	return s.books.GetWithProgress(ctx, s.pool, userID, bookID)
}

// RefreshIntro fills an empty online-book introduction without overwriting an edit or a source switch.
func (s *BookService) RefreshIntro(ctx context.Context, userID, bookID uuid.UUID, version int64) (*repository.Book, *repository.ReadingProgress, error) {
	book, progress, err := s.Get(ctx, userID, bookID)
	if err != nil {
		return nil, nil, err
	}
	if book.Version != version {
		return nil, nil, repository.ErrVersionConflict
	}
	if s.ft == nil || book.BookType != repository.BookTypeOnline || book.ActiveSourceID == nil ||
		book.ActiveBookURL == nil || strings.TrimSpace(derefString(book.Intro)) != "" {
		return book, progress, nil
	}
	src, err := s.sources.Get(ctx, s.pool, userID, *book.ActiveSourceID)
	if err != nil {
		return nil, nil, err
	}
	if !src.Enabled {
		return book, progress, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	intro, err := s.fetchBookIntro(ctx, src, *book.ActiveBookURL)
	if err != nil {
		return nil, nil, err
	}
	if intro == "" {
		return book, progress, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.books.UpdateMeta(ctx, tx, userID, bookID, repository.BookPatch{Intro: &intro}, version); err != nil {
		return nil, nil, err
	}
	// Fetching the introduction may overlap a chapter read that resolves a
	// deferred progress offset without touching the book metadata version.
	updated, latestProgress, err := s.books.GetWithProgress(ctx, tx, userID, bookID)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return updated, latestProgress, nil
}

// Create 加入书架：先查后写（严禁依赖 23505 后在同一事务内挽救，PostgreSQL 会把事务置为 aborted）。
//
//   - 分支 B（书不存在）：创建 books + 初始 active 映射，返回 201；
//   - 分支 A（书已存在）：只追加 pending 备用映射，绝不篡改 active_source_id，返回 200。
func (s *BookService) Create(ctx context.Context, userID uuid.UUID, in CreateBookInput) (*repository.Book, int, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, 0, fmt.Errorf("%w: name is required", repository.ErrInvalidArgument)
	}
	bookURL := strings.TrimSpace(in.BookURL)
	if err := validateHTTPURL(bookURL); err != nil {
		return nil, 0, err
	}
	src, err := s.sources.Get(ctx, s.pool, userID, in.SourceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, 0, fmt.Errorf("%w: source not found", repository.ErrInvalidArgument)
		}
		return nil, 0, err
	}
	if !src.Enabled {
		return nil, 0, fmt.Errorf("%w: source disabled", repository.ErrInvalidArgument)
	}

	if src.BookSourceType == 3 {
		return nil, 0, fmt.Errorf("%w: local source cannot be used for online books", repository.ErrInvalidArgument)
	}

	// 入参未带封面时回源到书源详情页抓取真实封面；抓取失败不阻断加书，
	// 前端会回退显示文字书封。抓取放在事务之前，避免网络请求长时间占用连接。
	in.Name = name
	in.Author = strings.TrimSpace(in.Author)
	in.BookURL = bookURL

	add := onlineBookAdd{CreateBookInput: in, recovering: make(map[uuid.UUID]bool)}
	cover := normalizeCoverURL(derefString(in.CoverURL), bookURL)
	if cover == nil && s.ft != nil {
		// An already covered book can be merged atomically without fetching
		// an image we cannot use. Never hold the transaction over a fetch.
		book, status, err := s.addOnlineBookWithRetry(ctx, userID, add, nil, true)
		if !errors.Is(err, errAddNeedsCoverLookup) {
			return book, status, err
		}
		cover = s.fetchBookCover(ctx, src, bookURL)
	}

	return s.addOnlineBookWithRetry(ctx, userID, add, cover, false)
}

var (
	errAddNeedsCoverLookup = errors.New("book add needs cover lookup outside transaction")
	errBookIdentityChanged = errors.New("book normalized identity changed while awaiting lock")
)

// One Create may use multiple transactions for a cover lookup or retries.
// Remember recovery by ID: the same normalized name can resolve to a different
// book after a concurrent rename.
type onlineBookAdd struct {
	CreateBookInput
	recovering map[uuid.UUID]bool
}

func (a onlineBookAdd) observe(book *repository.Book) {
	if book.ActiveSourceID == nil {
		a.recovering[book.ID] = true
	}
}

func (s *BookService) addOnlineBookWithRetry(ctx context.Context, userID uuid.UUID, in onlineBookAdd, cover *string, existingCoverOnly bool) (*repository.Book, int, error) {
	const maxAttempts = 3
	for attempt := 0; attempt < maxAttempts; attempt++ {
		book, status, err := s.addOnlineBook(ctx, userID, in, cover, existingCoverOnly)
		if err == nil {
			return book, status, nil
		}
		if errors.Is(err, errBookIdentityChanged) {
			continue
		}
		var conflict *pgconn.PgError
		if !existingCoverOnly && errors.Is(err, repository.ErrDuplicate) && errors.As(err, &conflict) &&
			conflict.Code == "23505" && conflict.ConstraintName == "uq_books_user_name_author" {
			// A competing add committed after our lookup. The failed
			// transaction has rolled back; retry to attach the mapping.
			continue
		}
		return nil, 0, err
	}
	return nil, 0, fmt.Errorf("%w: concurrent book identity change", repository.ErrVersionConflict)
}

func (s *BookService) lockEnabledOnlineSource(ctx context.Context, tx pgx.Tx, userID, sourceID uuid.UUID) (*repository.BookSource, error) {
	src, err := s.sources.GetForShare(ctx, tx, userID, sourceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, fmt.Errorf("%w: source not found", repository.ErrInvalidArgument)
		}
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source disabled", repository.ErrInvalidArgument)
	}
	if src.BookSourceType == 3 {
		return nil, fmt.Errorf("%w: local source cannot be used for online books", repository.ErrInvalidArgument)
	}
	return src, nil
}

func (s *BookService) addOnlineBook(ctx context.Context, userID uuid.UUID, in onlineBookAdd, cover *string, existingCoverOnly bool) (*repository.Book, int, error) {
	normName := textnorm.NormalizeBook(in.Name)
	normAuthor := textnorm.NormalizeAuthor(in.Author)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := s.books.FindByNormalized(ctx, tx, userID, normName, normAuthor)
	switch {
	case err == nil:
		if existing.BookType != repository.BookTypeOnline {
			return nil, 0, fmt.Errorf("%w: local book with same title and author already exists", repository.ErrDuplicate)
		}
		in.observe(existing)
		// Lock source before book (matching MappingService.Switch) so concurrent
		// source deletion, mapping adds, and needs_source merges serialize cleanly.
		if _, srcErr := s.lockEnabledOnlineSource(ctx, tx, userID, in.SourceID); srcErr != nil {
			return nil, 0, srcErr
		}
		if err := s.books.Lock(ctx, tx, userID, existing.ID); err != nil {
			return nil, 0, err
		}
		existing, err = s.books.Get(ctx, tx, userID, existing.ID)
		if err != nil {
			return nil, 0, err
		}
		in.observe(existing)
		if existing.NormalizedName != normName || existing.NormalizedAuthor != normAuthor {
			return nil, 0, errBookIdentityChanged
		}
		if existing.BookType != repository.BookTypeOnline {
			return nil, 0, fmt.Errorf("%w: local book with same title and author already exists", repository.ErrDuplicate)
		}
		if in.recovering[existing.ID] {
			count, matched, cerr := s.mappings.CountBySource(ctx, tx, userID, existing.ID, in.SourceID, in.BookURL)
			if cerr != nil {
				return nil, 0, cerr
			}
			if count > 1 || (count == 1 && !matched) {
				return nil, 0, fmt.Errorf("%w: target source already has a different bound book URL", repository.ErrDuplicate)
			}
		}
		if existingCoverOnly && existing.CoverURL == nil {
			return nil, 0, errAddNeedsCoverLookup
		}
		// 已存在的书若一直没有封面，用本次抓到的详情封面补全（不覆盖自定义封面）。
		if existing.CoverURL == nil && cover != nil {
			if uerr := s.books.UpdateCover(ctx, tx, userID, existing.ID, *cover); uerr != nil {
				return nil, 0, uerr
			}
			// Read back the row in this transaction: a cover update also
			// changes the server-managed version and updated_at.
			existing, err = s.books.Get(ctx, tx, userID, existing.ID)
			if err != nil {
				return nil, 0, err
			}
		}
		m := &repository.BookSourceMapping{
			BookID:     existing.ID,
			SourceID:   in.SourceID,
			BookURL:    in.BookURL,
			SyncStatus: repository.MappingStatusPending,
		}
		if uerr := s.mappings.UpsertStandby(ctx, tx, userID, m); uerr != nil {
			return nil, 0, uerr
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return nil, 0, cerr
		}
		return existing, 200, nil

	case errors.Is(err, repository.ErrNotFound):
		if existingCoverOnly {
			return nil, 0, errAddNeedsCoverLookup
		}
		// Re-lock and re-verify source ownership/enabled state inside the write
		// transaction (matching the existing-book branch) so a concurrent disable
		// or delete during cover lookup cannot commit a book pointing at it (A-NEW-36).
		if _, srcErr := s.lockEnabledOnlineSource(ctx, tx, userID, in.SourceID); srcErr != nil {
			return nil, 0, srcErr
		}
		b := &repository.Book{
			UserID:           userID,
			BookType:         repository.BookTypeOnline,
			NormalizedName:   normName,
			NormalizedAuthor: normAuthor,
			Name:             in.Name,
			Author:           in.Author,
			CoverURL:         cover,
			Status:           repository.BookStatusUnknown,
			ActiveSourceID:   &in.SourceID,
			ActiveBookURL:    &in.BookURL,
		}
		if cerr := s.books.Create(ctx, tx, b); cerr != nil {
			return nil, 0, cerr
		}
		m := &repository.BookSourceMapping{
			BookID:     b.ID,
			SourceID:   in.SourceID,
			BookURL:    in.BookURL,
			SyncStatus: repository.MappingStatusActive,
		}
		if uerr := s.mappings.Upsert(ctx, tx, userID, m); uerr != nil {
			return nil, 0, uerr
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return nil, 0, cerr
		}
		return b, 201, nil

	default:
		return nil, 0, err
	}
}

// Update 乐观锁更新书籍元数据（version 由触发器维护，SQL 中绝不 SET version）。
func (s *BookService) Update(ctx context.Context, userID, bookID uuid.UUID, patch repository.BookPatch, expectedVersion int64) (*repository.Book, error) {
	if patch.Name != nil {
		value := strings.TrimSpace(*patch.Name)
		if value == "" {
			return nil, fmt.Errorf("%w: name cannot be blank", repository.ErrInvalidArgument)
		}
		patch.Name = &value
	}
	if patch.Author != nil {
		value := strings.TrimSpace(*patch.Author)
		patch.Author = &value
	}
	if patch.Status != nil {
		switch *patch.Status {
		case repository.BookStatusUnknown, repository.BookStatusSerializing, repository.BookStatusCompleted, repository.BookStatusPaused:
		default:
			return nil, fmt.Errorf("%w: invalid book status", repository.ErrInvalidArgument)
		}
	}
	return s.books.UpdateMeta(ctx, s.pool, userID, bookID, patch, expectedVersion)
}

// Delete 删除书籍（不存在返回 ErrNotFound → 404）。
// 本地书在删除事务内持久化一条幂等文件清理任务；提交后先同步尝试一次，
// 若因 I/O 错误、超时或进程中断未能完成，由后台 Worker 自动重试，并在备份前给出明确诊断。
func (s *BookService) Delete(ctx context.Context, userID, bookID uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := s.books.Lock(ctx, tx, userID, bookID); err != nil {
		return err
	}
	book, err := s.books.Get(ctx, tx, userID, bookID)
	if err != nil {
		return err
	}
	if err := s.books.Delete(ctx, tx, userID, bookID); err != nil {
		return err
	}
	var cleanupJob *repository.Job
	prefix := "local/" + bookID.String() + "/"
	if book.BookType == repository.BookTypeLocal {
		raw, merr := json.Marshal(map[string]any{
			"op":      repository.LocalBookCleanupOp,
			"book_id": bookID.String(),
			"prefix":  prefix,
		})
		if merr != nil {
			return merr
		}
		cleanupJob, err = s.jobs.Create(ctx, tx, userID, "full_cache", raw)
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	if cleanupJob != nil {
		s.tryImmediateLocalCleanup(bookID, prefix, cleanupJob.ID)
	}
	return nil
}

func (s *BookService) tryImmediateLocalCleanup(bookID uuid.UUID, prefix string, jobID uuid.UUID) {
	if s.storage == nil {
		if s.notifyJobs != nil {
			s.notifyJobs()
		}
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	claimed, err := s.jobs.ClaimByID(cleanupCtx, s.pool, jobID, "book-delete:"+uuid.NewString(), repository.DefaultJobLeaseTTL)
	if err != nil {
		if s.notifyJobs != nil {
			s.notifyJobs()
		}
		return
	}
	claim := repository.JobClaim{ID: claimed.ID, WorkerID: *claimed.WorkerID, Attempts: claimed.Attempts}
	if derr := s.storage.DeletePrefix(cleanupCtx, prefix); derr != nil {
		s.log.Warn("delete local book files failed; cleanup job requeued", "book_id", bookID, "job_id", jobID, "err", derr)
		if rerr := s.jobs.RequeueCleanup(cleanupCtx, s.pool, claim.ID, "storage_cleanup_pending", "local book file cleanup pending retry", 30*time.Second, claim); rerr != nil {
			s.log.Warn("requeue local book cleanup job failed", "book_id", bookID, "job_id", jobID, "err", rerr)
		}
		if s.notifyJobs != nil {
			s.notifyJobs()
		}
		return
	}
	if merr := s.jobs.MarkSucceeded(cleanupCtx, s.pool, claim.ID, 100, map[string]any{"book_id": bookID.String(), "prefix": prefix}, claim); merr != nil {
		s.log.Warn("mark local book cleanup succeeded failed", "book_id", bookID, "job_id", jobID, "err", merr)
	}
}

// validateHTTPURL 校验 http(s) 绝对 URL（与备份引用校验对齐，要求 Hostname 非空且端口合法）。
func validateHTTPURL(raw string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: invalid http(s) url", repository.ErrInvalidArgument)
	}
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%w: invalid http(s) url", repository.ErrInvalidArgument)
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%w: invalid http(s) url", repository.ErrInvalidArgument)
	}
	return nil
}

// parseBookInfoCoverRule 读取书源详情页的封面规则：
// 优先结构化 bookInfo.coverUrl，其次扁平 ruleBookInfoCoverUrl 与 ruleBookInfo.coverUrl。
func parseBookInfoCoverRule(raw json.RawMessage) string {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	return firstNonEmpty(
		nestedText(obj, "bookInfo", "coverUrl"),
		nestedText(obj, "bookInfo", "coverURL"),
		rawText(obj, "ruleBookInfoCoverUrl"),
		rawText(obj, "ruleBookInfoCoverURL"),
		nestedText(obj, "ruleBookInfo", "coverUrl"),
		nestedText(obj, "ruleBookInfo", "coverURL"),
	)
}

// fetchBookCover 在加入书架时抓取书源详情页并解析封面规则；规则缺失或未命中时
// 回退到 og:image / 常见封面节点的通用提取。任何失败都返回 nil，由前端回退到文字书封。
func (s *BookService) fetchBookCover(ctx context.Context, src *repository.BookSource, bookURL string) *string {
	if s.ft == nil {
		return nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fetchCtx = sourceFetchContext(fetchCtx, src)
	fetchCtx = fetcher.WithResponseCharset(fetchCtx, derefString(src.Charset))
	resp, base, err := s.fetchBookDetail(fetchCtx, src, bookURL)
	if err != nil {
		return nil
	}
	return coverFromDetail(fetchCtx, src.Rules, resp.Body, base, s.sb)
}

// coverFromDetail evaluates the declared cover rule, then the existing HTML
// fallback, against an already obtained detail response.
func coverFromDetail(ctx context.Context, rules json.RawMessage, body []byte, base string, sb *sandbox.Sandbox) *string {
	if rule := strings.TrimSpace(parseBookInfoCoverRule(rules)); rule != "" {
		engine := parser.New(sb)
		engine.SetVariable("baseUrl", base)
		if raw, err := engine.Eval(ctx, rule, string(body)); err == nil {
			if cover := firstCoverRuleURL(raw, base); cover != nil {
				return cover
			}
		}
	}
	return extractBookCover(body, base)
}

func (s *BookService) fetchBookDetail(ctx context.Context, src *repository.BookSource, bookURL string) (*fetcher.Response, string, error) {
	detailURL := resolveURL(src.BookSourceURL, bookURL)
	if err := validateHTTPURL(detailURL); err != nil {
		return nil, "", err
	}
	headers := scopeHeadersForTarget(src.BookSourceURL, detailURL, parseSourceHeaders(src.Header))
	resp, err := s.ft.Get(ctx, detailURL, headers)
	if err != nil {
		return nil, "", err
	}
	if resp == nil || resp.StatusCode >= 400 {
		return nil, "", fetcher.ErrUpstreamError
	}
	return resp, firstNonEmpty(strings.TrimSpace(resp.FinalURL), detailURL), nil
}

func (s *BookService) fetchBookIntro(ctx context.Context, src *repository.BookSource, bookURL string) (string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(src.Rules, &fields) != nil {
		return "", nil
	}
	rule := firstNonEmpty(nestedText(fields, "bookInfo", "intro"), rawText(fields, "ruleBookInfoIntro"), nestedText(fields, "ruleBookInfo", "intro"))
	if strings.TrimSpace(rule) == "" {
		return "", nil
	}
	ctx = sourceFetchContext(ctx, src)
	ctx = fetcher.WithResponseCharset(ctx, derefString(src.Charset))
	resp, base, err := s.fetchBookDetail(ctx, src, bookURL)
	if err != nil {
		return "", err
	}
	engine := parser.New(s.sb)
	engine.SetVariable("baseUrl", base)
	intro, err := engine.Eval(ctx, rule, string(resp.Body))
	return strings.TrimSpace(intro), err
}

func extractBookCover(body []byte, base string) *string {
	tokenizer := html.NewTokenizer(strings.NewReader(string(body)))
	var marked, first *string
	templateDepth := 0
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		tag := tokenizer.Token()
		if tag.Data == "template" {
			switch kind {
			case html.StartTagToken:
				templateDepth++
			case html.EndTagToken:
				if templateDepth > 0 {
					templateDepth--
				}
			}
			continue
		}
		if templateDepth > 0 || kind == html.EndTagToken {
			continue
		}
		attrs := make(map[string]string, len(tag.Attr))
		for _, attr := range tag.Attr {
			attrs[attr.Key] = attr.Val
		}
		switch tag.Data {
		case "meta":
			switch strings.ToLower(strings.TrimSpace(firstNonEmpty(attrs["property"], attrs["name"]))) {
			case "og:image", "og:image:url", "og:image:secure_url", "twitter:image":
				if cover := normalizeCoverURL(attrs["content"], base); cover != nil {
					return cover
				}
			}
		case "img":
			if marked != nil {
				continue
			}
			var cover *string
			for _, k := range []string{"data-src", "data-original", "data-lazy-src", "src"} {
				cover = normalizeCoverURL(attrs[k], base)
				if cover != nil {
					break
				}
			}
			if cover == nil {
				continue
			}
			if first == nil {
				first = cover
			}
			label := strings.ToLower(attrs["class"] + " " + attrs["id"])
			if strings.Contains(label, "cover") || strings.Contains(label, "bookimg") || strings.Contains(label, "book-img") {
				marked = cover
			}
		}
	}
	if marked != nil {
		return marked
	}
	return first
}

// maxCoverProxyBytes 限制封面代理返回的字节数，避免恶意图床耗尽内存。
const maxCoverProxyBytes = 8 << 20

// coverContentTypes 仅允许栅格图片；拒绝 image/svg+xml 等可在同源执行脚本的类型。
var coverContentTypes = map[string]bool{
	"image/jpeg": true, "image/jpg": true, "image/png": true, "image/gif": true,
	"image/webp": true, "image/avif": true, "image/bmp": true,
	"image/x-icon": true, "image/vnd.microsoft.icon": true,
}

// coverExtensionForMediaType derives a storage-safe suffix from the shared
// raster whitelist, never from an untrusted EPUB href or filename.
func coverExtensionForMediaType(mediaType string) (string, bool) {
	if !coverContentTypes[mediaType] {
		return "", false
	}
	switch mediaType {
	case "image/jpeg", "image/jpg":
		return "jpg", true
	case "image/x-icon", "image/vnd.microsoft.icon":
		return "ico", true
	default:
		return strings.TrimPrefix(mediaType, "image/"), true
	}
}

// WithImportedCovers enables authenticated cover reads from the v2 local store.
func (s *BookService) WithImportedCovers(enabled bool) *BookService {
	s.localCovers = enabled
	return s
}

func (s *BookService) fetchImportedCover(ctx context.Context, bookID uuid.UUID) ([]byte, string, error) {
	if s.storage == nil {
		return nil, "", repository.ErrNotFound
	}
	for _, ext := range [...]string{"jpg", "jpeg", "png", "gif", "webp", "avif", "bmp", "ico"} {
		r, err := s.storage.Get(ctx, fmt.Sprintf("local/%s/cover.%s", bookID, ext))
		if err != nil {
			continue
		}
		v, err := io.ReadAll(io.LimitReader(r, maxCoverProxyBytes+1))
		closeErr := r.Close()
		if err != nil || closeErr != nil || len(v) == 0 || len(v) > maxCoverProxyBytes {
			return nil, "", repository.ErrNotFound
		}
		t := coverMediaType(v)
		if !coverContentTypes[t] {
			return nil, "", repository.ErrNotFound
		}
		return v, t, nil
	}
	return nil, "", repository.ErrNotFound
}

func coverMediaType(body []byte) string {
	t := http.DetectContentType(body)
	if t == "application/octet-stream" && len(body) >= 16 &&
		string(body[4:8]) == "ftyp" && (string(body[8:12]) == "avif" || string(body[8:12]) == "avis") {
		return "image/avif"
	}
	return t
}

func coverProxyHeaders(origin, base, target string) http.Header {
	headers := http.Header{
		"User-Agent": {"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36"},
		"Accept":     {"image/*"},
	}
	for _, candidate := range []string{origin, base, target} {
		if ValidateSourceURL(candidate) == nil {
			referer, _ := url.Parse(candidate)
			headers.Set("Referer", (&url.URL{Scheme: referer.Scheme, Host: referer.Host, Path: "/"}).String())
			break
		}
	}
	return headers
}

// FetchCover 以服务端身份代理抓取书籍封面，供同源 <img> 加载以规避第三方图床防盗链。
// 只读取当前用户自己的书；外链必须通过 URL/私网预检，抓取走 SSRF 安全的 fetcher。
func (s *BookService) FetchCover(ctx context.Context, userID, bookID uuid.UUID) ([]byte, string, error) {
	if s.ft == nil && !s.localCovers {
		return nil, "", repository.ErrNotFound
	}
	b, err := s.books.Get(ctx, s.pool, userID, bookID)
	if err != nil {
		return nil, "", err
	}
	target, origin, base, src, err := s.coverTarget(ctx, userID, b)
	if err != nil {
		return nil, "", err
	}
	if target == "" && s.localCovers && b.BookType == repository.BookTypeLocal {
		return s.fetchImportedCover(ctx, bookID)
	}
	if target == "" || s.ft == nil {
		return nil, "", repository.ErrNotFound
	}
	headers := coverProxyHeaders(origin, base, target)

	fetch := func(work context.Context) ([]byte, string, error) {
		return s.fetchRemoteCover(fetcher.WithCoverImageRequest(work), target, headers)
	}
	if s.coverCache == nil || (src != nil && !src.Enabled) {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return fetch(work)
	}
	fields := []string{"cover-jpeg-png-v1", target, base, origin,
		headers.Get("Referer"), headers.Get("User-Agent"), headers.Get("Accept")}
	if src != nil {
		fields = append(fields, src.ID.String(), strconv.FormatInt(src.Version, 10), string(src.Header), derefString(src.ConcurrentRate))
	}
	key := coverCacheKey(userID, bookID, fields)
	stillCurrent := func(work context.Context) bool {
		current, e := s.books.Get(work, s.pool, userID, bookID)
		if e != nil {
			return false
		}
		u, o, ba, cs, e := s.coverTarget(work, userID, current)
		if e != nil || u != target || o != origin || ba != base || (cs == nil) != (src == nil) {
			return false
		}
		return cs == nil || (cs.Enabled && cs.ID == src.ID && cs.Version == src.Version)
	}
	data, ct, e := s.coverCache.get(ctx, key, func(work context.Context) ([]byte, string, error) {
		data, ct, e := fetch(work)
		if e != nil {
			return nil, "", e
		}
		if !stillCurrent(work) {
			return nil, "", repository.ErrNotFound
		}
		return data, ct, nil
	})
	if e != nil {
		return nil, "", e
	}
	if !stillCurrent(ctx) {
		return nil, "", repository.ErrNotFound
	}
	return data, ct, nil
}

func resolveSearchCoverTarget(src *repository.BookSource, rawURL, rawBookURL string) (target, origin, base string, ok bool) {
	if src == nil || !src.Enabled {
		return "", "", "", false
	}
	origin = src.BookSourceURL
	base = origin
	if trimmed := strings.TrimSpace(rawBookURL); trimmed != "" && len(trimmed) <= 2048 &&
		validateHTTPURL(trimmed) == nil && ValidateSourceURL(trimmed) == nil {
		base = trimmed
	}
	u := normalizeCoverURL(rawURL, base)
	if u == nil || ValidateSourceURL(*u) != nil {
		return "", "", "", false
	}
	return *u, origin, base, true
}

// FetchSearchCover 为搜索结果页提供受控同源封面预览代理，规避 HTTPS 混合内容拦截与外站防盗链。
// 仅允许当前用户已启用的书源调用，复用 SSRF 安全 fetcher、安全 Header 与封面缓存，绝不透传源站 Cookie/Authorization。
func (s *BookService) FetchSearchCover(ctx context.Context, userID, sourceID uuid.UUID, rawURL, rawBookURL string) ([]byte, string, error) {
	if s.ft == nil || s.pool == nil || s.sources == nil {
		return nil, "", repository.ErrNotFound
	}
	src, err := s.sources.Get(ctx, s.pool, userID, sourceID)
	if err != nil {
		return nil, "", err
	}
	target, origin, base, ok := resolveSearchCoverTarget(src, rawURL, rawBookURL)
	if !ok {
		return nil, "", repository.ErrNotFound
	}
	headers := coverProxyHeaders(origin, base, target)
	fastBucket := s.isAllowedFastSearchCover(userID, sourceID, target)
	fetch := func(work context.Context) ([]byte, string, error) {
		if fastBucket {
			return s.fetchRemoteCover(fetcher.WithCoverImageRequest(work), target, headers)
		}
		return s.fetchRemoteCover(sourceFetchContext(work, src), target, headers)
	}
	if s.coverCache == nil {
		work, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return fetch(work)
	}
	fields := []string{"search-cover-v1", target, base, origin,
		headers.Get("Referer"), headers.Get("User-Agent"), headers.Get("Accept"),
		src.ID.String(), strconv.FormatInt(src.Version, 10), string(src.Header), derefString(src.ConcurrentRate)}
	key := coverCacheKey(userID, uuid.Nil, fields)
	stillCurrent := func(work context.Context) bool {
		cs, e := s.sources.Get(work, s.pool, userID, sourceID)
		return e == nil && cs.Enabled && cs.Version == src.Version
	}
	data, ct, e := s.coverCache.get(ctx, key, func(work context.Context) ([]byte, string, error) {
		data, ct, e := fetch(work)
		if e != nil {
			return nil, "", e
		}
		if !stillCurrent(work) {
			return nil, "", repository.ErrNotFound
		}
		return data, ct, nil
	})
	if e != nil {
		return nil, "", e
	}
	if !stillCurrent(ctx) {
		return nil, "", repository.ErrNotFound
	}
	return data, ct, nil
}

func (s *BookService) coverTarget(ctx context.Context, userID uuid.UUID, b *repository.Book) (target, origin, base string, src *repository.BookSource, err error) {
	if b.ActiveSourceID != nil {
		src, err = s.sources.Get(ctx, s.pool, userID, *b.ActiveSourceID)
		if err == nil {
			origin = src.BookSourceURL
		} else if s.coverCache != nil {
			return "", "", "", nil, err
		}
	}
	base = origin
	if b.ActiveBookURL != nil && validateHTTPURL(*b.ActiveBookURL) == nil {
		base = *b.ActiveBookURL
	}
	u := normalizeCoverURL(derefString(b.CustomCoverURL), base)
	if u == nil {
		u = normalizeCoverURL(derefString(b.CoverURL), base)
	}
	if u != nil && ValidateSourceURL(*u) == nil {
		target = *u
	}
	return target, origin, base, src, nil
}

func (s *BookService) fetchRemoteCover(ctx context.Context, target string, headers http.Header) ([]byte, string, error) {
	fetch := func(h http.Header) (*fetcher.Response, error) {
		if images, ok := s.ft.(interface {
			GetImage(context.Context, string, http.Header, int64) (*fetcher.Response, error)
		}); ok {
			return images.GetImage(ctx, target, h, maxCoverProxyBytes)
		}
		return s.ft.Get(ctx, target, h)
	}
	resp, err := fetch(headers)
	// Some CDNs reject a cross-site Referer but permit an anonymous image
	// request. Retry only an actual 403/404 response, within the same budget;
	// retain all other safe proxy headers and never retry an error (e.g. SSRF).
	if err == nil && resp != nil && headers.Get("Referer") != "" && ctx.Err() == nil &&
		(resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) {
		retryHeaders := headers.Clone()
		retryHeaders.Del("Referer")
		resp, err = fetch(retryHeaders)
	}

	if err != nil || resp == nil || resp.StatusCode != http.StatusOK || len(resp.Body) == 0 || len(resp.Body) > maxCoverProxyBytes {
		return nil, "", repository.ErrNotFound
	}
	contentType := coverMediaType(resp.Body)
	if !coverContentTypes[contentType] {
		return nil, "", repository.ErrNotFound
	}
	return resp.Body, contentType, nil
}

// firstCoverRuleURL maintains rule result order while filtering each candidate.
func firstCoverRuleURL(raw, base string) *string {
	for candidate := range strings.SplitSeq(raw, "\n") {
		if cover := normalizeCoverURL(candidate, base); cover != nil {
			return cover
		}
	}
	return nil
}

// normalizeCoverURL 规范化详情页封面：过滤占位/内联值，把相对路径与协议相对
// URL（//host/x.jpg）按详情页真实地址补全为 http(s) 绝对地址。
func normalizeCoverURL(raw, base string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return nil
	}
	switch strings.ToLower(raw) {
	case "null", "undefined", "none", "about:blank":
		return nil
	}
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		return nil
	}
	if strings.HasPrefix(raw, "//") {
		if u, err := url.Parse(base); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			raw = u.Scheme + ":" + raw
		}
	}
	resolved := resolveURL(base, raw)
	if len(resolved) > 2048 || ValidateSourceURL(resolved) != nil {
		return nil
	}
	u, _ := url.Parse(resolved)
	path := strings.ToLower(u.Path)
	filename := path[strings.LastIndex(path, "/")+1:]
	switch filename {
	case "nocover.jpg", "no-cover.jpg", "nocover.png", "no-cover.png", "noimage.jpg", "no-image.png", "cover-placeholder.png", "placeholder.gif", "spacer.gif", "blank.gif":
		return nil
	}
	return &resolved
}
