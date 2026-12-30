package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

// ErrUnprocessable 表示请求语义不可处理（契约 422），例如本地书预热、
// 缺少可用活跃书源、addMapping 的源不可用。
var ErrUnprocessable = errors.New("unprocessable request")

// ErrMappingActive 表示禁止删除当前活跃书源映射（契约 409）。
var ErrMappingActive = errors.New("cannot delete active source mapping")

// ErrJobFinal 表示任务已处于终态，无法取消（契约 409）。
var ErrJobFinal = errors.New("job already in final state")

// ErrJobActive 表示该书该源已有进行中的 full_cache 任务（契约 409）。
var ErrJobActive = errors.New("job already active")

// ErrRelocationFailed 表示多源预热的目标源不可用（不在 mappings / 无章节），契约 422 relocation_failed。
var ErrRelocationFailed = errors.New("relocation failed")

// CacheBookInput 是 POST /books/{bookId}/cache 的业务入参。
type CacheBookInput struct {
	FromChapter *int
	ToChapter   *int
	SourceID    *uuid.UUID
}

// JobService 负责后台异步任务的创建、查询、取消与执行（full_cache / toc_refresh / chapter_prefetch / source_health）。
type JobService struct {
	pool     transactionPool
	jobs     *repository.JobRepository
	books    *repository.BookRepository
	sources  *repository.SourceRepository
	chapters *repository.ChapterRepository
	content  *ContentService
	toc      *TOCService
	health   *SourceHealthService
	wp       *WorkerPool
	log      *slog.Logger
	onMetric func(jobType, status string)

	mu   sync.Mutex
	runs map[repository.JobClaim]context.CancelFunc
}

// NewJobService 构造任务服务（log 为 nil 时回退默认 logger）。
func NewJobService(pool *pgxpool.Pool, content *ContentService, wp *WorkerPool, log *slog.Logger) *JobService {
	if log == nil {
		log = slog.Default()
	}
	s := &JobService{
		pool:     pool,
		jobs:     repository.NewJobRepository(),
		books:    repository.NewBookRepository(),
		sources:  repository.NewSourceRepository(),
		chapters: repository.NewChapterRepository(),
		content:  content,
		health:   NewSourceHealthService(pool, log),
		wp:       wp,
		log:      log,
		runs:     make(map[repository.JobClaim]context.CancelFunc),
	}
	if wp != nil {
		wp.registerService(s)
	}
	return s
}

// WithTOC 注入目录服务以支持 toc_refresh 任务。
func (s *JobService) WithTOC(toc *TOCService) *JobService {
	s.toc = toc
	return s
}

// WithHealth 注入书源健康度服务以支持 source_health 任务。
func (s *JobService) WithHealth(h *SourceHealthService) *JobService {
	s.health = h
	return s
}

// WithJobMetric 注入任务状态指标回调。
func (s *JobService) WithJobMetric(fn func(jobType, status string)) *JobService {
	s.onMetric = fn
	return s
}

func (s *JobService) recordMetric(jobType, status string) {
	if s.onMetric != nil {
		s.onMetric(jobType, status)
	}
}

// StartWorkers 启动内部 Worker 池（测试与 main.go 均可调用）。
func (s *JobService) StartWorkers(ctx context.Context) {
	if s.wp != nil {
		s.wp.Start(ctx)
	}
}

// StopWorkers 优雅停止 Worker 池。
func (s *JobService) StopWorkers(ctx context.Context) {
	if s.wp != nil {
		s.wp.Shutdown(ctx)
	}
}

// Notify 唤醒 Worker（测试可直接调用以加速）。
func (s *JobService) Notify() {
	if s.wp != nil {
		s.wp.Notify()
	}
}

func validateCacheBookInput(in CacheBookInput) error {
	if (in.FromChapter != nil && (*in.FromChapter < 0 || *in.FromChapter > math.MaxInt32)) ||
		(in.ToChapter != nil && (*in.ToChapter < 0 || *in.ToChapter > math.MaxInt32)) {
		return fmt.Errorf("%w: chapter bounds must be between 0 and %d", repository.ErrInvalidArgument, math.MaxInt32)
	}
	if in.FromChapter != nil && in.ToChapter != nil && *in.FromChapter > *in.ToChapter {
		return fmt.Errorf("%w: from_chapter must be <= to_chapter", repository.ErrInvalidArgument)
	}
	return nil
}

// CacheBook 创建整本预热任务：校验归属/本地书/书源，单书防重，插入 queued 后唤醒 Worker。
func (s *JobService) CacheBook(ctx context.Context, userID, bookID uuid.UUID, in CacheBookInput) (*repository.Job, error) {
	if err := validateCacheBookInput(in); err != nil {
		return nil, err
	}
	if s.content == nil || s.content.cache == nil {
		return nil, fmt.Errorf("%w: chapter cache unavailable", ErrUnprocessable)
	}
	book, err := s.books.Get(ctx, s.pool, userID, bookID)
	if err != nil {
		return nil, err
	}
	if book.BookType == repository.BookTypeLocal {
		return nil, fmt.Errorf("%w: local books cannot be cached from network", ErrUnprocessable)
	}

	// S5-2 五层门禁（顺序固定）：① 活跃源存在 ② 目标源缺省=活跃源
	// ③ 目标源 ∈ mappings（活跃源缺失映射时容忍并 Warn）④ 目标源可用 ⑤ 目标源有可读章节。
	if book.ActiveSourceID == nil {
		return nil, fmt.Errorf("%w: no active source", ErrUnprocessable)
	}
	activeSourceID := *book.ActiveSourceID
	targetSourceID := activeSourceID
	if in.SourceID != nil {
		targetSourceID = *in.SourceID
	}

	// ③ 目标源必须已绑定到该书；显式非活跃源严格要求，活跃源映射缺失仅 Warn（数据不一致容忍）。
	inMappings, err := s.jobs.HasMappingForSource(ctx, s.pool, userID, bookID, targetSourceID)
	if err != nil {
		return nil, err
	}
	if !inMappings {
		if targetSourceID != activeSourceID {
			return nil, fmt.Errorf("%w: source %s not bound to book %s", ErrRelocationFailed, targetSourceID, bookID)
		}
		s.log.Warn("active source mapping missing; data inconsistency tolerated for default preheat",
			"book_id", bookID, "source_id", targetSourceID)
	}

	// ④ 目标源必须存在且启用。
	src, err := s.sources.Get(ctx, s.pool, userID, targetSourceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, fmt.Errorf("%w: target source not found", ErrUnprocessable)
		}
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: target source disabled", ErrUnprocessable)
	}

	// ⑤ 目标源必须有可读章节（chapter_index IS NOT NULL），否则无法预热。
	readable, err := s.chapters.HasOwnedReadable(ctx, s.pool, userID, bookID, targetSourceID)
	if err != nil {
		return nil, err
	}
	if !readable {
		return nil, fmt.Errorf("%w: target source has no readable chapters", ErrRelocationFailed)
	}
	sourceID := src.ID

	// v1.3（DEF-CODE-06）+ S5-2：查重与入队原子化，锁粒度改为 (book, source)，
	// 同书不同源可并行入队；同书同源第二次仍返回 409。
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		bounded, release := jobControlContext(ctx, jobRollbackLimit, time.Time{}, true)
		defer release()
		if err := tx.Rollback(bounded); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			s.log.Warn("cache enqueue transaction rollback was not confirmed")
		}
	}()

	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('cache:' || $1::text || ':' || $2::text, 0))`,
		bookID.String(), sourceID.String(),
	); err != nil {
		return nil, fmt.Errorf("acquire advisory lock: %w", err)
	}

	busy, err := s.jobs.HasActiveFullCache(ctx, tx, userID, bookID, sourceID)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, fmt.Errorf("%w: full cache job already queued or running", ErrJobActive)
	}

	payload := map[string]any{
		"book_id":   bookID.String(),
		"source_id": sourceID.String(),
	}
	if in.FromChapter != nil {
		payload["from_chapter"] = *in.FromChapter
	}
	if in.ToChapter != nil {
		payload["to_chapter"] = *in.ToChapter
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	job, err := s.jobs.Create(ctx, tx, userID, "full_cache", raw)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit cache job: %w", err)
	}
	s.recordMetric("full_cache", "queued")
	// 任务已在 DB 权威队列中；Notify 只是唤醒优化（丢失由 5s ticker 兜底）。
	s.Notify()
	return job, nil
}

// Get 读取任务。
func (s *JobService) Get(ctx context.Context, userID, jobID uuid.UUID) (*repository.Job, error) {
	bounded, release := jobControlContext(ctx, jobReadLimit, time.Time{}, false)
	defer release()
	return s.jobs.GetByID(bounded, s.pool, userID, jobID)
}

// Cancel applies the owner's queued/running transition, then signals only the
// exact locally registered execution named by its confirmed row.
func (s *JobService) Cancel(ctx context.Context, userID, jobID uuid.UUID) error {
	writeCtx, cancel := jobControlContext(ctx, jobFinishLimit, time.Time{}, false)
	var job *repository.Job
	err := boundedJobWrite(writeCtx, s.pool, func(writeCtx context.Context, q repository.Querier) error {
		var err error
		job, err = s.jobs.CancelConfirmed(writeCtx, q, userID, jobID)
		return err
	})
	cancel()
	if errors.Is(err, repository.ErrNotFound) {
		readCtx, release := jobControlContext(ctx, jobReadLimit, time.Time{}, false)
		defer release()
		if _, readErr := s.jobs.GetByID(readCtx, s.pool, userID, jobID); readErr != nil {
			return readErr
		}
		return fmt.Errorf("%w: job state changed", ErrJobFinal)
	}
	if err != nil {
		return err
	}
	if job.WorkerID != nil {
		claim := repository.JobClaim{ID: job.ID, WorkerID: *job.WorkerID, Attempts: job.Attempts}
		s.mu.Lock()
		stop := s.runs[claim]
		s.mu.Unlock()
		if stop != nil {
			stop()
		}
	}
	s.recordMetric(job.Type, "canceled")
	return nil
}

func (s *JobService) executableKinds() []string {
	var kinds []string
	fullCacheEnabled := false
	if s.content != nil && s.content.ft != nil {
		if s.content.cache != nil {
			kinds = append(kinds, "full_cache", "chapter_prefetch")
			fullCacheEnabled = true
		}
		if s.health != nil {
			kinds = append(kinds, "source_health")
		}
	}
	if !fullCacheEnabled && s.content != nil && s.content.storage != nil {
		kinds = append(kinds, "full_cache")
	}
	if s.toc != nil && s.toc.ft != nil {
		kinds = append(kinds, "toc_refresh")
	}
	return kinds
}

// JobExecutionWindow is the execution budget, not evidence of a
// completed or abandoned claim. Unknown kinds must not be inferred safe.
func JobExecutionWindow(kind string) time.Duration {
	switch kind {
	case "full_cache", "chapter_prefetch":
		return 60 * time.Minute
	case "toc_refresh":
		return 2 * time.Minute
	case "source_health":
		return 15 * time.Second
	default:
		return 0
	}
}

// ExecuteJob only accepts the snapshot delivered by the local successful
// WorkerPool claim. A job ID alone does not confer execution authority.
func (s *JobService) ExecuteJob(ctx context.Context, jobID uuid.UUID) error {
	x, ok := ctx.Value(jobExecutionKey{}).(*jobExecution)
	if !ok || x.claim.ID != jobID || x.pool != s.wp || !x.entered.CompareAndSwap(false, true) {
		return repository.ErrJobOwnership
	}
	if err := checkJobExecution(ctx, s.jobs, s.pool, x); err != nil {
		return err
	}
	window := JobExecutionWindow(x.job.Type)
	if window == 0 {
		return repository.ErrJobOwnership
	}
	jobCtx, expire := context.WithTimeoutCause(ctx, window, errJobWindowExpired)
	defer expire()

	x.reportRunning(s)
	if jobCtx.Err() != nil {
		return s.stopExecution(jobCtx, x, true)
	}
	switch x.job.Type {
	case "full_cache":
		return s.executeFullCache(jobCtx, x, 0)
	case "chapter_prefetch":
		return s.executeFullCache(jobCtx, x, 20)
	case "toc_refresh":
		return s.executeTOCRefresh(jobCtx, x)
	case "source_health":
		return s.executeSourceHealth(jobCtx, x)
	default:
		return repository.ErrJobOwnership
	}
}

func (s *JobService) registerRun(claim repository.JobClaim, cancel context.CancelFunc) func() {
	s.mu.Lock()
	s.runs[claim] = cancel
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.runs, claim)
		s.mu.Unlock()
	}
}

func (s *JobService) finishJob(ctx context.Context, x *jobExecution, status string, write func(context.Context, repository.Querier) error) error {
	if err := writeJobTerminal(ctx, s.jobs, s.pool, x, write); err != nil {
		return err
	}
	s.recordMetric(x.job.Type, status)
	return nil
}

func (s *JobService) failJob(ctx context.Context, x *jobExecution, code, message string) error {
	return s.finishJob(ctx, x, "failed", func(writeCtx context.Context, q repository.Querier) error {
		return s.jobs.MarkFailed(writeCtx, q, x.claim.ID, code, message, x.claim)
	})
}

func (s *JobService) succeedJob(ctx context.Context, x *jobExecution, progress int16, result map[string]any) error {
	return s.finishJob(ctx, x, "succeeded", func(writeCtx context.Context, q repository.Querier) error {
		return s.jobs.MarkSucceeded(writeCtx, q, x.claim.ID, progress, result, x.claim)
	})
}

func isLocalBookCleanupJob(job *repository.Job) bool {
	if job == nil || job.Type != "full_cache" || len(job.Payload) == 0 {
		return false
	}
	var p struct {
		Op string `json:"op"`
	}
	return json.Unmarshal(job.Payload, &p) == nil && p.Op == repository.LocalBookCleanupOp
}

func (s *JobService) stopExecution(ctx context.Context, x *jobExecution, determined bool) error {
	cause := context.Cause(ctx)
	if isLocalBookCleanupJob(x.job) && (errors.Is(cause, errWorkerStopping) || errors.Is(cause, errJobWindowExpired)) {
		return s.requeueLocalBookCleanup(ctx, x, "storage_cleanup_pending", "worker stopped before completing local book cleanup", 5*time.Second)
	}
	if determined && errors.Is(cause, errWorkerStopping) && !x.pool.deadline().IsZero() {
		return s.failJob(ctx, x, "internal_error", "worker stopped before completing the task")
	}
	if determined && errors.Is(cause, errJobWindowExpired) {
		return s.failJob(ctx, x, "job_timeout", "task exceeded its time limit; finished chapters are kept, submit again to continue")
	}
	return cause
}

func (s *JobService) updateJobProgress(ctx context.Context, x *jobExecution, progress int16) error {
	bounded, release := jobControlContext(ctx, jobProgressLimit, x.pool.deadline(), false)
	defer release()
	err := boundedJobWrite(bounded, s.pool, func(writeCtx context.Context, q repository.Querier) error {
		return s.jobs.UpdateProgress(writeCtx, q, x.claim.ID, progress, x.claim)
	})
	if err != nil {
		return jobOutcomeReadback(bounded, s.jobs, s.pool, x, err, false)
	}
	return nil
}

// The service operations also serve requests outside the worker. A local copy
// binds their fetch and health effects to the task without changing shared
// service configuration.
type jobFetchObservation struct {
	fetcher Fetcher
	failure error
}

func (f *jobFetchObservation) Get(ctx context.Context, addr string, headers http.Header) (*fetcher.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	response, err := f.fetcher.Get(ctx, addr, headers)
	f.failure = err
	return response, err
}

type jobHealthStore struct {
	ctx context.Context
	SourceHealthStore
	attempted bool
	succeeded bool
	uncertain bool
}

func (s *jobHealthStore) RecordSuccess(limit context.Context, userID, sourceID uuid.UUID, ms int32) error {
	return s.report(limit, func(ctx context.Context) error {
		return s.SourceHealthStore.RecordSuccess(ctx, userID, sourceID, ms)
	})
}

func (s *jobHealthStore) RecordFailure(limit context.Context, userID, sourceID uuid.UUID, kind, code, message string, ttl time.Duration) error {
	return s.report(limit, func(ctx context.Context) error {
		return s.SourceHealthStore.RecordFailure(ctx, userID, sourceID, kind, code, message, ttl)
	})
}

func (s *jobHealthStore) report(limit context.Context, write func(context.Context) error) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	deadline, _ := limit.Deadline()
	ctx, cancel := context.WithDeadline(s.ctx, deadline)
	defer cancel()
	s.attempted = true
	err := write(ctx)
	if err != nil {
		s.uncertain = true
		return err
	}
	s.succeeded = true
	return nil
}

func scopedJobHealth(ctx context.Context, original *SourceHealthService) (*SourceHealthService, *jobHealthStore) {
	if original == nil || original.store == nil {
		return original, nil
	}
	store := &jobHealthStore{ctx: ctx, SourceHealthStore: original.store}
	return NewSourceHealthServiceWithStore(store, original.log), store
}

type jobCache struct {
	cache.Cache
	uncertain bool
}

func (c *jobCache) SetEX(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := c.Cache.SetEX(ctx, key, value, ttl)
	c.uncertain = c.uncertain || err != nil
	return err
}

// errJobWindowExpired distinguishes the task's own time limit from shutdown,
// cancellation and lost ownership. Only the former may end the claim here.
var errJobWindowExpired = errors.New("job execution window expired")

var errJobEffectUnconfirmed = errors.New("job side effect could not be confirmed")

// Classify only known source/rule failures, not ambiguous database/cache effects.
func isJobSourceRuleError(err error) bool {
	return errors.Is(err, sandbox.ErrRuleExecution) ||
		errors.Is(err, sandbox.ErrUnsupportedRule) ||
		errors.Is(err, sandbox.ErrSandboxTimeout) ||
		errors.Is(err, sandbox.ErrSandboxOutputLimit) ||
		errors.Is(err, sandbox.ErrSandboxPanic) ||
		errors.Is(err, parser.ErrRuleSyntax) ||
		errors.Is(err, repository.ErrInvalidArgument) ||
		errors.Is(err, fetcher.ErrUnsafeURL) ||
		errors.Is(err, fetcher.ErrSSRFBlocked) ||
		errors.Is(err, fetcher.ErrRateLimit) ||
		errors.Is(err, fetcher.ErrUpstreamError) ||
		errors.Is(err, context.DeadlineExceeded)
}

func isJobSourceTimeout(err error) bool {
	return errors.Is(err, sandbox.ErrSandboxTimeout) || (errors.Is(err, context.DeadlineExceeded) && errors.Is(err, fetcher.ErrUpstreamError))
}

func (s *JobService) executeFullCache(ctx context.Context, x *jobExecution, maxChapters int) error {
	job := x.job
	var p struct {
		Op          string `json:"op"`
		Prefix      string `json:"prefix"`
		Reconcile   bool   `json:"reconcile"`
		BookID      string `json:"book_id"`
		SourceID    string `json:"source_id"`
		FromChapter *int   `json:"from_chapter"`
		ToChapter   *int   `json:"to_chapter"`
	}
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid job payload")
	}
	if maxChapters == 0 && p.Op == repository.LocalBookCleanupOp {
		return s.executeLocalBookCleanup(ctx, x, p.BookID, p.Prefix, p.Reconcile)
	}
	if s.content == nil || s.content.ft == nil {
		return s.failJob(ctx, x, "internal_error", "content executor unavailable")
	}
	payload := CacheBookInput{FromChapter: p.FromChapter, ToChapter: p.ToChapter}
	bookID, err := uuid.Parse(p.BookID)
	if err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid book id in payload")
	}
	sourceID, err := uuid.Parse(p.SourceID)
	if err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid source id in payload")
	}
	if validateCacheBookInput(payload) != nil {
		return s.failJob(ctx, x, "internal_error", "invalid cache chapter range")
	}
	if maxChapters > 0 {
		from := 0
		if p.FromChapter != nil {
			from = *p.FromChapter
		}
		room := math.MaxInt32 - from
		to := from + min(4, room)
		if p.ToChapter != nil {
			to = min(*p.ToChapter, from+min(maxChapters-1, room))
		}
		p.FromChapter, p.ToChapter = &from, &to
	}
	src, err := s.sources.Get(ctx, s.pool, job.UserID, sourceID)
	if ctx.Err() != nil {
		return s.stopExecution(ctx, x, true)
	}
	if errors.Is(err, repository.ErrNotFound) {
		return s.failJob(ctx, x, "internal_error", "source missing")
	}
	if err != nil {
		return err
	}
	// A queued job may start after the user disables the selected source.
	if !src.Enabled {
		return s.failJob(ctx, x, "content_unavailable", "target source disabled")
	}
	var chapters []*repository.Chapter
	var last int32
	if p.ToChapter == nil {
		chapters, err = s.chapters.ListByBookSourceRange(ctx, s.pool, job.UserID, bookID, sourceID, p.FromChapter, nil)
	} else {
		chapters, last, err = s.chapters.ListByBookSourceRangeWithLastIndex(ctx, s.pool, job.UserID, bookID, sourceID, p.FromChapter, *p.ToChapter)
	}
	if ctx.Err() != nil {
		return s.stopExecution(ctx, x, true)
	}
	if err != nil {
		return err
	}
	var skipped int64
	if p.ToChapter != nil {
		var low int64
		if p.FromChapter != nil {
			low = int64(*p.FromChapter)
		}
		skipped = max(0, int64(*p.ToChapter)-max(low, int64(last)+1)+1)
	}
	total := len(chapters)
	attempted, succeeded, sourceTimeouts := 0, 0, 0
	if total > 0 {
		content := *s.content
		fetch := &jobFetchObservation{fetcher: content.ft}
		content.ft = fetch
		health, observedHealth := scopedJobHealth(ctx, content.health)
		content.health = health
		var observedCache *jobCache
		if content.cache != nil {
			observedCache = &jobCache{Cache: content.cache}
			content.cache = observedCache
		}

		for _, chapter := range chapters {
			if ctx.Err() != nil {
				return s.stopExecution(ctx, x, true)
			}
			if err := checkJobExecution(ctx, s.jobs, s.pool, x); err != nil {
				return err
			}
			latestSrc, err := s.sources.Get(ctx, s.pool, job.UserID, sourceID)
			if ctx.Err() != nil {
				return s.stopExecution(ctx, x, true)
			}
			if errors.Is(err, repository.ErrNotFound) || (err == nil && !latestSrc.Enabled) {
				return s.failJob(ctx, x, "content_unavailable", "target source removed or disabled")
			}
			if err != nil {
				return err
			}
			fetch.failure = nil
			failure := content.WarmChapterForSource(ctx, job.UserID, bookID, latestSrc, chapter)
			if observedCache != nil && observedCache.uncertain {
				return errJobEffectUnconfirmed
			}
			if observedHealth != nil && observedHealth.uncertain {
				// A source deleted during this chapter can invalidate the health
				// foreign key. Confirm deletion before making a terminal write.
				if ctx.Err() == nil {
					_, readErr := s.sources.Get(ctx, s.pool, job.UserID, sourceID)
					if errors.Is(readErr, repository.ErrNotFound) {
						return s.failJob(ctx, x, "content_unavailable", "target source removed or disabled")
					}
				}
				return errJobEffectUnconfirmed
			}
			if ctx.Err() != nil {
				return s.stopExecution(ctx, x, true)
			}
			var httpFailure *fetcher.HTTPStatusError
			switch {
			case failure == nil:
				succeeded++
			case errors.Is(failure, sandbox.ErrSandboxQueueTimeout):
				return s.failJob(ctx, x, "service_unavailable", "sandbox queue is busy")
			case isJobSourceTimeout(failure) || isJobSourceTimeout(fetch.failure):
				sourceTimeouts++
			case fetch.failure != nil || errors.As(failure, &httpFailure) || isJobSourceRuleError(failure):
				// A source failure does not stop attempts at other chapters.
			default:
				return failure
			}
			attempted++
			if err := s.updateJobProgress(ctx, x, int16(succeeded*100/total)); err != nil {
				return err
			}
		}
		if succeeded == 0 {
			if sourceTimeouts == attempted {
				return s.failJob(ctx, x, "source_timeout", "source request timed out")
			}
			return s.failJob(ctx, x, "content_unavailable", "all chapters failed to fetch content")
		}
	}
	progress := int16(100)
	if total > 0 {
		progress = int16(succeeded * 100 / total)
	}
	return s.succeedJob(ctx, x, progress, map[string]any{"total": total, "attempted": attempted,
		"succeeded": succeeded, "target_source_id": sourceID.String(), "skipped_out_of_range": skipped})
}

func (s *JobService) executeLocalBookCleanup(ctx context.Context, x *jobExecution, rawBookID, prefix string, reconcile bool) error {
	bookID, err := uuid.Parse(rawBookID)
	if err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid book id in cleanup payload")
	}
	expectedPrefix := "local/" + bookID.String() + "/"
	if prefix == "" {
		prefix = expectedPrefix
	}
	if prefix != expectedPrefix {
		return s.failJob(ctx, x, "internal_error", "invalid cleanup prefix in payload")
	}
	if reconcile {
		if s.pool == nil || s.books == nil {
			return s.requeueLocalBookCleanup(ctx, x, "reconcile_db_unavailable", "database unavailable for local book reconciliation", 15*time.Second)
		}
		_, err := s.books.Get(ctx, s.pool, x.job.UserID, bookID)
		switch {
		case err == nil:
			// Book row exists: the uncertain import actually committed. Retain files.
			return s.succeedJob(ctx, x, 100, map[string]any{"book_id": bookID.String(), "prefix": prefix, "retained": true})
		case !errors.Is(err, repository.ErrNotFound):
			if s.log != nil {
				s.log.Warn("local book reconciliation db lookup failed; requeueing", "job_id", x.job.ID, "book_id", bookID, "err", err)
			}
			return s.requeueLocalBookCleanup(ctx, x, "reconcile_db_unavailable", "database lookup failed during local book reconciliation", 15*time.Second)
		}
	}
	if s.content == nil || s.content.storage == nil {
		return s.requeueLocalBookCleanup(ctx, x, "storage_cleanup_pending", "storage provider unavailable for local book cleanup", 30*time.Second)
	}
	if err := s.content.storage.DeletePrefix(ctx, prefix); err != nil {
		if s.log != nil {
			s.log.Warn("local book storage cleanup failed; requeueing", "job_id", x.job.ID, "book_id", bookID, "err", err)
		}
		delay := localBookCleanupBackoff(x.claim.Attempts, ctx.Err() != nil)
		return s.requeueLocalBookCleanup(ctx, x, "storage_cleanup_pending", "local book file cleanup pending retry", delay)
	}
	return s.succeedJob(ctx, x, 100, map[string]any{"book_id": bookID.String(), "prefix": prefix})
}

func localBookCleanupBackoff(attempts int16, canceled bool) time.Duration {
	if canceled && attempts <= 2 {
		return 5 * time.Second
	}
	switch {
	case attempts <= 1:
		return 30 * time.Second
	case attempts == 2:
		return time.Minute
	case attempts == 3:
		return 2 * time.Minute
	case attempts == 4:
		return 5 * time.Minute
	case attempts == 5:
		return 10 * time.Minute
	default:
		return 15 * time.Minute
	}
}

func (s *JobService) requeueLocalBookCleanup(ctx context.Context, x *jobExecution, code, message string, delay time.Duration) error {
	return writeJobTerminal(ctx, s.jobs, s.pool, x, func(writeCtx context.Context, q repository.Querier) error {
		return s.jobs.RequeueCleanup(writeCtx, q, x.claim.ID, code, message, delay, x.claim)
	})
}

func (s *JobService) executeTOCRefresh(ctx context.Context, x *jobExecution) error {
	if s.toc == nil || s.toc.ft == nil {
		return s.failJob(ctx, x, "internal_error", "toc service unavailable")
	}
	var p struct {
		BookID   string  `json:"book_id"`
		SourceID *string `json:"source_id"`
	}
	if err := json.Unmarshal(x.job.Payload, &p); err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid job payload")
	}
	bookID, err := uuid.Parse(p.BookID)
	if err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid book id in payload")
	}
	var sourceID *uuid.UUID
	if p.SourceID != nil && *p.SourceID != "" {
		sid, err := uuid.Parse(*p.SourceID)
		if err != nil {
			return s.failJob(ctx, x, "internal_error", "invalid source id in payload")
		}
		sourceID = &sid
	}
	if err := checkJobExecution(ctx, s.jobs, s.pool, x); err != nil {
		return err
	}
	toc := *s.toc
	fetch := &jobFetchObservation{fetcher: toc.ft}
	toc.ft = fetch
	health, observation := scopedJobHealth(ctx, toc.health)
	toc.health = health
	toc.budget = tocJobBudget
	writeStarted := false
	toc.onWritePhase = func() { writeStarted = true }
	view, err := toc.GetChapters(ctx, x.job.UserID, bookID, sourceID, true)
	if observation != nil && observation.uncertain {
		return errJobEffectUnconfirmed
	}
	if ctx.Err() != nil && err != nil {
		determined := (fetch.failure != nil && errors.Is(err, fetch.failure)) || !writeStarted
		return s.stopExecution(ctx, x, determined)
	}
	if err != nil {
		if errors.Is(err, sandbox.ErrSandboxQueueTimeout) {
			return s.failJob(ctx, x, "service_unavailable", "sandbox queue is busy")
		}
		if fetch.failure != nil && errors.Is(err, fetch.failure) {
			if isJobSourceTimeout(fetch.failure) {
				return s.failJob(ctx, x, "source_timeout", "source request timed out")
			}
			return s.failJob(ctx, x, "source_request_failed", "toc refresh failed")
		}
		var httpFailure *fetcher.HTTPStatusError
		if isJobSourceTimeout(err) {
			return s.failJob(ctx, x, "source_timeout", "source request timed out")
		}
		if errors.As(err, &httpFailure) || isJobSourceRuleError(err) ||
			errors.Is(err, repository.ErrNotFound) || errors.Is(err, ErrNoMatchingSource) || errors.Is(err, ErrRelocationFailed) {
			return s.failJob(ctx, x, "source_request_failed", "toc refresh failed")
		}
		return err
	}
	return s.succeedJob(ctx, x, 100, map[string]any{"book_id": bookID.String(), "source_id": view.SourceID.String(), "total": view.Total})
}

func (s *JobService) executeSourceHealth(ctx context.Context, x *jobExecution) error {
	if s.content == nil || s.content.ft == nil || s.health == nil {
		return s.failJob(ctx, x, "internal_error", "fetcher unavailable")
	}
	var p struct {
		SourceID string `json:"source_id"`
		ProbeURL string `json:"probe_url"`
	}
	if err := json.Unmarshal(x.job.Payload, &p); err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid job payload")
	}
	sourceID, err := uuid.Parse(p.SourceID)
	if err != nil {
		return s.failJob(ctx, x, "internal_error", "invalid source id in payload")
	}
	src, err := s.sources.Get(ctx, s.pool, x.job.UserID, sourceID)
	if ctx.Err() != nil {
		return s.stopExecution(ctx, x, true)
	}
	if errors.Is(err, repository.ErrNotFound) {
		return s.failJob(ctx, x, "not_found", "source missing")
	}
	if err != nil {
		return err
	}
	if err := checkJobExecution(ctx, s.jobs, s.pool, x); err != nil {
		return err
	}
	target := src.BookSourceURL
	if p.ProbeURL != "" {
		target = p.ProbeURL
	}
	start := time.Now()
	response, err := s.content.ft.Get(sourceFetchContext(ctx, src), target, scopeHeadersForTarget(src.BookSourceURL, target, parseSourceHeaders(src.Header)))
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		return s.stopExecution(ctx, x, true)
	}
	health, observation := scopedJobHealth(ctx, s.health)
	ok := err == nil && response != nil && response.StatusCode < 400
	if ok {
		health.RecordSuccess(x.job.UserID, src.ID, elapsed)
	} else {
		if err == nil && response != nil {
			err = &fetcher.HTTPStatusError{StatusCode: response.StatusCode}
		}
		health.RecordFailure(x.job.UserID, src.ID, err)
	}
	if observation != nil && observation.uncertain {
		return errJobEffectUnconfirmed
	}
	if observation != nil && !observation.attempted && ctx.Err() != nil {
		return s.stopExecution(ctx, x, true)
	}
	return s.succeedJob(ctx, x, 100, map[string]any{"source_id": src.ID.String(), "ok": ok, "elapsed_ms": elapsed.Milliseconds()})
}
