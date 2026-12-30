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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

// 显式选源上限、进程内并发限制和单源预算。
const (
	searchSourceLimit   = 200
	searchConcurrency   = 16
	searchSourceTimeout = 8 * time.Second
)

// Fetcher 是 /search 依赖的窄接口。生产注入 *fetcher.Fetcher；测试注入 mock，
// 避免 httptest.Server 监听 127.0.0.1 被真实 SSRF 拦截。
type Fetcher interface {
	Get(ctx context.Context, url string, header http.Header) (*fetcher.Response, error)
}

// BookItem 是单个书源的搜索结果条目。
type BookItem struct {
	Name          string
	Author        string
	BookURL       string
	TOCURL        string
	CoverURL      string
	Intro         string
	Kind          string
	LatestChapter string
	WordCount     *int
}

// GroupResult 是单个成功书源的结果组。
type GroupResult struct {
	SourceID   uuid.UUID
	SourceName string
	SourceURL  string
	ElapsedMs  int
	Items      []BookItem
}

// SearchFailure 记录单个书源的失败（Err 由 HTTP 层统一映射为错误码）。
type SearchFailure struct {
	SourceID uuid.UUID
	Err      error
}

// SearchOutcome 是 /search 的聚合结果。
type SearchOutcome struct {
	Groups   []GroupResult
	Failures []SearchFailure
}

// SearchService 编排多源并发搜索。
type SearchService struct {
	pool          *pgxpool.Pool
	sources       *repository.SourceRepository
	ft            Fetcher
	sb            *sandbox.Sandbox
	health        *SourceHealthService
	logger        *slog.Logger
	admission     searchAdmission
	diagnostics   bool
	traceKey      uuid.UUID
	onSearchCover func(userID, sourceID uuid.UUID, coverURL string)
}

// WithCoverRegistrar 注入搜索结果封面登记回调，用于绑定受信任的快速封面代理目标。
func (s *SearchService) WithCoverRegistrar(fn func(userID, sourceID uuid.UUID, coverURL string)) *SearchService {
	s.onSearchCover = fn
	return s
}

// NewSearchService 构造搜索服务。
func NewSearchService(pool *pgxpool.Pool, ft Fetcher, sb *sandbox.Sandbox) *SearchService {
	return &SearchService{
		pool:    pool,
		sources: repository.NewSourceRepository(),
		ft:      ft,
		sb:      sb,
		health:  NewSourceHealthService(pool, nil),
		logger:  slog.Default(),
	}
}

// WithHealth 注入自定义书源健康度服务（测试用）。
func (s *SearchService) WithHealth(h *SourceHealthService) *SearchService {
	s.health = h
	return s
}

func (s *SearchService) WithLogger(logger *slog.Logger) *SearchService {
	s.logger = logger
	return s
}

// Search 执行多源并发搜索。部分失败隔离：任何单源失败都只进 Failures。
func (s *SearchService) Search(ctx context.Context, userID uuid.UUID, keyword string, sourceIDs []uuid.UUID, page, pageSize int) (*SearchOutcome, error) {
	return s.SearchProgress(ctx, userID, keyword, sourceIDs, page, pageSize, nil, nil)
}

// SearchProgress reports available groups and completed probes before returning the ranked outcome.
func (s *SearchService) SearchProgress(ctx context.Context, userID uuid.UUID, keyword string, sourceIDs []uuid.UUID, page, pageSize int, onGroup func(GroupResult), onProbe func(int)) (*SearchOutcome, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("%w: keyword is required", repository.ErrInvalidArgument)
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	out := &SearchOutcome{Groups: []GroupResult{}, Failures: []SearchFailure{}}
	sources, early, err := s.pickSources(ctx, userID, sourceIDs)
	if err != nil {
		return nil, err
	}
	out.Failures = append(out.Failures, early...)

	s.searchPreparedSources(ctx, userID, sources, keyword, page, pageSize, out, onGroup, onProbe)
	s.logSearchSummary(ctx, len(sources), out)
	return out, nil
}

func (s *SearchService) logSearchSummary(ctx context.Context, eligible int, out *SearchOutcome) {
	hits, empty, timeouts, upstream, canceled := 0, 0, 0, 0, 0
	examples := make([]string, 0, 3)
	for _, group := range out.Groups {
		if len(group.Items) == 0 {
			empty++
		} else {
			hits++
		}
	}
	for _, failure := range out.Failures {
		kind, code, safeMessage := ClassifySourceFailure(failure.Err)
		var status *fetcher.HTTPStatusError
		switch {
		case errors.Is(failure.Err, context.Canceled):
			canceled++
		case kind == repository.FailureKindTimeout:
			timeouts++
		case errors.As(failure.Err, &status), kind == repository.FailureKindNetwork, kind == repository.FailureKindAuth:
			upstream++
		}
		if len(examples) < 3 {
			examples = append(examples, code+": "+safeMessage)
		}
	}
	s.logger.InfoContext(ctx, "source search summary", "eligible", eligible, "matched", hits, "empty", empty,
		"timeouts", timeouts, "http_network_errors", upstream, "canceled", canceled, "failures", len(out.Failures), "examples", examples)
}

// A default-search eligibility check prepares rules once; explicit sources defer
// decoding until their admitted, time-bounded probe (including invalid rules).
type preparedSearchSource struct {
	source   *repository.BookSource
	rules    *searchRules
	ruleTime time.Duration
}

func prepareSearchSource(src *repository.BookSource) preparedSearchSource {
	start := time.Now()
	rules := parseSearchRules(src.Rules)
	return preparedSearchSource{source: src, rules: &rules, ruleTime: time.Since(start)}
}

func orderSearchSources(sources []preparedSearchSource) []preparedSearchSource {
	ordered := append([]preparedSearchSource(nil), sources...)
	tier := func(count int32) int {
		if count <= 0 {
			return 0
		}
		if count <= 2 {
			return 1
		}
		return 2
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i].source, ordered[j].source
		at, bt := tier(a.FailureCount), tier(b.FailureCount)
		if at != bt {
			return at < bt
		}
		if at != 0 && a.FailureCount != b.FailureCount {
			return a.FailureCount < b.FailureCount
		}
		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}
		if (a.RespondTime > 0) != (b.RespondTime > 0) {
			return a.RespondTime > 0
		}
		if a.RespondTime > 0 && a.RespondTime != b.RespondTime {
			return a.RespondTime < b.RespondTime
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.ID.String() < b.ID.String()
	})
	return ordered
}

func (s *SearchService) searchSources(ctx context.Context, userID uuid.UUID, sources []*repository.BookSource, keyword string, page, pageSize int, out *SearchOutcome, onGroup func(GroupResult), onProbe func(int)) {
	prepared := make([]preparedSearchSource, len(sources))
	for i, src := range sources {
		prepared[i] = preparedSearchSource{source: src}
	}
	s.searchPreparedSources(ctx, userID, prepared, keyword, page, pageSize, out, onGroup, onProbe)
}

func (s *SearchService) searchPreparedSources(ctx context.Context, userID uuid.UUID, sources []preparedSearchSource, keyword string, page, pageSize int, out *SearchOutcome, onGroup func(GroupResult), onProbe func(int)) {
	sources = orderSearchSources(sources)
	type result struct {
		group  GroupResult
		err    error
		weight int32
		trace  *searchSourceTrace
	}
	results := make([]result, len(sources))
	jobs := make(chan int)
	var workers sync.WaitGroup
	var publish sync.Mutex
	completed := 0
	request := searchAdmissionRequest{userID: userID}
	foldedKeyword := foldSearchText(keyword)
	var traceID uuid.UUID
	var queuedAt time.Time
	if s.diagnostics {
		traceID = uuid.New()
		queuedAt = time.Now()
	}
	run := func(index int) (res result) {
		src := sources[index].source
		probeCtx := ctx
		if s.diagnostics {
			res.trace = &searchSourceTrace{Round: traceID, SourceSlot: index + 1, SourceKey: s.traceSourceKey(userID, src.ID)}
			probeCtx = context.WithValue(ctx, searchSourceTraceKey{}, res.trace)
		}
		var waited time.Time
		if res.trace != nil {
			waited = time.Now()
		}
		defer func() {
			if recover() != nil {
				res.err = fmt.Errorf("search source panic")
			}
		}()
		err := s.admission.acquire(ctx, &request)
		if res.trace != nil {
			res.trace.QueueUS = time.Since(queuedAt).Microseconds()
			res.trace.AdmissionUS = time.Since(waited).Microseconds()
		}
		if err != nil {
			res.err = err
			return
		}
		defer s.admission.release()
		start := time.Now()
		if res.trace != nil {
			res.trace.Started = true
			defer func() { res.trace.ExecutionUS = time.Since(start).Microseconds() }()
		}
		items, err := s.searchOneWithRules(probeCtx, sources[index], keyword, page, pageSize)
		if err != nil {
			res.err = err
			return
		}
		sort.SliceStable(items, func(i, j int) bool {
			return searchRelevance(items[i], foldedKeyword) > searchRelevance(items[j], foldedKeyword)
		})
		if len(items) > pageSize {
			items = items[:pageSize]
		}
		if s.onSearchCover != nil {
			for _, item := range items {
				if item.CoverURL != "" {
					s.onSearchCover(userID, src.ID, item.CoverURL)
				}
			}
		}
		res.group = GroupResult{SourceID: src.ID, SourceName: src.BookSourceName, SourceURL: src.BookSourceURL, ElapsedMs: int(time.Since(start).Milliseconds()), Items: items}
		res.weight = src.Weight
		return
	}
	for range min(searchConcurrency, len(sources)) {
		workers.Go(func() {
			for index := range jobs {
				res := run(index)
				if onProbe != nil || (onGroup != nil && res.err == nil && len(res.group.Items) > 0) {
					var pubStart time.Time
					if res.trace != nil {
						pubStart = time.Now()
					}
					publish.Lock()
					if res.trace != nil {
						res.trace.PublishWaitUS = time.Since(pubStart).Microseconds()
						pubStart = time.Now()
					}
					if ctx.Err() == nil {
						if onGroup != nil && res.err == nil && len(res.group.Items) > 0 {
							onGroup(res.group)
						}
						completed++
						if onProbe != nil {
							onProbe(completed)
						}
					}
					publish.Unlock()
					if res.trace != nil {
						res.trace.PublishWorkUS = time.Since(pubStart).Microseconds()
					}
				}
				results[index] = res
			}
		})
	}
dispatch:
	for i := range sources {
		select {
		case jobs <- i:
		case <-ctx.Done():
			for j := i; j < len(sources); j++ {
				results[j].err = ctx.Err()
				if s.diagnostics {
					results[j].trace = &searchSourceTrace{Round: traceID, SourceSlot: j + 1, SourceKey: s.traceSourceKey(userID, sources[j].source.ID), QueueUS: time.Since(queuedAt).Microseconds()}
				}
			}
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	var ranked []result
	for i, res := range results {
		if res.trace != nil {
			s.reportProbe(res.trace, res.err, len(res.group.Items))
		}
		if res.err != nil {
			out.Failures = append(out.Failures, SearchFailure{SourceID: sources[i].source.ID, Err: res.err})
		} else {
			ranked = append(ranked, res)
		}
	}
	score := func(g GroupResult) int {
		if len(g.Items) == 0 {
			return -1
		}
		return searchRelevance(g.Items[0], foldedKeyword)
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if x, y := score(a.group), score(b.group); x != y {
			return x > y
		}
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		return a.group.SourceID.String() < b.group.SourceID.String()
	})
	for _, res := range ranked {
		out.Groups = append(out.Groups, res.group)
	}
}

var searchCaseFolder = cases.Fold() // Stateless; safe across search workers.

func foldSearchText(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			// Compare canonically equivalent spellings without erasing accents
			// or changing the title stored or shown to the reader.
			return norm.NFC.String(searchCaseFolder.String(norm.NFC.String(s)))
		}
	}
	return strings.ToLower(s)
}

// Keep displayed/raw fields unchanged; discard balanced outer book-title
// marks only for title comparisons, never turn an empty title into a match.
func unmarkSearchTitle(folded string) string {
	if !strings.HasPrefix(folded, "《") || !strings.HasSuffix(folded, "》") {
		return folded
	}
	// Count outer shells in a linear scan, including nested pairs. A close
	// followed by another open at depth zero is not a single outer pair.
	middle := folded
	leading, trailing := 0, 0
	for strings.HasPrefix(middle, "《") {
		leading++
		middle = strings.TrimSpace(strings.TrimPrefix(middle, "《"))
	}
	for strings.HasSuffix(middle, "》") {
		trailing++
		middle = strings.TrimSpace(strings.TrimSuffix(middle, "》"))
	}
	depth, pairs := leading, leading
	for _, r := range middle {
		if r == '《' {
			depth++
		} else if r == '》' {
			depth--
		}
		pairs = min(pairs, depth)
	}
	if depth != trailing || pairs <= 0 || middle == "" {
		return folded
	}
	for range pairs {
		folded = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(folded, "《"), "》"))
	}
	return folded
}

func searchRelevance(item BookItem, foldedKeyword string) int {
	title := unmarkSearchTitle(foldSearchText(item.Name))
	titleKeyword := unmarkSearchTitle(foldedKeyword)
	switch {
	case title == titleKeyword:
		return 4
	case strings.HasPrefix(title, titleKeyword):
		return 3
	case strings.Contains(title, titleKeyword):
		return 2
	case strings.Contains(foldSearchText(item.Author), foldedKeyword):
		return 1
	default:
		return 0
	}
}

// pickSources 解析参与搜索的书源：去重、容量防御、单次全查、内存三路分流。
func (s *SearchService) pickSources(ctx context.Context, userID uuid.UUID, sourceIDs []uuid.UUID) ([]preparedSearchSource, []SearchFailure, error) {
	if len(sourceIDs) == 0 {
		list, err := s.sources.ListEnabledForSearch(ctx, s.pool, userID)
		if err != nil {
			return nil, nil, err
		}
		eligible := make([]preparedSearchSource, 0, len(list))
		for _, src := range list {
			prepared := prepareSearchSource(src)
			if strings.TrimSpace(prepared.rules.SearchURL) != "" && strings.TrimSpace(prepared.rules.BookList) != "" {
				eligible = append(eligible, prepared)
			}
		}
		return eligible, nil, nil
	}

	seen := make(map[uuid.UUID]struct{}, len(sourceIDs))
	dedup := make([]uuid.UUID, 0, len(sourceIDs))
	for _, id := range sourceIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedup = append(dedup, id)
	}
	if len(dedup) > searchSourceLimit {
		return nil, nil, fmt.Errorf("%w: at most %d source_ids", repository.ErrInvalidArgument, searchSourceLimit)
	}

	// 一次 SQL 查出全部匹配项（不过滤 enabled，留给内存分流）。
	list, _, err := s.sources.List(ctx, s.pool, userID, repository.SourceListFilter{IDs: dedup, Limit: len(dedup), ExcludeLocal: true})
	if err != nil {
		return nil, nil, err
	}
	found := make(map[uuid.UUID]*repository.BookSource, len(list))
	for _, src := range list {
		found[src.ID] = src
	}

	failures := make([]SearchFailure, 0, len(dedup))
	ok := make([]preparedSearchSource, 0, len(dedup))
	for _, id := range dedup {
		src, exists := found[id]
		switch {
		case !exists:
			failures = append(failures, SearchFailure{SourceID: id, Err: ErrSourceNotFound})
		case !src.Enabled:
			failures = append(failures, SearchFailure{SourceID: id, Err: ErrSourceDisabled})
		default:
			ok = append(ok, preparedSearchSource{source: src})
		}
	}
	return ok, failures, nil
}

// searchOne 抓取并解析单个书源的搜索结果。
func (s *SearchService) searchOne(ctx context.Context, src *repository.BookSource, keyword string, page, pageSize int) ([]BookItem, error) {
	return s.searchOneWithRules(ctx, preparedSearchSource{source: src}, keyword, page, pageSize)
}

func (s *SearchService) searchOneWithRules(ctx context.Context, prepared preparedSearchSource, keyword string, page, pageSize int) ([]BookItem, error) {
	src := prepared.source
	start := time.Now()
	// 单源硬超时：慢源不得拖垮整体搜索预算（部分失败隔离）。
	ctx, cancel := context.WithTimeout(ctx, searchSourceTimeout)
	defer cancel()
	ctx = sourceFetchContext(ctx, src)
	t, _ := ctx.Value(searchSourceTraceKey{}).(*searchSourceTrace)
	var report func(fetcher.SearchFetchAttempt)
	if t != nil {
		report = func(x fetcher.SearchFetchAttempt) { t.Attempts = append(t.Attempts, x) }
	}
	if t != nil {
		ctx = fetcher.WithSearchDiagnostics(ctx, report)
	}
	fail := func(err error) { timedSearchHealth(t, func() { s.health.RecordFailure(src.UserID, src.ID, err) }) }
	ruleStart := time.Now()
	var rules searchRules
	if prepared.rules == nil {
		rules = parseSearchRules(src.Rules)
	} else {
		rules = *prepared.rules
	}
	if rules.SearchURL == "" || rules.BookList == "" {
		if t != nil {
			t.RequestRuleUS = (prepared.ruleTime + time.Since(ruleStart)).Microseconds()
		}
		err := fmt.Errorf("%w: source has no search rule", sandbox.ErrUnsupportedRule)
		fail(err)
		return nil, err
	}

	request, err := s.buildSearchRequest(ctx, src.BookSourceURL, rules.SearchURL, keyword, page)
	if t != nil {
		t.RequestRuleUS = (prepared.ruleTime + time.Since(ruleStart)).Microseconds()
	}
	if err != nil {
		fail(err)
		return nil, err
	}
	target := resolveURL(src.BookSourceURL, request.url)
	headers := scopeHeadersForTarget(src.BookSourceURL, target, mergeHeaders(parseSourceHeaders(src.Header), request.header))
	ctx = fetcher.WithResponseCharset(ctx, request.charset)
	var resp *fetcher.Response
	if request.method == http.MethodGet {
		resp, err = s.ft.Get(ctx, target, headers)
	} else if full, ok := s.ft.(interface {
		Fetch(context.Context, string, string, http.Header, io.Reader) (*fetcher.Response, error)
	}); ok {
		resp, err = full.Fetch(ctx, request.method, target, headers, strings.NewReader(request.body))
	} else {
		err = requestOptionError()
	}
	if err != nil {
		fail(err)
		return nil, err
	}
	if resp == nil {
		return nil, fetcher.ErrUpstreamError
	}
	if resp.StatusCode >= 400 {
		// 4xx/5xx 拦截：绝不把错误页送入 bookList 解析。
		err = fmt.Errorf("%w: upstream status %d", &fetcher.HTTPStatusError{StatusCode: resp.StatusCode}, resp.StatusCode)
		fail(err)
		return nil, err
	}

	base := resp.FinalURL
	if base == "" {
		base = target
	}
	body := string(resp.Body)
	vars := map[string]any{"key": keyword, "page": page}
	parseStart := time.Now()
	items, err := s.parseBookList(ctx, body, base, rules, vars)
	if len(items) == 0 && ctx.Err() == nil && !errors.Is(err, sandbox.ErrSandboxQueueTimeout) {
		// A fragment is client-side navigation, not a different HTTP document.
		requestDocument, _, _ := strings.Cut(target, "#")
		responseDocument, _, _ := strings.Cut(base, "#")
		item, ok, detailErr := s.searchDetail(ctx, rules.detailFields, body, base, keyword, page, !sameContentDocument(requestDocument, responseDocument))
		if detailErr != nil {
			err = detailErr
		} else if ok {
			items, err = []BookItem{item}, nil
		}
	}
	if t != nil {
		t.ParseUS = time.Since(parseStart).Microseconds()
	}
	if ctx.Err() != nil && !errors.Is(err, sandbox.ErrSandboxQueueTimeout) {
		err = ctx.Err()
	}
	if err != nil {
		fail(err)
		return nil, err
	}
	elapsed := time.Since(start)
	timedSearchHealth(t, func() { s.health.RecordSuccess(src.UserID, src.ID, elapsed) })
	return items, nil
}

func (s *SearchService) searchDetail(ctx context.Context, fields map[string]json.RawMessage, body, base, keyword string, page int, redirected bool) (BookItem, bool, error) {
	if ValidateSourceURL(base) != nil {
		return BookItem{}, false, nil
	}
	rule := func(field string) string {
		return firstNonEmpty(nestedText(fields, "bookInfo", field), nestedText(fields, "ruleBookInfo", field))
	}
	engine := parser.New(s.sb)
	engine.SetVariable("baseUrl", base)
	engine.SetVariable("key", keyword)
	engine.SetVariableAny("page", page)
	optional := optionalRuleFields{eval: func(rule string) (string, error) {
		return engine.Eval(ctx, rule, body)
	}}
	evalRule := optional.text
	eval := func(field string) string { return evalRule(rule(field)) }
	name := eval("name")
	if name == "" {
		return BookItem{}, false, optional.err
	}
	author := eval("author")
	folded := foldSearchText(keyword)
	if !redirected && !strings.Contains(foldSearchText(name), folded) &&
		!strings.Contains(foldSearchText(author), folded) {
		return BookItem{}, false, optional.err
	}
	// Keep the search detail's existing priority, then accept the same
	// configured aliases used when loading a book's detail for the shelf.
	coverRule := rule("coverUrl")
	if coverRule == "" {
		// Preserve the exact bookshelf cover-alias fallback order without
		// decoding the same top-level source JSON again.
		coverRule = firstNonEmpty(
			nestedText(fields, "bookInfo", "coverUrl"),
			nestedText(fields, "bookInfo", "coverURL"),
			rawText(fields, "ruleBookInfoCoverUrl"),
			rawText(fields, "ruleBookInfoCoverURL"),
			nestedText(fields, "ruleBookInfo", "coverUrl"),
			nestedText(fields, "ruleBookInfo", "coverURL"),
		)
	}
	cover := firstCoverRuleURL(evalRule(coverRule), base)
	if cover == nil {
		cover = extractBookCover([]byte(body), base)
	}
	// Search detail follows the configured nested rules first, then accepts
	// the flat legacy introduction rule used by bookshelf detail.
	introRule := firstNonEmpty(rule("intro"), rawText(fields, "ruleBookInfoIntro"))
	item := BookItem{
		Name: name, Author: author, BookURL: base, TOCURL: searchTOCURL(base, eval("tocUrl"), base),
		CoverURL: derefString(cover), Intro: evalRule(introRule), Kind: eval("kind"), LatestChapter: eval("lastChapter"),
		WordCount: parseSearchWordCount(eval("wordCount")),
	}
	return item, true, optional.err
}

type searchRules struct {
	SearchURL, BookList, Name, Author, BookURL, TOCURL, CoverURL, Intro, Kind, LastChapter, WordCount string
	detailFields                                                                                      map[string]json.RawMessage
}

// parseSearchRules 优先读取结构化 rules.search 对象，缺失时回退顶层扁平字段。
func parseSearchRules(raw json.RawMessage) searchRules {
	var obj map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &obj) != nil {
		return searchRules{}
	}
	var out searchRules
	// Retain only detail fallback fields, not the full decoded source object.
	for _, key := range []string{"bookInfo", "ruleBookInfo", "ruleBookInfoCoverUrl", "ruleBookInfoCoverURL", "ruleBookInfoIntro"} {
		if value, ok := obj[key]; ok {
			if out.detailFields == nil {
				out.detailFields = make(map[string]json.RawMessage)
			}
			out.detailFields[key] = value
		}
	}
	if nested, ok := obj["search"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(nested, &m) == nil {
			out.SearchURL = rawText(m, "searchUrl")
			out.BookList = rawText(m, "bookList")
			out.Name = rawText(m, "name")
			out.Author = rawText(m, "author")
			out.BookURL = rawText(m, "bookUrl")
			out.TOCURL = rawText(m, "tocUrl")
			out.CoverURL = rawText(m, "coverUrl")
			out.Intro = rawText(m, "intro")
			out.Kind = rawText(m, "kind")
			out.LastChapter = rawText(m, "lastChapter")
			out.WordCount = rawText(m, "wordCount")
		}
	}
	if strings.TrimSpace(out.SearchURL) == "" {
		out.SearchURL = rawText(obj, "searchUrl")
	}
	if strings.TrimSpace(out.BookList) == "" {
		out.BookList = firstNonEmpty(rawText(obj, "ruleSearchList"), nestedText(obj, "ruleSearch", "bookList"))
	}
	if out.Name == "" {
		out.Name = firstNonEmpty(rawText(obj, "ruleSearchName"), nestedText(obj, "ruleSearch", "name"))
	}
	if out.Author == "" {
		out.Author = firstNonEmpty(rawText(obj, "ruleSearchAuthor"), nestedText(obj, "ruleSearch", "author"))
	}
	if out.BookURL == "" {
		out.BookURL = firstNonEmpty(rawText(obj, "ruleSearchBookUrl"), nestedText(obj, "ruleSearch", "bookUrl"))
	}
	if out.TOCURL == "" {
		out.TOCURL = firstNonEmpty(rawText(obj, "ruleSearchTocUrl"), nestedText(obj, "ruleSearch", "tocUrl"))
	}
	if out.CoverURL == "" {
		out.CoverURL = firstNonEmpty(rawText(obj, "ruleSearchCoverUrl"), nestedText(obj, "ruleSearch", "coverUrl"),
			nestedText(obj, "search", "coverURL"), rawText(obj, "ruleSearchCoverURL"), nestedText(obj, "ruleSearch", "coverURL"))
	}
	if out.Intro == "" {
		out.Intro = firstNonEmpty(rawText(obj, "ruleSearchIntro"), nestedText(obj, "ruleSearch", "intro"))
	}
	if out.Kind == "" {
		out.Kind = firstNonEmpty(rawText(obj, "ruleSearchKind"), nestedText(obj, "ruleSearch", "kind"))
	}
	if out.LastChapter == "" {
		out.LastChapter = firstNonEmpty(rawText(obj, "ruleSearchLastChapter"), nestedText(obj, "ruleSearch", "lastChapter"))
	}
	if out.WordCount == "" {
		out.WordCount = firstNonEmpty(rawText(obj, "ruleSearchWordCount"), nestedText(obj, "ruleSearch", "wordCount"))
	}
	return out
}

// expandSearchURL 替换 {{key}}（URL 编码）与 {{page}}；无模板时按 Legado 约定追加参数。
func expandSearchURL(tpl, keyword string, page int) string {
	enc := url.QueryEscape(keyword)
	if strings.Contains(tpl, "{{key}}") || strings.Contains(tpl, "{{page}}") {
		return expandSearchTarget(tpl, enc, strconv.Itoa(page))
	}
	target, fragment, hasFragment := strings.Cut(tpl, "#")
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	target += sep + "searchKey=" + enc + "&page=" + strconv.Itoa(page)
	if hasFragment {
		target += "#" + fragment
	}
	return target
}

// parseBookList 用解析引擎的 RuleNode 列表切分解析 bookList，再对每个节点做
// 字段级求值（M1c：替换原 CSS-MVP，支持 CSS/XPath/JSON/Regex/JS 全模式）。
func (s *SearchService) parseBookList(ctx context.Context, content, baseURL string, rules searchRules, globals ...map[string]any) ([]BookItem, error) {
	if strings.TrimSpace(rules.BookList) == "" {
		return nil, fmt.Errorf("%w: empty bookList", sandbox.ErrUnsupportedRule)
	}
	engine := parser.New(s.sb)
	setGlobals := func() {
		engine.SetVariable("baseUrl", baseURL)
		if len(globals) > 0 {
			for key, value := range globals[0] {
				engine.SetVariableAny(key, value)
			}
		}
	}
	setGlobals()
	nodes, err := engine.EvalListNodes(ctx, rules.BookList, content)
	if err != nil {
		return nil, err
	}
	capHint := min(len(nodes), 256)
	items := make([]BookItem, 0, capHint)
	// Identical repeated result cards should not occupy a second page slot.
	// Keep authors/editions with distinct metadata, even at the same URL.
	type resultIdentity struct {
		BookItem
		wordCount    int
		hasWordCount bool
	}
	seen := make(map[resultIdentity]struct{}, capHint)
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 每个 item 开始时重置一次变量池：item 内字段共享，跨 item 隔离。
		engine.ResetVars()
		setGlobals()
		optional := optionalNodeFields(ctx, engine, node)
		name := optional.text(rules.Name)
		author := optional.text(rules.Author)
		bookURL := resolveURL(baseURL, optional.text(rules.BookURL))
		if optional.err != nil {
			return nil, optional.err
		}
		// 书籍链接与显式目录链接使用相同的输出校验策略。
		if name == "" || ValidateSourceURL(bookURL) != nil {
			continue
		}
		item := BookItem{
			Name:          name,
			Author:        author,
			BookURL:       bookURL,
			TOCURL:        searchTOCURL(baseURL, optional.text(rules.TOCURL), bookURL),
			CoverURL:      derefString(firstCoverRuleURL(optional.text(rules.CoverURL), baseURL)),
			Intro:         optional.text(rules.Intro),
			Kind:          optional.text(rules.Kind),
			LatestChapter: optional.text(rules.LastChapter),
			WordCount:     parseSearchWordCount(optional.text(rules.WordCount)),
		}
		if optional.err != nil {
			return nil, optional.err
		}
		key := resultIdentity{BookItem: item}
		if item.WordCount != nil {
			key.BookItem.WordCount = nil
			key.wordCount, key.hasWordCount = *item.WordCount, true
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		items = append(items, item)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func parseSearchWordCount(value string) *int {
	// Layout whitespace at a unit boundary is not part of the number.
	value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "字"))
	// Fold only typographic digit and decimal variants, not other numeric notation.
	value = strings.Map(func(r rune) rune {
		switch {
		case r >= '０' && r <= '９':
			return r - '０' + '0'
		case r == '．':
			return '.'
		default:
			return r
		}
	}, value)
	places := 4
	scaled, hasUnit := strings.CutSuffix(value, "万")
	if !hasUnit {
		scaled, hasUnit = strings.CutSuffix(value, "萬")
	}
	if !hasUnit {
		scaled, hasUnit = strings.CutSuffix(value, "千")
		places = 3
	}
	if hasUnit {
		whole, fraction, decimal := strings.Cut(strings.TrimSpace(scaled), ".")
		if whole == "" || whole[0] < '0' || whole[0] > '9' || (decimal && fraction == "") {
			return nil
		}
		fraction = strings.TrimRight(fraction, "0")
		if len(fraction) > places {
			return nil
		}
		// Shift the decimal by the unit size with no rounding or intermediate
		// integer multiplication that could overflow.
		value = whole + fraction + strings.Repeat("0", places-len(fraction))
	} else if strings.ContainsAny(value, ",，") {
		value = ungroupSearchWordCount(value)
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

// ungroupSearchWordCount accepts only evenly grouped, unscaled decimal counts.
func ungroupSearchWordCount(value string) string {
	sep := ","
	if !strings.Contains(value, sep) {
		sep = "，"
	}
	var digits strings.Builder
	first := true
	for part := range strings.SplitSeq(value, sep) {
		if (first && (len(part) == 0 || len(part) > 3)) || (!first && len(part) != 3) {
			return ""
		}
		for i := range len(part) {
			if part[i] < '0' || part[i] > '9' {
				return ""
			}
		}
		digits.WriteString(part)
		first = false
	}
	return digits.String()
}

func searchTOCURL(baseURL, ruleValue, bookURL string) string {
	if target := resolveURL(baseURL, ruleValue); target != "" && ValidateSourceURL(target) == nil {
		return target
	}
	return bookURL
}

// Optional fields tolerate missing values and rule errors. Local congestion
// must instead abort the operation before incomplete data is published.
type optionalRuleFields struct {
	eval func(string) (string, error)
	err  error
}

func optionalNodeFields(ctx context.Context, engine *parser.Engine, node parser.RuleNode) optionalRuleFields {
	return optionalRuleFields{eval: func(rule string) (string, error) {
		return engine.EvalField(ctx, node, rule)
	}}
}

func (f *optionalRuleFields) text(rule string) string {
	if f.err != nil || strings.TrimSpace(rule) == "" {
		return ""
	}
	v, err := f.eval(rule)
	if errors.Is(err, sandbox.ErrSandboxQueueTimeout) {
		f.err = err
	}
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// resolveURL 以 base 为基准把相对路径转为绝对 URL；已是绝对 URL 时保留。
func resolveURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	if parsed.IsAbs() || base == "" {
		return ref
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ref
	}
	return baseURL.ResolveReference(parsed).String()
}

func sourceFetchContext(ctx context.Context, src *repository.BookSource) context.Context {
	ctx = withScriptHeaders(ctx, src.BookSourceURL, parseSourceHeaders(src.Header))
	return fetcher.WithSource(ctx, src.ID.String(), derefString(src.ConcurrentRate))
}

func rawText(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func nestedText(obj map[string]json.RawMessage, parent, key string) string {
	raw, ok := obj[parent]
	if !ok {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return rawText(m, key)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
