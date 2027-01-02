package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
	"yreader/backend/internal/engine/replacebudget"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
)

// 正文抓取预算与缓存策略。
const (
	maxContentPages      = 20
	maxContentTotalBytes = 16 << 20
	contentBudget        = 10 * time.Second
	paginatedBudget      = 60 * time.Second
	contentPageDelay     = 150 * time.Millisecond
	contentCacheTTL      = 7 * 24 * time.Hour
	contentCachePrefix   = "yreader:cache:content"
	contentPreviewMax    = 0 // 正文不截断；此处仅为对齐契约保留语义位
)

var errContentLocalDependency = errors.New("content: local dependency failed")

// ChapterContentView 是 /content 的服务层返回（Chapter 为活跃源逻辑章节）。
type ChapterContentView struct {
	SourceVersion         int64
	Override              *repository.ChapterSourceOverride
	BookID                uuid.UUID
	SourceID              uuid.UUID
	Chapter               *repository.Chapter
	Content               string
	Cached                bool
	WordCount             int
	AppliedReplaceRuleIDs []uuid.UUID
	TraceID               string
	IsOverridden          bool
	PrevChapterIndex      *int32
	NextChapterIndex      *int32
	offsetSource          *repository.BookSource
}

// cachedPayload 是写入 Redis 的正文缓存结构。
type cachedPayload struct {
	TargetURL             string      `json:"target_url"`
	RulesFingerprint      string      `json:"rules_fingerprint"`
	ResponseCharset       *string     `json:"response_charset,omitempty"`
	CatalogNextSHA256     *string     `json:"catalog_next_sha256,omitempty"`
	Content               string      `json:"content"`
	WordCount             int         `json:"word_count"`
	AppliedReplaceRuleIDs []uuid.UUID `json:"applied_replace_rule_ids"`
	SourceID              uuid.UUID   `json:"source_id"`
	TraceID               string      `json:"trace_id"`
}

// ContentService 编排正文读取：覆盖路由 → 缓存 → 抓取 → 净化 → 前后章。
type ContentService struct {
	pool      transactionPool
	books     *repository.BookRepository
	chapters  *repository.ChapterRepository
	sources   *repository.SourceRepository
	overrides *repository.OverrideRepository
	rules     *repository.ReplaceRuleRepository
	ft        Fetcher
	sb        *sandbox.Sandbox
	cache     cache.Cache
	storage   storage.Provider
	health    *SourceHealthService
	log       *slog.Logger
}

// NewContentService 构造正文服务；cache 可为 nil（表示禁用缓存）。
func NewContentService(pool *pgxpool.Pool, ft Fetcher, sb *sandbox.Sandbox, c cache.Cache, st storage.Provider, log *slog.Logger) *ContentService {
	if log == nil {
		log = slog.Default()
	}
	return &ContentService{
		pool:      pool,
		books:     repository.NewBookRepository(),
		chapters:  repository.NewChapterRepository(),
		sources:   repository.NewSourceRepository(),
		overrides: repository.NewOverrideRepository(),
		rules:     repository.NewReplaceRuleRepository(),
		ft:        ft,
		sb:        sb,
		cache:     c,
		storage:   st,
		health:    NewSourceHealthService(pool, log),
		log:       log,
	}
}

// WithHealth 注入自定义书源健康度服务（测试用）。
func (s *ContentService) WithHealth(h *SourceHealthService) *ContentService {
	s.health = h
	return s
}

// Get 读取章节正文。chapterIndex 与 chapterID 必须且只能提供一个（由 handler 校验）。
func (s *ContentService) get(ctx context.Context, userID, bookID uuid.UUID, chapterIndex *int, chapterID *int64, book *repository.Book, refresh bool) (*ChapterContentView, error) {
	var err error
	if book.ActiveSourceID == nil {
		return nil, ErrNoMatchingSource
	}
	activeSourceID := *book.ActiveSourceID

	// 逻辑章节元数据永远取自活跃源，保证目录高亮/标题/翻页位点一致。
	var chapter *repository.Chapter
	switch {
	case chapterID != nil:
		chapter, err = s.chapters.GetByID(ctx, s.pool, userID, bookID, *chapterID, activeSourceID)
	default:
		// PostgreSQL chapter indexes are int4. A larger request cannot identify
		// a stored chapter and must not narrow to a different index.
		if *chapterIndex > math.MaxInt32 {
			return nil, repository.ErrNotFound
		}
		chapter, err = s.chapters.GetByIndex(ctx, s.pool, userID, bookID, activeSourceID, int32(*chapterIndex))
	}
	if err != nil {
		return nil, err
	}
	if chapter.IsVolume || chapter.ChapterIndex == nil {
		return nil, fmt.Errorf("%w: volume rows have no content", repository.ErrInvalidArgument)
	}
	curIndex := *chapter.ChapterIndex

	// 本地书：直接读对象存储，严禁走 fetcher / parser / Redis（虚拟源没有解析规则）。
	if book.BookType == repository.BookTypeLocal {
		return s.getLocalContent(ctx, userID, book, chapter)
	}

	// 单章覆盖路由：命中 active 覆盖则正文改走覆盖源，但 chapter 仍是活跃源元数据。
	targetSourceID := activeSourceID
	targetURL := chapter.URL
	override, err := s.overrides.Get(ctx, s.pool, userID, bookID, curIndex)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	isOverridden := override != nil && override.Status == repository.OverrideStatusActive
	if isOverridden {
		targetSourceID = override.SourceID
		targetURL = override.ChapterURL
	}

	src, err := s.sources.Get(ctx, s.pool, userID, targetSourceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, fmt.Errorf("%w: content source unavailable", repository.ErrInvalidArgument)
		}
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: content source unavailable", repository.ErrInvalidArgument)
	}

	key := fmt.Sprintf("%s:%s:%s:%d", contentCachePrefix, bookID, targetSourceID, curIndex)
	userRules, titles, err := readingRules(ctx, s.pool, userID)
	if err != nil {
		return nil, err
	}
	chapter.DisplayTitle, err = displayTitle(ctx, chapter.Title, titles)
	if err != nil {
		return nil, err
	}
	sourceHeaders := contentSourceHeaders(src, targetURL)
	fingerprint := contentRulesFingerprint(src.Rules, userRules, parseSourceHeaders(src.Header))
	if !refresh {
		if payload, ok := s.loadCache(ctx, key, targetSourceID, derefString(src.Charset)); ok && payload.RulesFingerprint == fingerprint && payload.TargetURL == targetURL {
			useExistingLookups := true
			if payload.CatalogNextSHA256 != nil && !isOverridden {
				prev, next, nextURL, navErr := s.chapters.NeighborIndexesAndNextReadableURL(ctx, s.pool, userID, bookID, activeSourceID, curIndex, targetURL)
				if navErr == nil {
					useExistingLookups = false
					if contentCatalogBoundaryDigest(nextURL) == *payload.CatalogNextSHA256 {
						return assembleContentView(bookID, targetSourceID, chapter, src, payload.Content, payload.WordCount,
							payload.AppliedReplaceRuleIDs, payload.TraceID, override, true, prev, next), nil
					}
				}
			}
			if useExistingLookups && s.matchesContentCatalogBoundary(ctx, userID, bookID, targetSourceID, targetURL, payload.CatalogNextSHA256) {
				return s.assemble(ctx, userID, bookID, activeSourceID, targetSourceID, chapter, src, payload.Content, payload.WordCount,
					payload.AppliedReplaceRuleIDs, payload.TraceID, override, true)
			}
		}
	}

	fetchStart := time.Now()
	var catalogBoundary *string
	content, traceID, appliedIDs, err := s.fetchAndCleanWithSourceHeaders(ctx, userID, bookID, src, targetURL, userRules, sourceHeaders, &catalogBoundary)
	if err != nil {
		if !errors.Is(err, errContentLocalDependency) {
			s.health.RecordFailure(userID, targetSourceID, err)
		}
		return nil, err
	}
	s.health.RecordSuccess(userID, targetSourceID, time.Since(fetchStart))
	wordCount := utf8.RuneCountInString(content)
	s.storeCache(ctx, key, derefString(src.Charset), cachedPayload{
		TargetURL:         targetURL,
		RulesFingerprint:  fingerprint,
		CatalogNextSHA256: catalogBoundary,
		Content:           content, WordCount: wordCount, AppliedReplaceRuleIDs: appliedIDs,
		SourceID: targetSourceID, TraceID: traceID,
	})
	return s.assemble(ctx, userID, bookID, activeSourceID, targetSourceID, chapter, src, content, wordCount, appliedIDs, traceID, override, false)
}

// WarmChapterForSource 供 Worker 预热任务使用：复用已预取的 src 与 ch，
// 消灭 O(N) DB 往返。缓存命中直接返回 nil；未命中抓取成功后写缓存并返回 nil。
func (s *ContentService) WarmChapterForSource(ctx context.Context, userID, bookID uuid.UUID,
	src *repository.BookSource, ch *repository.Chapter) error {
	if ch == nil || ch.ChapterIndex == nil {
		return nil // 卷名等无序号章节不预热
	}
	if ch.URL == "" {
		return fmt.Errorf("%w: chapter %d has empty url", repository.ErrInvalidArgument, *ch.ChapterIndex)
	}
	key := fmt.Sprintf("%s:%s:%s:%d", contentCachePrefix, bookID, src.ID, *ch.ChapterIndex)
	userRules, err := s.rules.ListEnabledForContent(ctx, s.pool, userID)
	if err != nil {
		return err
	}
	sourceHeaders := contentSourceHeaders(src, ch.URL)
	fingerprint := contentRulesFingerprint(src.Rules, userRules, parseSourceHeaders(src.Header))
	if payload, ok := s.loadCache(ctx, key, src.ID, derefString(src.Charset)); ok && payload.RulesFingerprint == fingerprint && payload.TargetURL == ch.URL && s.matchesContentCatalogBoundary(ctx, userID, bookID, src.ID, ch.URL, payload.CatalogNextSHA256) {
		return nil
	}
	fetchStart := time.Now()
	var catalogBoundary *string
	content, traceID, appliedIDs, err := s.fetchAndCleanWithSourceHeaders(ctx, userID, bookID, src, ch.URL, userRules, sourceHeaders, &catalogBoundary)
	if err != nil {
		if !errors.Is(err, errContentLocalDependency) {
			s.health.RecordFailure(userID, src.ID, err)
		}
		return err
	}
	s.health.RecordSuccess(userID, src.ID, time.Since(fetchStart))
	s.storeCache(ctx, key, derefString(src.Charset), cachedPayload{
		TargetURL:             ch.URL,
		RulesFingerprint:      fingerprint,
		CatalogNextSHA256:     catalogBoundary,
		Content:               content,
		WordCount:             utf8.RuneCountInString(content),
		AppliedReplaceRuleIDs: appliedIDs,
		SourceID:              src.ID,
		TraceID:               traceID,
	})
	return nil
}

// TrialFetchForOverride 试抓单章覆盖目标正文并准备缓存写入回调（由调用方在 DB 事务提交后执行）。
func (s *ContentService) TrialFetchForOverride(ctx context.Context, userID, bookID uuid.UUID, chapterIndex int32, src *repository.BookSource, targetURL string) (string, func(context.Context), error) {
	userRules, err := s.rules.ListEnabledForContent(ctx, s.pool, userID)
	if err != nil {
		return "", nil, err
	}
	sourceHeaders := contentSourceHeaders(src, targetURL)
	var catalogBoundary *string
	content, traceID, appliedIDs, err := s.fetchAndCleanWithSourceHeaders(ctx, userID, bookID, src, targetURL, userRules, sourceHeaders, &catalogBoundary)
	if err != nil {
		return "", nil, err
	}
	key := fmt.Sprintf("%s:%s:%s:%d", contentCachePrefix, bookID, src.ID, chapterIndex)
	payload := cachedPayload{
		TargetURL:             targetURL,
		RulesFingerprint:      contentRulesFingerprint(src.Rules, userRules, parseSourceHeaders(src.Header)),
		CatalogNextSHA256:     catalogBoundary,
		Content:               content,
		WordCount:             utf8.RuneCountInString(content),
		AppliedReplaceRuleIDs: appliedIDs,
		SourceID:              src.ID,
		TraceID:               traceID,
	}
	writeCache := func(cacheCtx context.Context) {
		s.storeCache(cacheCtx, key, derefString(src.Charset), payload)
	}
	return content, writeCache, nil
}

// getLocalContent 读取本地书章节正文：只做用户替换规则 + 基础整理，
// 不生成 trace_id（本地读不涉及规则求值），也不写缓存。
func (s *ContentService) getLocalContent(
	ctx context.Context, userID uuid.UUID, book *repository.Book, chapter *repository.Chapter,
) (*ChapterContentView, error) {
	if book.ActiveSourceID == nil {
		return nil, ErrNoMatchingSource
	}
	if s.storage == nil {
		return nil, fmt.Errorf("%w: storage provider unavailable", repository.ErrInvalidArgument)
	}
	localSourceID := *book.ActiveSourceID
	curIndex := *chapter.ChapterIndex

	rc, err := s.storage.Get(ctx, chapterStorageKey(book.ID, curIndex))
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, repository.ErrNotFound
		}
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}

	rules, titles, err := readingRules(ctx, s.pool, userID)
	if err != nil {
		return nil, fmt.Errorf("load local chapter rules: %w", err)
	}
	chapter.DisplayTitle, err = displayTitle(ctx, chapter.Title, titles)
	if err != nil {
		return nil, err
	}
	content, appliedIDs, err := applyRuleListContext(ctx, rules, string(raw))
	if err != nil {
		return nil, err
	}
	// Imported chapter objects already contain text, not source HTML.
	content = normalizeContentWhitespace(normalizeContentNewlines(content))
	wordCount := utf8.RuneCountInString(content)

	prev, next, err := s.chapters.NeighborIndexes(ctx, s.pool, userID, book.ID, localSourceID, curIndex)
	if err != nil {
		return nil, err
	}
	return &ChapterContentView{
		BookID:                book.ID,
		SourceID:              localSourceID,
		Chapter:               chapter,
		Content:               content,
		Cached:                false,
		WordCount:             wordCount,
		AppliedReplaceRuleIDs: appliedIDs,
		TraceID:               "",
		IsOverridden:          false,
		PrevChapterIndex:      prev,
		NextChapterIndex:      next,
	}, nil
}

// assemble 装配响应：正文来源用 targetSourceID（可能来自单章覆盖），
// 而前后可读章节始终以 activeSourceID 为基准——二者若混用，覆盖章会让翻页位点漂移到另一源的章节编号空间。
func (s *ContentService) assemble(ctx context.Context, userID, bookID, activeSourceID, targetSourceID uuid.UUID, chapter *repository.Chapter, src *repository.BookSource,
	content string, wordCount int, appliedIDs []uuid.UUID, traceID string, override *repository.ChapterSourceOverride, cached bool) (*ChapterContentView, error) {
	prev, next, err := s.chapters.NeighborIndexes(ctx, s.pool, userID, bookID, activeSourceID, *chapter.ChapterIndex)
	if err != nil {
		return nil, err
	}
	return assembleContentView(bookID, targetSourceID, chapter, src, content, wordCount, appliedIDs, traceID, override, cached, prev, next), nil
}

func assembleContentView(bookID, targetSourceID uuid.UUID, chapter *repository.Chapter, src *repository.BookSource,
	content string, wordCount int, appliedIDs []uuid.UUID, traceID string, override *repository.ChapterSourceOverride, cached bool, prev, next *int32) *ChapterContentView {
	return &ChapterContentView{
		BookID:                bookID,
		SourceID:              targetSourceID,
		Chapter:               chapter,
		Content:               content,
		Cached:                cached,
		WordCount:             wordCount,
		AppliedReplaceRuleIDs: appliedIDs,
		TraceID:               traceID,
		IsOverridden:          override != nil && override.Status == repository.OverrideStatusActive,
		Override:              override,
		SourceVersion:         src.Version,
		PrevChapterIndex:      prev,
		NextChapterIndex:      next,
		offsetSource:          src,
	}
}

func (s *ContentService) loadCache(ctx context.Context, key string, targetSourceID uuid.UUID, responseCharset string) (cachedPayload, bool) {
	if s.cache == nil {
		return cachedPayload{}, false
	}
	raw, err := s.cache.Get(ctx, key)
	if err != nil {
		if !errors.Is(err, cache.ErrMiss) {
			s.log.Debug("content cache get failed", "err", err)
		}
		return cachedPayload{}, false
	}
	var p cachedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return cachedPayload{}, false
	}
	// 一致性校验：payload 来源必须与本次目标源一致，否则视为异常回源重抓。
	// Legacy cache entries lack the charset that was used to decode the body.
	// Refill on demand rather than showing text decoded with an unknown setting.
	if p.SourceID != targetSourceID || p.ResponseCharset == nil ||
		bodyCacheCharset(*p.ResponseCharset) != bodyCacheCharset(responseCharset) {
		return cachedPayload{}, false
	}
	return p, true
}

// bodyCacheCharset mirrors only the existing decoder aliases; no decode behavior changes.
func bodyCacheCharset(label string) string {
	label = strings.ToLower(label)
	switch label {
	case "gb2312":
		return "gbk"
	case "utf8":
		return "utf-8"
	default:
		return label
	}
}

func (s *ContentService) storeCache(ctx context.Context, key string, responseCharset string, p cachedPayload) {
	if s.cache == nil || strings.TrimSpace(p.Content) == "" {
		return
	}
	charset := bodyCacheCharset(responseCharset)
	p.ResponseCharset = &charset
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	if err := s.cache.SetEX(ctx, key, raw, contentCacheTTL); err != nil {
		s.log.Debug("content cache set failed", "err", err)
	}
}

// Only a cached response that evaluated a continuation depends on the next chapter.
func (s *ContentService) matchesContentCatalogBoundary(ctx context.Context, userID, bookID, sourceID uuid.UUID, url string, saved *string) bool {
	if saved == nil {
		return true
	}
	next, err := s.chapters.NextReadableURL(ctx, s.pool, userID, bookID, sourceID, url)
	return err == nil && contentCatalogBoundaryDigest(next) == *saved
}

// fetchAndClean 完成抓取、多页拼接、书源正则与用户替换规则净化、段落标准化。
func (s *ContentService) fetchAndClean(ctx context.Context, userID, bookID uuid.UUID, src *repository.BookSource, startURL string, userRules []*repository.ReplaceRule) (string, string, []uuid.UUID, error) {
	return s.fetchAndCleanWithSourceHeaders(ctx, userID, bookID, src, startURL, userRules, contentSourceHeaders(src, startURL), nil)
}

func contentSourceHeaders(src *repository.BookSource, targetURL string) http.Header {
	return scopeHeadersForTarget(src.BookSourceURL, targetURL, parseSourceHeaders(src.Header))
}

func (s *ContentService) fetchAndCleanWithSourceHeaders(ctx context.Context, userID, bookID uuid.UUID, src *repository.BookSource, startURL string, userRules []*repository.ReplaceRule, srcHeader http.Header, boundary **string) (string, string, []uuid.UUID, error) {
	ctx = sourceFetchContext(ctx, src)
	ctx = fetcher.WithResponseCharset(ctx, derefString(src.Charset))
	rules := parseContentRules(src.Rules)
	traceID := "tr_" + uuid.NewString()

	loadNextChapter := func(ctx context.Context) (string, error) {
		next, err := s.chapters.NextReadableURL(ctx, s.pool, userID, bookID, src.ID, startURL)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errContentLocalDependency, err)
		}
		if boundary != nil {
			digest := contentCatalogBoundaryDigest(next)
			*boundary = &digest
		}
		return next, err
	}
	content, err := s.fetchContentWithHeaders(ctx, rules, startURL, srcHeader, loadNextChapter)
	if err != nil {
		return "", "", nil, err
	}

	if rules.ReplaceRegex != "" {
		content = applySourceReplaceRegex(content, rules.ReplaceRegex)
	}

	content, appliedIDs, err := applyRuleListContext(ctx, userRules, content)
	if err != nil {
		return "", "", nil, err
	}

	if plainTextBody(rules, userRules) {
		// CSS text getters already decoded entities. Literal comparisons
		// such as a<b且c>d must never be interpreted as markup again.
		content = normalizeContentWhitespace(normalizeContentNewlines(content))
	} else {
		// Explicit adjacent HTML paragraphs need a separator before tags are removed.
		content = contentParagraphBoundaryRe.ReplaceAllString(content, "$1\n$2")
		content = normalizeContent(content)
	}
	if strings.TrimSpace(content) == "" {
		return "", "", nil, fmt.Errorf("%w: empty content after clean", sandbox.ErrRuleExecution)
	}
	return content, traceID, appliedIDs, nil
}

func (s *ContentService) fetchContent(ctx context.Context, rules contentRules, startURL string) (string, error) {
	return s.fetchContentWithHeaders(ctx, rules, startURL, nil, nil)
}

func (s *ContentService) fetchContentWithHeaders(ctx context.Context, rules contentRules, startURL string, srcHeader http.Header, loadNextChapter func(context.Context) (string, error)) (string, error) {
	if strings.TrimSpace(rules.Content) == "" {
		return "", fmt.Errorf("%w: content rule is empty", sandbox.ErrRuleExecution)
	}
	ctx, cancel := context.WithTimeout(ctx, paginatedBudget)
	defer cancel()

	engine := parser.New(s.sb)
	visited := make(map[string]bool, maxContentPages)
	parts := make([]string, 0, maxContentPages)
	totalBytes := 0
	pageURL := contentPageURL(startURL)
	var firstPage *url.URL
	var prevBase, nextChapterURL string

	for pages := 0; pageURL != "" && pages < maxContentPages; pages++ {
		if visited[pageURL] {
			return "", fmt.Errorf("%w: content pagination cycle", sandbox.ErrRuleExecution)
		}
		visited[pageURL] = true

		reqHeader := scopeHeadersForTarget(startURL, pageURL, srcHeader)
		pageCtx, cancelPage := ctx, func() {}
		if pages > 0 {
			if err := waitForContentPage(ctx); err != nil {
				return "", err
			}
			reqHeader = contentContinuationHeaders(prevBase, pageURL, reqHeader)
		} else if strings.TrimSpace(rules.NextContentURL) == "" {
			pageCtx, cancelPage = context.WithTimeout(ctx, contentBudget)
		}
		resp, err := s.ft.Get(pageCtx, pageURL, reqHeader)
		cancelPage()
		if err != nil {
			return "", err
		}
		if resp.StatusCode >= 400 {
			return "", &fetcher.HTTPStatusError{StatusCode: resp.StatusCode}
		}
		base := contentPageURL(resp.FinalURL)
		if base == "" {
			base = pageURL
		}
		if pages == 0 {
			firstPage, _ = url.Parse(base)
		}
		if pages > 0 && sameContentDocument(base, nextChapterURL) {
			break
		}
		if base != pageURL {
			if visited[base] {
				return "", fmt.Errorf("%w: content pagination cycle after redirect", sandbox.ErrRuleExecution)
			}
			visited[base] = true
		}
		engine.SetVariable("baseUrl", base)
		body := string(resp.Body)
		node, err := parser.NewReadingDocumentNode(rules.Content, body)
		if err != nil {
			return "", fmt.Errorf("%w: parse content page: %v", sandbox.ErrRuleExecution, err)
		}
		text, err := engine.EvalContent(ctx, node, rules.Content)
		if err != nil {
			return "", err
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("%w: empty content page", sandbox.ErrRuleExecution)
		}
		if strings.TrimSpace(text) != "" {
			sep := 0
			if len(parts) > 0 {
				sep = 1
			}
			if len(text) > maxContentTotalBytes-sep || totalBytes > maxContentTotalBytes-len(text)-sep {
				return "", sandbox.ErrSandboxOutputLimit
			}
			totalBytes += len(text) + sep
			parts = append(parts, text)
		}
		next, err := engine.EvalNextURL(ctx, rules.NextContentURL, body)
		if err != nil {
			return "", err
		}
		next = contentPageURL(resolveURL(base, next))
		if next == "" {
			next = standardContentNextURL(node, firstPage, base, pages+2)
		}
		if next == "" {
			break
		}
		if loadNextChapter != nil {
			raw, err := loadNextChapter(ctx)
			if err != nil {
				return "", err
			}
			nextChapterURL = contentPageURL(resolveURL(base, raw))
			loadNextChapter = nil
		}
		if sameContentDocument(next, nextChapterURL) {
			break
		}
		if next == pageURL || visited[next] || pages+1 == maxContentPages {
			return "", fmt.Errorf("%w: incomplete content pagination", sandbox.ErrRuleExecution)
		}
		prevBase = base
		pageURL = next
	}
	return strings.Join(parts, "\n"), nil
}

func waitForContentPage(ctx context.Context) error {
	timer := time.NewTimer(contentPageDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func contentContinuationHeaders(previous, target string, headers http.Header) http.Header {
	headers = scopeHeadersForTarget(previous, target, headers)
	prevURL, _ := url.Parse(previous)
	targetURL, _ := url.Parse(target)
	if _, configured := headers["Referer"]; configured || !sameContentOrigin(prevURL, targetURL) {
		return headers
	}
	if headers == nil {
		headers = make(http.Header)
	} else {
		headers = headers.Clone()
	}
	headers.Set("Referer", previous)
	return headers
}

func sameContentOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && a.Host != "" && a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

func standardContentNextURL(node parser.RuleNode, firstPage *url.URL, current string, page int) string {
	if firstPage == nil {
		return ""
	}
	var ext string
	switch {
	case strings.HasSuffix(firstPage.Path, ".html"):
		ext = ".html"
	case strings.HasSuffix(firstPage.Path, ".htm"):
		ext = ".htm"
	default:
		return ""
	}
	// A navigation label alone can point to another chapter. Require an exact sequential filename.
	expectedPath := fmt.Sprintf("%s-%d%s", strings.TrimSuffix(firstPage.Path, ext), page, ext)
	for _, href := range node.ContentPaginationLinks() {
		next := contentPageURL(resolveURL(current, href))
		u, _ := url.Parse(next)
		if sameContentOrigin(firstPage, u) && u.Path == expectedPath && u.RawQuery == firstPage.RawQuery {
			return next
		}
	}
	return ""
}

// sameContentDocument recognizes host-case variants of the known next chapter
// without conflating different paths, escaped paths, ports, or query strings.
func sameContentDocument(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	left, lerr := url.Parse(a)
	right, rerr := url.Parse(b)
	return lerr == nil && rerr == nil && sameContentOrigin(left, right) &&
		left.User.String() == right.User.String() && left.EscapedPath() == right.EscapedPath() &&
		left.RawQuery == right.RawQuery && left.ForceQuery == right.ForceQuery
}

// Keep DNS host case out of the known-next digest, preserving the exact
// escaped path, query, port and non-DNS authority bytes.
func contentCatalogBoundaryDigest(raw string) string {
	clean := contentPageURL(raw)
	if u, err := url.Parse(clean); err == nil && u.Host != "" && u.User == nil &&
		(u.Scheme == "http" || u.Scheme == "https") && !strings.ContainsAny(u.Hostname(), ":%") {
		if scheme, rest, ok := strings.Cut(clean, "://"); ok && strings.HasPrefix(rest, u.Host) {
			clean = scheme + "://" + strings.ToLower(u.Host) + rest[len(u.Host):]
		}
	}
	return sha256Hex(clean)
}

func contentPageURL(raw string) string {
	return strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
}

func plainTextBody(source contentRules, rules []*repository.ReplaceRule) bool {
	if !parser.ContentIsPlainText(source.Content) || strings.Contains(source.ReplaceRegex, "<") {
		return false
	}
	for _, rule := range rules {
		if strings.Contains(rule.Replacement, "<") {
			return false
		}
	}
	return true
}

// Previously cached bodies may have lost both a numeric capture and its suffix.
var numericCaptureRef = regexp.MustCompile(`\$[0-9]`)

// Headers are the whole configured set, not the subset scoped to the chapter URL:
// a script may call the source origin from a chapter hosted elsewhere.
func contentRulesFingerprint(source json.RawMessage, rules []*repository.ReplaceRule, headers ...http.Header) string {
	var requestHeaders http.Header
	if len(headers) != 0 {
		requestHeaders = headers[0]
	}
	// The selected rules are already enabled and sorted for the body.
	// Only changes affecting replacement output or the reported IDs should refill it.
	type effectiveRule struct {
		ID                   uuid.UUID
		Pattern, Replacement string
	}
	var active []effectiveRule
	projected := parseContentRules(source)
	numericRefs := numericCaptureRef.MatchString(projected.Content) || numericCaptureRef.MatchString(projected.NextContentURL) ||
		numericCaptureRef.MatchString(projected.ReplaceRegex)
	if rules != nil {
		active = make([]effectiveRule, 0, len(rules))
		for _, rule := range rules {
			active = append(active, effectiveRule{ID: rule.ID, Pattern: rule.Pattern, Replacement: rule.Replacement})
			numericRefs = numericRefs || numericCaptureRef.MatchString(rule.Replacement)
		}
	}
	// EvalContent trims this selected expression before interpreting it.
	// Do not fold whitespace in ReplaceRegex: it is part of the pattern/output.
	projected.Content = strings.TrimSpace(projected.Content)
	encoded, _ := json.Marshal(struct {
		Pagination  string
		Source      contentRules
		Rules       []effectiveRule
		Headers     http.Header `json:",omitempty"`
		NumericRefs bool        `json:",omitempty"`
		PlainText   bool        `json:",omitempty"`
	}{"complete-pages-v11", projected, active, requestHeaders, numericRefs, plainTextBody(projected, rules)})
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

const (
	maxReplacedContentBytes = 32 << 20
	maxActiveReplaceRules   = repository.MaxReadingRules
)

func applyRuleList(rules []*repository.ReplaceRule, content string) (string, []uuid.UUID) {
	out, applied, _ := applyRuleListContext(context.Background(), rules, content)
	return out, applied
}

func applyRuleListContext(ctx context.Context, rules []*repository.ReplaceRule, content string) (string, []uuid.UUID, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	limit := min(len(rules), maxActiveReplaceRules)
	applied := make([]uuid.UUID, 0, limit)
	for _, r := range rules[:limit] {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if len(r.Pattern) == 0 || len(r.Pattern) > maxReplacePatternBytes || len(r.Replacement) > maxReplaceReplacementBytes {
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			continue
		}
		next, matched, capped := replaceBounded(re, content, r.Replacement, maxReplacedContentBytes)
		if capped || !matched {
			continue
		}
		content = next
		applied = append(applied, r.ID)
	}
	return content, applied, nil
}

// applySourceReplaceRegex supports the standard Legado ## prefix and
// ordered newline-separated clauses, as well as the historical bare pattern.
func applySourceReplaceRegex(content, rule string) string {
	const maxClauses = 32
	clauses := []string{rule}
	prefixed := strings.HasPrefix(rule, "##")
	if prefixed {
		clauses = strings.SplitN(rule, "\n", maxClauses+1)
		if len(clauses) > maxClauses {
			return content
		}
	}
	for _, clause := range clauses {
		if prefixed {
			if !strings.HasPrefix(clause, "##") {
				continue
			}
			clause = strings.TrimSuffix(clause[2:], "\r")
		}
		pattern, replacement, hasReplacement := strings.Cut(clause, "##")
		firstOnly := hasReplacement && strings.HasSuffix(replacement, "###")
		if firstOnly {
			replacement = strings.TrimSuffix(replacement, "###")
		}
		if len(pattern) == 0 || len(pattern) > maxReplacePatternBytes || len(replacement) > maxReplaceReplacementBytes {
			continue
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		next, matched, capped := replacebudget.Apply(re, content, replacement, maxReplacedContentBytes, firstOnly)
		if !capped && matched {
			content = next
		}
	}
	return content
}

func replaceBounded(re *regexp.Regexp, src, repl string, maxBytes int) (string, bool, bool) {
	return replacebudget.Apply(re, src, repl, maxBytes, false)
}

var (
	contentParagraphBoundaryRe = regexp.MustCompile(`(?i)(</(?:p|div|li|h[1-6])[ \t]*>)[ \t]*(<(?:p|div|li|h[1-6])[ \t\r\n\f>])`)
	contentBRTagRe             = regexp.MustCompile(`(?i)<br(?:[\t\n\f\r ][^<>]{0,500})?/?>`)
	contentHRTagRe             = regexp.MustCompile(`(?i)<hr(?:[\t\n\f\r ][^<>]{0,500})?/?>`)
	// Whitespace immediately after < begins prose such as a comparison, not a tag.
	contentTagRe   = regexp.MustCompile(`(?s)<(?:[^>\t\r\n\f =0-9０-９][^>]{0,511})?>`)
	contentBlankRe = regexp.MustCompile(`\n{3,}`)
)

// normalizeContent 统一换行、剥离残留 HTML 标签、压缩连续空行并修剪行尾空白。
func normalizeContent(s string) string {
	s = normalizeContentNewlines(s)
	s = contentBRTagRe.ReplaceAllString(s, "\n")
	// A horizontal rule separates scenes even when adjacent markup has no newlines.
	s = contentHRTagRe.ReplaceAllString(s, "\n\n")
	s = contentTagRe.ReplaceAllString(s, "")
	return normalizeContentWhitespace(s)
}

var contentNewlineReplacer = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n\n")

func normalizeContentNewlines(s string) string {
	return contentNewlineReplacer.Replace(s)
}

func normalizeContentWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.TrimSpace(contentBlankRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// contentRules 是书源正文规则（对齐 Legado rules.content）。
type contentRules struct {
	Content        string
	NextContentURL string
	ReplaceRegex   string
}

func parseContentRules(raw json.RawMessage) contentRules {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return contentRules{}
	}
	var out contentRules
	if nested, ok := obj["content"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(nested, &m) == nil {
			out.Content = rawText(m, "content")
			out.NextContentURL = rawText(m, "nextContentUrl")
			out.ReplaceRegex = rawText(m, "replaceRegex")
		}
	}
	if strings.TrimSpace(out.Content) == "" {
		out.Content = firstNonEmpty(rawText(obj, "ruleContent"), nestedText(obj, "ruleContent", "content"))
	}
	if strings.TrimSpace(out.NextContentURL) == "" {
		out.NextContentURL = firstNonEmpty(rawText(obj, "ruleContentNextContentUrl"), nestedText(obj, "ruleContent", "nextContentUrl"))
	}
	if out.ReplaceRegex == "" {
		out.ReplaceRegex = firstNonEmpty(rawText(obj, "ruleContentReplaceRegex"), nestedText(obj, "ruleContent", "replaceRegex"))
	}
	return out
}

// Get resolves a deferred chapter-local offset only for the exact version read
// before fetching content. A concurrent progress/source change always wins.
func (s *ContentService) Get(ctx context.Context, userID, bookID uuid.UUID, index *int, chapterID *int64) (*ChapterContentView, error) {
	return s.GetWithRefresh(ctx, userID, bookID, index, chapterID, false)
}

// GetWithRefresh skips the online cache read when refresh is true and stores a successful fetch.
func (s *ContentService) GetWithRefresh(ctx context.Context, userID, bookID uuid.UUID, index *int, chapterID *int64, refresh bool) (*ChapterContentView, error) {
	book, p, err := s.books.GetWithProgress(ctx, s.pool, userID, bookID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
		// Preserve body availability if only the progress snapshot fails.
		s.log.Warn("deferred offset snapshot unavailable", "book_id", bookID, "error", err)
		book, err = s.books.Get(ctx, s.pool, userID, bookID)
		if err != nil {
			return nil, err
		}
		p = nil
	}
	if book.BookType == repository.BookTypeLocal {
		p = nil
	}
	view, err := s.get(ctx, userID, bookID, index, chapterID, book, refresh)
	if err != nil {
		return nil, err
	}
	if p == nil || view.IsOverridden || view.Chapter.ChapterIndex == nil || p.ChapterIndex != *view.Chapter.ChapterIndex || p.CharOffset != 0 || p.ChapterRatio <= 0 {
		return view, nil
	}
	offset := relocationOffset(p.ChapterRatio, utf8.RuneCountInString(view.Content))
	if offset == 0 {
		return view, nil
	}
	fillCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := s.fillDeferredOffset(fillCtx, userID, bookID, view.offsetSource, view.Chapter.URL, p, offset); err != nil {
		s.log.Warn("deferred offset update skipped; content remains available", "book_id", bookID, "error", err)
	}
	return view, nil
}

func (s *ContentService) fillDeferredOffset(ctx context.Context, userID, bookID uuid.UUID, source *repository.BookSource, chapterURL string, p *repository.ReadingProgress, offset int32) error {
	if source == nil {
		return nil
	}
	progress := repository.NewProgressRepository()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Acquire source before book, following the TOC/delete lock order.
	// Compare effective body inputs, not the row version (health writes also advance it).
	latest, err := s.sources.GetForShare(ctx, tx, userID, source.ID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !latest.Enabled || bodyCacheCharset(derefString(source.Charset)) != bodyCacheCharset(derefString(latest.Charset)) ||
		contentRulesFingerprint(source.Rules, nil, parseSourceHeaders(source.Header)) !=
			contentRulesFingerprint(latest.Rules, nil, parseSourceHeaders(latest.Header)) {
		return nil
	}
	if err = s.books.Lock(ctx, tx, userID, bookID); err != nil {
		return err
	}
	current, err := s.books.Get(ctx, tx, userID, bookID)
	if err != nil {
		return err
	}
	if current.ActiveSourceID == nil || *current.ActiveSourceID != source.ID {
		return nil
	}
	// Re-verify under source->book lock that no active chapter override took over
	// and the active chapter still points to the same URL we fetched (A-NEW-37).
	override, err := s.overrides.Get(ctx, tx, userID, bookID, p.ChapterIndex)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return err
	}
	if override != nil && override.Status == repository.OverrideStatusActive {
		return nil
	}
	chapter, err := s.chapters.GetByIndex(ctx, tx, userID, bookID, source.ID, p.ChapterIndex)
	if errors.Is(err, repository.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if chapter.IsVolume || chapter.URL != chapterURL {
		return nil
	}
	// The versioned update already treats a missing row as a conflict.
	if err = progress.UpdateDeferredOffset(ctx, tx, userID, bookID, offset, p.Version); errors.Is(err, repository.ErrVersionConflict) {
		return nil
	} else if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
