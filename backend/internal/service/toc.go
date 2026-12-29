package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

// 目录抓取预算：每页（抓取 + 解析）仍受 10s 墙钟上限约束，与 architecture.md 一致；
// 多页目录另有总预算，因为同域名请求间隔至少 500ms，10s 装不下长目录。
// 后台任务的总预算须小于 toc_refresh 的执行窗口，为落库留出时间。
const (
	maxTOCPages   = 100
	tocPageDelay  = 50 * time.Millisecond
	tocPageBudget = 10 * time.Second
	tocBudget     = 60 * time.Second
	tocJobBudget  = 100 * time.Second
)

// ChapterListView 是 /chapters 的服务层返回。
type ChapterListView struct {
	SourceVersion int64
	BookID        uuid.UUID
	SourceID      uuid.UUID
	Total         int
	RefreshedAt   *time.Time
	Items         []*repository.TOCChapter
}

// TOCService 编排目录的抓取、差异入库与读取。
type TOCService struct {
	pool         transactionPool
	books        *repository.BookRepository
	mappings     *repository.MappingRepository
	chapters     *repository.ChapterRepository
	overrides    *repository.OverrideRepository
	sources      *repository.SourceRepository
	ft           Fetcher
	sb           *sandbox.Sandbox
	health       *SourceHealthService
	sleep        func(ctx context.Context, d time.Duration) error
	now          func() time.Time
	budget       time.Duration // 多页目录总预算；零值取 tocBudget
	onWritePhase func()
}

// NewTOCService 构造目录服务；sleepFunc 生产用 time.After 语义，测试可注入。
func NewTOCService(pool *pgxpool.Pool, ft Fetcher, sb *sandbox.Sandbox) *TOCService {
	return &TOCService{
		pool:      pool,
		books:     repository.NewBookRepository(),
		mappings:  repository.NewMappingRepository(),
		chapters:  repository.NewChapterRepository(),
		overrides: repository.NewOverrideRepository(),
		sources:   repository.NewSourceRepository(),
		ft:        ft,
		sb:        sb,
		health:    NewSourceHealthService(pool, nil),
		sleep: func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
		now: time.Now,
	}
}

// WithHealth 注入自定义书源健康度服务（测试用）。
func (s *TOCService) WithHealth(h *SourceHealthService) *TOCService {
	s.health = h
	return s
}

// WithSleep 注入页间防抖实现（测试用）。
func (s *TOCService) WithSleep(fn func(ctx context.Context, d time.Duration) error) *TOCService {
	if fn != nil {
		s.sleep = fn
	}
	return s
}

// GetChapters 读取目录：优先本地缓存，refresh 或本地为空时回源抓取。
func (s *TOCService) GetChapters(ctx context.Context, userID, bookID uuid.UUID, sourceID *uuid.UUID, refresh bool) (*ChapterListView, error) {
	book, err := s.books.Get(ctx, s.pool, userID, bookID)
	if err != nil {
		return nil, err
	}

	src, err := s.resolveSource(ctx, userID, book, sourceID)
	if err != nil {
		return nil, err
	}

	online := book.BookType != repository.BookTypeLocal
	if online && refresh {
		if err := s.refresh(ctx, userID, book, src); err != nil {
			return nil, err
		}
	}

	readSnapshot := func() ([]*repository.TOCChapter, *time.Time, int, error) {
		items, refreshedAt, err := s.chapters.ListWithOverridesAndRefreshTime(ctx, s.pool, userID, bookID, src.ID)
		if err != nil {
			return nil, nil, 0, err
		}
		total := 0
		for _, item := range items {
			if item.ChapterIndex != nil {
				total++
			}
		}
		return items, refreshedAt, total, nil
	}
	items, refreshedAt, total, err := readSnapshot()
	if err != nil {
		return nil, err
	}
	// An existing catalogue is sufficient. First reads without a readable
	// chapter still fetch and then read the newly published snapshot.
	if online && !refresh && total == 0 {
		if err := s.refresh(ctx, userID, book, src); err != nil {
			return nil, err
		}
		items, refreshedAt, total, err = readSnapshot()
		if err != nil {
			return nil, err
		}
	}

	_, titles, err := readingRules(ctx, s.pool, userID)
	if err != nil {
		return nil, err
	}
	if len(titles) != 0 {
		remaining := 8 << 20 // Cap additional directory response bytes.
		for _, row := range items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if row.IsVolume {
				continue
			}
			if title := displayTitle(row.Title, titles); title != nil {
				remaining -= len(*title)
				if remaining < 0 {
					break
				}
				row.DisplayTitle = title
			}
		}
	}
	var sourceVersion int64
	if online {
		sourceVersion = src.Version
	}
	return &ChapterListView{
		BookID:        bookID,
		SourceID:      src.ID,
		SourceVersion: sourceVersion,
		Total:         total,
		RefreshedAt:   refreshedAt,
		Items:         items,
	}, nil
}

// resolveSource 决定目标源：缺省取活跃源（无活跃源 → 422 no_matching_source），
// 显式传入时校验归属与 enabled（不满足 → 400 validation_error）。
func (s *TOCService) resolveSource(ctx context.Context, userID uuid.UUID, book *repository.Book, sourceID *uuid.UUID) (*repository.BookSource, error) {
	if sourceID == nil {
		if book.ActiveSourceID == nil {
			return nil, ErrNoMatchingSource
		}
		src, err := s.sources.Get(ctx, s.pool, userID, *book.ActiveSourceID)
		if err != nil {
			return nil, err
		}
		if !src.Enabled {
			return nil, fmt.Errorf("%w: source disabled", repository.ErrInvalidArgument)
		}
		return src, nil
	}

	src, err := s.sources.Get(ctx, s.pool, userID, *sourceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, fmt.Errorf("%w: source not found", repository.ErrInvalidArgument)
		}
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source disabled", repository.ErrInvalidArgument)
	}
	return src, nil
}

// refresh 抓取目标源目录并在单事务内落库。
func (s *TOCService) refresh(ctx context.Context, userID uuid.UUID, book *repository.Book, src *repository.BookSource) error {
	ctx = sourceFetchContext(ctx, src)
	ctx = fetcher.WithResponseCharset(ctx, derefString(src.Charset))
	bookURL, tocURL, mappingID, err := bookURLForSource(book, src.ID, func() (*repository.BookSourceMapping, error) {
		return s.mappings.GetBySourceID(ctx, s.pool, userID, book.ID, src.ID)
	})
	if err != nil {
		return err
	}
	explicitTOCURL := tocURL != ""
	if explicitTOCURL {
		bookURL = tocURL
	}
	if bookURL == "" {
		return fmt.Errorf("%w: book has no url for source", repository.ErrInvalidArgument)
	}
	oldSnapshot, err := s.chapters.GetTOC(ctx, s.pool, userID, book.ID, src.ID)
	if err != nil {
		return err
	}

	fetchStart := time.Now()
	var discoveredCover *string
	var firstDetail func(context.Context, string, string)
	if book.CoverURL == nil && book.CustomCoverURL == nil && book.ActiveSourceID != nil && *book.ActiveSourceID == src.ID && !explicitTOCURL {
		firstDetail = func(work context.Context, body, base string) {
			// Opportunistic backfill must not make a new HTTP request or call JS
			// network bridges. Pure rule evaluation and HTML fallback only.
			discoveredCover = coverFromDetail(work, src.Rules, []byte(body), base, nil)
		}
	}
	chapters, err := s.fetchTOCFromURLWithDetail(ctx, parseTOCRules(src.Rules), bookURL, scopeHeadersForTarget(src.BookSourceURL, bookURL, parseSourceHeaders(src.Header)), explicitTOCURL, firstDetail)
	if err != nil {
		s.health.RecordFailure(userID, src.ID, err)
		return err
	}
	fetchElapsed := time.Since(fetchStart)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := s.chapters.LockTOCSource(ctx, tx, userID, src.ID, src.Version); err != nil {
		if !errors.Is(err, repository.ErrNotFound) && !errors.Is(err, repository.ErrVersionConflict) {
			return err
		}
		return fmt.Errorf("%w: source changed while fetching", ErrRelocationFailed)
	}
	if err := s.books.Lock(ctx, tx, userID, book.ID); err != nil {
		return err
	}
	current, err := s.books.Get(ctx, tx, userID, book.ID)
	if err != nil {
		return err
	}
	if current.BookType != book.BookType || !sameSource(current.ActiveSourceID, book.ActiveSourceID) || !sameOptionalString(current.ActiveBookURL, book.ActiveBookURL) {
		return fmt.Errorf("%w: book changed while fetching", ErrRelocationFailed)
	}
	if err := s.mappings.LockForTOC(ctx, tx, userID, book.ID, src.ID); err != nil {
		return err
	}
	currentURL, currentTOC, currentMappingID, err := bookURLForSource(current, src.ID, func() (*repository.BookSourceMapping, error) {
		return s.mappings.GetBySourceID(ctx, tx, userID, book.ID, src.ID)
	})
	if err != nil {
		return err
	}
	if currentTOC != "" {
		currentURL = currentTOC
	}
	if currentMappingID != mappingID || currentURL != bookURL {
		return fmt.Errorf("%w: mapping changed while fetching", ErrRelocationFailed)
	}
	active := current.ActiveSourceID != nil && *current.ActiveSourceID == src.ID
	old, err := s.chapters.GetTOC(ctx, tx, userID, book.ID, src.ID)
	if err != nil {
		return err
	}
	if !sameTOCSnapshot(oldSnapshot, old) {
		return fmt.Errorf("%w: directory changed while fetching", ErrRelocationFailed)
	}
	var progress *repository.ReadingProgress
	var refs repository.TOCReferences
	var moves []repository.BookmarkTOCMove
	summaryOnly, appendedTotal := false, 0
	// Exact duplicates have already been removed. A remaining URL conflict
	// must reach the repository uniqueness rejection even when its ambiguous
	// position would otherwise cause relocation to return early.
	conflicting := hasTOCURLConflict(chapters)
	if active && !conflicting {
		positions, err := planTOCPositions(old, chapters)
		if err != nil {
			return err
		}
		if positions.changed {
			refs, err = s.chapters.LockTOCReferences(ctx, tx, userID, book.ID)
			if err != nil {
				return err
			}
			progress, moves, err = positions.relocate(refs)
			if err != nil {
				return err
			}
			// Other chapters can move even when the saved position did not.
			// Let the existing summary update compare persisted fields before
			// changing its version; bookmark moves still publish in this transaction.
			if refs.Progress != nil && progress.ChapterIndex == refs.Progress.ChapterIndex {
				// Apply the same label ownership rule as a rename with no reorder.
				// Moving other chapters does not make a reader-supplied label ours to replace.
				labels := refs.Progress
				if relabeled := positions.relabelProgress(old, refs.Progress); relabeled != nil {
					labels = relabeled
				}
				progress.ChapterTitle, progress.NormalizedTitle = labels.ChapterTitle, labels.NormalizedTitle
				summaryOnly, appendedTotal = true, positions.total
			}
		} else if positions.hasLabelChanges(old) || (len(positions.old) > 0 && positions.total > len(positions.old)) {
			refs, err = s.chapters.LockTOCReferences(ctx, tx, userID, book.ID)
			if err != nil {
				return err
			}
			progress = positions.relabelProgress(old, refs.Progress)
			moves = positions.relabelBookmarks(old, refs.Bookmarks)
			if refs.Progress != nil && positions.total > len(positions.old) {
				if oldURL := positions.old[refs.Progress.ChapterIndex]; oldURL != "" {
					appendedTotal = positions.total
					if progress == nil {
						progress = refs.Progress
					}
				}
			}
			summaryOnly = progress != nil
		} else if len(positions.old) == 0 && positions.total > 0 {
			refs, err = s.chapters.LockTOCReferences(ctx, tx, userID, book.ID)
			if err != nil {
				return err
			}
			if refs.Progress != nil {
				if ch, ok := positions.next[refs.Progress.ChapterIndex]; ok {
					updated := *refs.Progress
					if updated.ChapterTitle == "" {
						updated.ChapterTitle = ch.Title
					}
					if updated.NormalizedTitle == "" {
						updated.NormalizedTitle = ch.NormalizedTitle
					}
					progress = &updated
					appendedTotal = positions.total
					summaryOnly = true
				}
			}
		}
	}
	if s.onWritePhase != nil {
		s.onWritePhase()
	}
	newTotal, err := s.chapters.ReplaceTOC(ctx, tx, userID, book.ID, src.ID, chapters)
	if errors.Is(err, repository.ErrDuplicate) {
		// Release source/book locks and the aborted transaction before the
		// independent health write; never publish a partial catalogue.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		rollbackErr := tx.Rollback(cleanup)
		cancel()
		if rollbackErr != nil {
			return rollbackErr
		}
		ruleErr := fmt.Errorf("%w: duplicate chapter url with conflicting metadata", sandbox.ErrRuleExecution)
		s.health.RecordFailure(userID, src.ID, ruleErr)
		return ruleErr
	}
	if err != nil {
		return err
	}
	if conflicting {
		// The uniqueness constraint is part of the schema contract. Refuse
		// publication even if a nonconforming database accepted the rows.
		return fmt.Errorf("%w: duplicate chapter url with conflicting metadata", sandbox.ErrRuleExecution)
	}
	if progress != nil {
		progress.UserID, progress.BookID = userID, book.ID
		progressRepo := repository.NewProgressRepository()
		if summaryOnly {
			err = progressRepo.UpdateCatalogSummary(ctx, tx, progress, appendedTotal)
		} else if refs.Progress == nil {
			progress.ClientUpdatedAt = s.now()
			err = progressRepo.InsertInitial(ctx, tx, progress)
		} else {
			err = progressRepo.Update(ctx, tx, progress, refs.Progress.Version)
		}
		if err != nil {
			return err
		}
	}
	if len(moves) > 0 {
		if err := s.chapters.MoveTOCBookmarks(ctx, tx, userID, book.ID, moves); err != nil {
			return err
		}
	}
	var latestTitle string
	var latestAt *time.Time
	last := lastReadable(chapters)
	if last != nil {
		latestTitle, latestAt = last.Title, last.PublishedAt
	}
	if mappingID != uuid.Nil {
		if err := s.mappings.UpdateCatalogSummary(ctx, tx, userID, book.ID, src.ID, mappingID, s.now(), newTotal, latestTitle); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return fmt.Errorf("%w: mapping changed while fetching", ErrRelocationFailed)
			}
			return err
		}
	}

	// 活跃源刷新：更新 books 统计与最新章节，并在目录缩水时标记越界覆盖。
	if active {
		if current.CoverURL == nil && current.CustomCoverURL == nil && discoveredCover != nil {
			if err := s.books.UpdateCover(ctx, tx, userID, book.ID, *discoveredCover); err != nil {
				return err
			}
		}
		if latestAt == nil && last != nil {
			// An omitted timestamp may retain the date of this same chapter,
			// never that of a different former final chapter.
			for i := len(old) - 1; i >= 0; i-- {
				prior := old[i]
				if prior.IsVolume || prior.ChapterIndex == nil {
					continue
				}
				if prior.URL == last.URL && current.LatestChapterTitle != nil && *current.LatestChapterTitle == prior.Title {
					latestAt = current.LatestChapterAt
				}
				break
			}
		}
		// Skip even a no-op UPDATE: the legacy trigger increments on every write.
		// The locked live book and directory are the comparison baseline.
		if !sameTOCContents(old, chapters) || newTotal != int(current.TotalChapters) ||
			!sameOptionalString(current.LatestChapterTitle, &latestTitle) || !sameTOCTime(current.LatestChapterAt, latestAt) {
			if err := s.books.UpdateTOCContext(ctx, tx, userID, book.ID, newTotal, latestTitle, latestAt); err != nil {
				return err
			}
		}
		if newTotal < int(current.TotalChapters) {
			if err := s.overrides.MarkStaleFrom(ctx, tx, userID, book.ID, int32(newTotal)); err != nil {
				return err
			}
		}
	}
	// 预览模式（target != active）：只落 chapters，不动 books 元数据、不标 stale。

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.health.RecordSuccess(userID, src.ID, fetchElapsed)
	return nil
}

func sameSource(a, b *uuid.UUID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameOptionalString(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// Compare the persisted catalogue payload, not surrogate IDs or write timestamps
// (ReplaceTOC recreates rows), so identical refreshes do not invalidate caches.
func sameTOCContents(old []*repository.Chapter, next []repository.Chapter) bool {
	if len(old) != len(next) {
		return false
	}
	for i, prior := range old {
		ch := next[i]
		if (prior.ChapterIndex == nil) != (ch.ChapterIndex == nil) ||
			(prior.ChapterIndex != nil && *prior.ChapterIndex != *ch.ChapterIndex) ||
			prior.SortOrder != ch.SortOrder || prior.Title != ch.Title || prior.NormalizedTitle != ch.NormalizedTitle ||
			prior.URL != ch.URL || prior.URLHash != ch.URLHash || prior.IsVolume != ch.IsVolume ||
			prior.IsVIP != ch.IsVIP || prior.WordCount != ch.WordCount || !sameTOCTime(prior.PublishedAt, ch.PublishedAt) {
			return false
		}
	}
	return true
}

func sameTOCTime(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func sameTOCSnapshot(a, b []*repository.Chapter) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].URL != b[i].URL {
			return false
		}
	}
	return true
}

// bookURLForSource returns the selected binding and its URLs. An active-book URL can be used without a binding.
func bookURLForSource(book *repository.Book, sourceID uuid.UUID, getMapping func() (*repository.BookSourceMapping, error)) (bookURL, tocURL string, mappingID uuid.UUID, err error) {
	m, err := getMapping()
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return "", "", uuid.Nil, err
	}
	if m != nil {
		mappingID, bookURL = m.ID, m.BookURL
		if m.TOCURL != nil {
			tocURL = strings.TrimSpace(*m.TOCURL)
		}
	}
	if bookURL == "" && book.ActiveSourceID != nil && *book.ActiveSourceID == sourceID && book.ActiveBookURL != nil {
		bookURL = strings.TrimSpace(*book.ActiveBookURL)
	}
	return bookURL, tocURL, mappingID, nil
}

// fetchTOC 抓取目录（含多页翻页），返回有序章节行。
func (s *TOCService) fetchTOC(ctx context.Context, rules tocRules, startURL string) ([]repository.Chapter, error) {
	return s.fetchTOCWithHeaders(ctx, rules, startURL, nil)
}

func (s *TOCService) fetchTOCWithHeaders(ctx context.Context, rules tocRules, startURL string, srcHeader http.Header) ([]repository.Chapter, error) {
	return s.fetchTOCFromURL(ctx, rules, startURL, srcHeader, false)
}

func (s *TOCService) fetchTOCFromURL(ctx context.Context, rules tocRules, startURL string, srcHeader http.Header, explicitTOCURL bool) ([]repository.Chapter, error) {
	return s.fetchTOCFromURLWithDetail(ctx, rules, startURL, srcHeader, explicitTOCURL, nil)
}

func (s *TOCService) fetchTOCFromURLWithDetail(ctx context.Context, rules tocRules, startURL string, srcHeader http.Header, explicitTOCURL bool, firstDetail func(context.Context, string, string)) ([]repository.Chapter, error) {
	chapterList := strings.TrimSpace(rules.ChapterList)
	if chapterList == "" {
		return nil, fmt.Errorf("%w: toc chapterList rule is empty", sandbox.ErrRuleExecution)
	}
	reverseOrder := false
	if (chapterList[0] == '-' || chapterList[0] == '+') && strings.TrimSpace(chapterList[1:]) != "" {
		reverseOrder = chapterList[0] == '-'
		chapterList = strings.TrimSpace(chapterList[1:])
	}
	budget := s.budget
	if budget <= 0 {
		budget = tocBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	engine := parser.New(s.sb)
	out := make([]repository.Chapter, 0, 512)
	visited := make(map[string]bool, maxTOCPages+1)
	startURL = strings.TrimSpace(startURL)
	prevBase := startURL
	type pendingPage struct{ url, from string }
	queue := []pendingPage{{url: startURL, from: startURL}}
	queued := map[string]bool{tocPageKey(startURL): true}
	pages := 0

	// All requested URLs, including the optional detail→catalogue hop, go
	// through the existing guarded fetcher and metadata origin restrictions.
	fetch := func(pageCtx context.Context, pageURL, from string) (string, string, error) {
		if err := pageCtx.Err(); err != nil {
			return "", "", err
		}
		if validateHTTPURL(pageURL) != nil {
			return "", "", fmt.Errorf("%w: invalid toc page", sandbox.ErrRuleExecution)
		}
		if visited[tocPageKey(pageURL)] {
			return "", "", fmt.Errorf("%w: toc pagination cycle", sandbox.ErrRuleExecution)
		}
		visited[tocPageKey(pageURL)] = true
		reqHeaders := scopeHeadersForTarget(startURL, pageURL, srcHeader)
		reqHeaders = scopeHeadersForTarget(from, pageURL, reqHeaders)
		reqHeaders = scopeHeadersForTarget(prevBase, pageURL, reqHeaders)
		resp, err := s.ft.Get(pageCtx, pageURL, reqHeaders)
		if err != nil {
			return "", "", err
		}
		if err := pageCtx.Err(); err != nil {
			return "", "", err
		}
		if resp.StatusCode >= 400 {
			return "", "", &fetcher.HTTPStatusError{StatusCode: resp.StatusCode}
		}
		base := strings.TrimSpace(resp.FinalURL)
		if base == "" {
			base = pageURL
		}
		if validateHTTPURL(base) != nil {
			return "", "", fmt.Errorf("%w: invalid toc final page", sandbox.ErrRuleExecution)
		}
		if tocPageKey(base) != tocPageKey(pageURL) && visited[tocPageKey(base)] {
			return "", "", fmt.Errorf("%w: toc redirect cycle", sandbox.ErrRuleExecution)
		}
		visited[tocPageKey(base)] = true
		prevBase = base
		return base, string(resp.Body), nil
	}

	readPage := func(page pendingPage) error {
		pageCtx, cancelPage := context.WithTimeout(ctx, tocPageBudget)
		defer cancelPage()
		base, body, err := fetch(pageCtx, page.url, page.from)
		if err != nil {
			return err
		}
		if pages == 0 && !explicitTOCURL && firstDetail != nil {
			firstDetail(pageCtx, body, base)
		}
		if pages == 0 && !explicitTOCURL && strings.TrimSpace(rules.BookInfoTOCURL) != "" {
			engine.ResetVars()
			engine.SetVariable("baseUrl", base)
			next, err := engine.EvalNextURL(pageCtx, rules.BookInfoTOCURL, body)
			if err != nil {
				return err
			}
			if next != "" {
				target := resolveURL(base, next)
				if validateHTTPURL(target) != nil {
					return fmt.Errorf("%w: invalid book info toc page", sandbox.ErrRuleExecution)
				}
				if tocPageKey(target) != tocPageKey(base) {
					base, body, err = fetch(pageCtx, target, base)
					if err != nil {
						return err
					}
				}
			}
		}
		pages++
		engine.ResetVars()
		engine.SetVariable("baseUrl", base)
		nodes, err := engine.EvalListNodes(pageCtx, chapterList, body)
		if err != nil {
			return err
		}
		if len(nodes) == 0 {
			return fmt.Errorf("%w: no chapters extracted (rule mismatch or empty toc)", sandbox.ErrRuleExecution)
		}

		for _, node := range nodes {
			engine.ResetVars()
			engine.SetVariable("baseUrl", base)
			title, err := engine.EvalField(pageCtx, node, rules.ChapterName)
			if err != nil {
				return err
			}
			rawURL, err := engine.EvalField(pageCtx, node, rules.ChapterUrl)
			if err != nil {
				return err
			}

			isVolume := evalFlag(pageCtx, engine, node, rules.IsVolume)
			if strings.TrimSpace(title) == "" || (!isVolume && (strings.TrimSpace(rawURL) == "" || validateHTTPURL(resolveURL(base, rawURL)) != nil)) {
				return fmt.Errorf("%w: invalid toc chapter", sandbox.ErrRuleExecution)
			}
			chapter := repository.Chapter{
				Title:           strings.TrimSpace(title),
				URL:             resolveURL(base, rawURL),
				IsVolume:        isVolume,
				IsVIP:           evalFlag(pageCtx, engine, node, rules.IsVIP),
				WordCount:       0,
				PublishedAt:     parseTOCTime(evalText(pageCtx, engine, node, rules.UpdateTime)),
				NormalizedTitle: "",
			}
			if isVolume {
				chapter.NormalizedTitle = textnorm.NormalizeChapterTitle(chapter.Title)
			} else {
				chapter.NormalizedTitle = textnorm.NormalizeChapter(chapter.Title)
			}
			out = append(out, chapter)
		}

		// Optional fields swallow evaluation errors, so an expired page must be
		// rejected here rather than returned with silently missing flags.
		if err := pageCtx.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(rules.NextTocURL) == "" {
			return nil
		}
		engine.SetVariable("baseUrl", base)
		candidates, err := engine.EvalNextURLs(pageCtx, rules.NextTocURL, body)
		if err != nil {
			return err
		}
		if err := pageCtx.Err(); err != nil {
			return err
		}
		for _, candidate := range candidates {
			if err := pageCtx.Err(); err != nil {
				return err
			}
			next := resolveURL(base, candidate)
			if validateHTTPURL(next) != nil {
				return fmt.Errorf("%w: invalid toc next page", sandbox.ErrRuleExecution)
			}
			nextKey := tocPageKey(next)
			if visited[nextKey] {
				if len(candidates) == 1 {
					return fmt.Errorf("%w: toc pagination cycle", sandbox.ErrRuleExecution)
				}
				continue
			}
			if queued[nextKey] {
				continue
			}
			// Bound the queue before appending, not just the number of fetches.
			if pages+len(queue) >= maxTOCPages {
				return fmt.Errorf("%w: toc pagination limit reached", sandbox.ErrRuleExecution)
			}
			queued[nextKey] = true
			queue = append(queue, pendingPage{url: next, from: base})
		}
		if err := pageCtx.Err(); err != nil {
			return err
		}
		return nil
	}

	for len(queue) != 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page := queue[0]
		queue = queue[1:]
		key := tocPageKey(page.url)
		delete(queued, key)
		// A previous redirect may already have resolved to a listed page.
		if visited[key] {
			continue
		}
		if pages == maxTOCPages {
			return nil, fmt.Errorf("%w: toc pagination limit reached", sandbox.ErrRuleExecution)
		}
		if pages > 0 {
			if err := s.sleep(ctx, tocPageDelay); err != nil {
				return nil, err
			}
		}
		if err := readPage(page); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reverseOrder {
		slices.Reverse(out)
	}
	out = keepLastTOCChapters(out)
	var chapterIndex int32
	for i := range out {
		ch := &out[i]
		ch.SortOrder = int32(i)
		if ch.IsVolume {
			ch.URLHash = fmt.Sprintf("volume:%d", i)
		} else {
			ch.URLHash = sha256Hex(ch.URL)
			idx := chapterIndex
			ch.ChapterIndex = &idx
			chapterIndex++
		}
	}
	if chapterIndex == 0 {
		return nil, fmt.Errorf("%w: no readable chapters extracted", sandbox.ErrRuleExecution)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// hasTOCURLConflict detects remaining same-URL readable rows after exact
// deduplication. The existing ReplaceTOC transaction remains authoritative.
func hasTOCURLConflict(rows []repository.Chapter) bool {
	seen := make(map[string]bool, len(rows))
	for _, ch := range rows {
		if ch.IsVolume {
			continue
		}
		if seen[ch.URL] {
			return true
		}
		seen[ch.URL] = true
	}
	return false
}

// keepLastTOCChapters drops exact repeated readable rows from earlier positions.
// Conflicting metadata at the same URL remains visible to ReplaceTOC, and
// volume rows never participate in this deduplication.
func keepLastTOCChapters(rows []repository.Chapter) []repository.Chapter {
	type chapterIdentity struct {
		url, title, normalizedTitle string
		vip                         bool
		wordCount                   int32
		publishedAt                 time.Time
		hasPublishedAt              bool
	}
	seen := make(map[chapterIdentity]bool)
	// Compact backwards inside the same allocation, then retain original order.
	write := len(rows)
	for i := len(rows) - 1; i >= 0; i-- {
		ch := rows[i]
		if !ch.IsVolume {
			key := chapterIdentity{url: ch.URL, title: ch.Title, normalizedTitle: ch.NormalizedTitle, vip: ch.IsVIP, wordCount: ch.WordCount}
			if ch.PublishedAt != nil {
				key.publishedAt, key.hasPublishedAt = ch.PublishedAt.UTC(), true
			}
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		write--
		rows[write] = ch
	}
	clear(rows[:write])
	return rows[write:]
}

func tocPageKey(raw string) string {
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	scheme, authorityAndRest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	end := strings.IndexAny(authorityAndRest, "/?")
	if end < 0 {
		end = len(authorityAndRest)
	}
	authority := authorityAndRest[:end]
	hostStart := strings.LastIndexByte(authority, '@') + 1
	// Scheme and host case variations identify the same page; path and
	// query retain their exact bytes, and the fetched URL is never rewritten.
	return strings.ToLower(scheme) + "://" + authority[:hostStart] +
		strings.ToLower(authority[hostStart:]) + authorityAndRest[end:]
}

// evalText 求值可选规则；规则为空或求值失败返回空串。
func evalText(ctx context.Context, engine *parser.Engine, node parser.RuleNode, rule string) string {
	if strings.TrimSpace(rule) == "" {
		return ""
	}
	v, err := engine.EvalField(ctx, node, rule)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// evalFlag 求值布尔型规则：空规则默认 false；"true"/"1"/"yes" 视为真。
func evalFlag(ctx context.Context, engine *parser.Engine, node parser.RuleNode, rule string) bool {
	v := strings.ToLower(evalText(ctx, engine, node, rule))
	return v == "true" || v == "1" || v == "yes"
}

// parseTOCTime 支持 RFC3339、带明确时区的 HTML 分钟格式及既有日期格式；
// 相对时间或解析失败一律返回 nil。
func parseTOCTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "2006-01-02T15:04Z07:00", "2006-01-02 15:04Z07:00"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return &t
		}
	}
	// HTML timestamps may omit the colon in an explicit numeric offset.
	// Validate that offset before passing this additional spelling to Parse.
	if len(raw) > 5 {
		zone := raw[len(raw)-5:]
		if (zone[0] == '+' || zone[0] == '-') &&
			zone[1] >= '0' && zone[1] <= '2' && zone[2] >= '0' && zone[2] <= '9' &&
			(zone[1] != '2' || zone[2] <= '3') &&
			zone[3] >= '0' && zone[3] <= '5' && zone[4] >= '0' && zone[4] <= '9' {
			for _, layout := range []string{"2006-01-02T15:04:05-0700", "2006-01-02 15:04:05-0700", "2006-01-02T15:04-0700", "2006-01-02 15:04-0700"} {
				if t, err := time.Parse(layout, raw); err == nil {
					return &t
				}
			}
		}
	}
	return nil
}

// lastReadable 找最后一个非卷名的可读章节。
func lastReadable(chapters []repository.Chapter) *repository.Chapter {
	for i := len(chapters) - 1; i >= 0; i-- {
		if !chapters[i].IsVolume && chapters[i].ChapterIndex != nil {
			return &chapters[i]
		}
	}
	return nil
}

// sha256Hex 返回 URL 的 sha256 十六进制摘要（url_hash）。
func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// tocRules 是 rules.toc（或扁平 ruleToc*）解析结果。
type tocRules struct {
	ChapterList    string
	ChapterName    string
	ChapterUrl     string
	IsVolume       string
	IsVIP          string
	UpdateTime     string
	NextTocURL     string
	BookInfoTOCURL string
}

// parseTOCRules 优先读取结构化 rules.toc 对象，缺失时回退扁平 ruleToc* 与 ruleToc 嵌套。
func parseTOCRules(raw json.RawMessage) tocRules {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return tocRules{}
	}
	var out tocRules
	if nested, ok := obj["toc"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(nested, &m) == nil {
			out.ChapterList = rawText(m, "chapterList")
			out.ChapterName = rawText(m, "chapterName")
			out.ChapterUrl = rawText(m, "chapterUrl")
			out.IsVolume = rawText(m, "isVolume")
			out.IsVIP = rawText(m, "isVip")
			out.UpdateTime = rawText(m, "updateTime")
			out.NextTocURL = rawText(m, "nextTocUrl")
		}
	}
	if strings.TrimSpace(out.ChapterList) == "" {
		out.ChapterList = firstNonEmpty(rawText(obj, "ruleTocChapterList"), nestedText(obj, "ruleToc", "chapterList"))
	}
	if strings.TrimSpace(out.ChapterName) == "" {
		out.ChapterName = firstNonEmpty(rawText(obj, "ruleTocChapterName"), nestedText(obj, "ruleToc", "chapterName"))
	}
	if strings.TrimSpace(out.ChapterUrl) == "" {
		out.ChapterUrl = firstNonEmpty(rawText(obj, "ruleTocChapterUrl"), nestedText(obj, "ruleToc", "chapterUrl"))
	}
	if out.IsVolume == "" {
		out.IsVolume = firstNonEmpty(rawText(obj, "ruleTocIsVolume"), nestedText(obj, "ruleToc", "isVolume"))
	}
	if out.IsVIP == "" {
		out.IsVIP = firstNonEmpty(rawText(obj, "ruleTocIsVip"), nestedText(obj, "ruleToc", "isVip"))
	}
	if out.UpdateTime == "" {
		out.UpdateTime = firstNonEmpty(rawText(obj, "ruleTocUpdateTime"), nestedText(obj, "ruleToc", "updateTime"))
	}
	if strings.TrimSpace(out.NextTocURL) == "" {
		out.NextTocURL = firstNonEmpty(rawText(obj, "ruleTocNextTocUrl"), nestedText(obj, "ruleToc", "nextTocUrl"))
	}
	out.BookInfoTOCURL = firstNonEmpty(nestedText(obj, "bookInfo", "tocUrl"), rawText(obj, "ruleBookInfoTocUrl"), nestedText(obj, "ruleBookInfo", "tocUrl"))
	return out
}
