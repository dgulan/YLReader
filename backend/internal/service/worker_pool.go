package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
)

const (
	jobClaimLimit    = 2 * time.Second
	jobReadLimit     = time.Second
	jobProgressLimit = time.Second
	jobFinishLimit   = 3 * time.Second
	jobReadbackLimit = 2 * time.Second
	jobRollbackLimit = 2 * time.Second
	jobObserveLimit  = 2 * time.Second
	jobRenewLimit    = 2 * time.Second
)

var errWorkerStopping = errors.New("job worker stopping")

type jobExecutionKey struct{}

type jobExecution struct {
	pool            *WorkerPool
	job             *repository.Job
	claim           repository.JobClaim
	entered         atomic.Bool
	runningReported atomic.Bool
}

func (x *jobExecution) reportRunning(s *JobService) {
	if x.runningReported.CompareAndSwap(false, true) {
		s.recordMetric(x.job.Type, "running")
	}
}

// JobFailedBeforeEffect is the callback contract for an explicitly determined
// error or panic. An ordinary error or panic does not prove the outcome.
type jobFailureBeforeEffect interface {
	JobFailedBeforeEffect() bool
}

// WorkerPool uses the database as the authoritative queue. Notify only
// shortens the interval between polls.
type WorkerPool struct {
	pool           *pgxpool.Pool
	capacity       int
	wakeCh         chan struct{}
	done           chan struct{}
	wg             sync.WaitGroup
	log            *slog.Logger
	jobs           *repository.JobRepository
	workerID       string
	hostPrefix     string
	reaperInterval time.Duration
	leaseTTL       time.Duration

	mu               sync.Mutex
	execute          func(ctx context.Context, jobID uuid.UUID) error
	service          *JobService
	cancel           context.CancelCauseFunc
	started          bool
	stopping         bool
	shutdownDeadline time.Time
}

func NewWorkerPool(pool *pgxpool.Pool, capacity int, log *slog.Logger) *WorkerPool {
	if log == nil {
		log = slog.Default()
	}
	host, _ := os.Hostname()
	return &WorkerPool{
		pool:           pool,
		capacity:       max(capacity, 1),
		wakeCh:         make(chan struct{}, 1),
		done:           make(chan struct{}),
		log:            log,
		jobs:           repository.NewJobRepository(),
		workerID:       uuid.NewString(),
		hostPrefix:     host,
		reaperInterval: time.Minute,
		leaseTTL:       repository.DefaultJobLeaseTTL,
	}
}

func (wp *WorkerPool) WithReaperInterval(d time.Duration) *WorkerPool {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	if !wp.started && d > 0 {
		wp.reaperInterval = d
	}
	return wp
}

// WithLeaseTTL is a pre-start tuning seam; the minimum accommodates a
// three-tick, 50ms heartbeat interval in short-lease test fixtures.
func (wp *WorkerPool) WithLeaseTTL(d time.Duration) *WorkerPool {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	if !wp.started && d >= 150*time.Millisecond {
		wp.leaseTTL = d
	}
	return wp
}

func (wp *WorkerPool) SetExecuteFunc(fn func(context.Context, uuid.UUID) error) {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	wp.execute = fn
}

func (wp *WorkerPool) registerService(s *JobService) {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	wp.service = s
}

func (wp *WorkerPool) Notify() {
	select {
	case wp.wakeCh <- struct{}{}:
	default:
	}
}

func earlier(a, b time.Time) time.Time {
	if !b.IsZero() && (a.IsZero() || b.Before(a)) {
		return b
	}
	return a
}

func (wp *WorkerPool) deadline() time.Time {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	return wp.shutdownDeadline
}

func jobControlContext(ctx context.Context, maxTime time.Duration, stopAt time.Time, detached bool) (context.Context, context.CancelFunc) {
	deadline := earlier(time.Now().Add(maxTime), stopAt)
	if detached {
		ctx = context.WithoutCancel(ctx)
	} else if parent, ok := ctx.Deadline(); ok {
		deadline = earlier(deadline, parent)
	}
	return context.WithDeadline(ctx, deadline)
}

func (wp *WorkerPool) Start(parent context.Context) {
	wp.mu.Lock()
	if wp.started || wp.stopping {
		wp.mu.Unlock()
		return
	}
	wp.started = true
	ctx, cancel := context.WithCancelCause(parent)
	wp.cancel = cancel
	wp.wg.Add(wp.capacity + 1)
	interval := wp.reaperInterval
	wp.mu.Unlock()

	wp.reapOnce(ctx)
	wp.observeOnce(ctx)
	go wp.observer(ctx, interval)
	for i := 0; i < wp.capacity; i++ {
		go wp.worker(ctx)
	}
	go func() {
		wp.wg.Wait()
		close(wp.done)
	}()
}

func (wp *WorkerPool) observer(ctx context.Context, interval time.Duration) {
	defer wp.wg.Done()
	sweep := time.NewTicker(interval)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			wp.reapOnce(ctx)
			wp.observeOnce(ctx)
		}
	}
}

func (wp *WorkerPool) reapOnce(parent context.Context) {
	ctx, cancel := jobControlContext(parent, jobObserveLimit, wp.deadline(), false)
	defer cancel()
	var reclaimed, rolled int64
	err := boundedJobWrite(ctx, wp.pool, func(writeCtx context.Context, q repository.Querier) error {
		var err error
		reclaimed, err = wp.jobs.ReclaimExpired(writeCtx, q, repository.DefaultLegacyJobMaxAge)
		if err != nil {
			return err
		}
		rolled, err = wp.jobs.RolloverExhaustedCleanups(writeCtx, q)
		return err
	})
	if err != nil {
		if parent.Err() == nil {
			wp.log.Warn("job lease recovery not confirmed")
		}
		return
	}
	if reclaimed > 0 {
		wp.log.Info("expired job leases reclaimed", "count", reclaimed)
	}
	if rolled > 0 {
		wp.log.Info("exhausted local-book cleanup jobs rolled over for reconciliation", "count", rolled)
		wp.Notify()
	}
}

func (wp *WorkerPool) observeOnce(parent context.Context) {
	ctx, cancel := jobControlContext(parent, jobObserveLimit, wp.deadline(), false)
	defer cancel()
	n, exhausted, err := wp.jobs.Observe(ctx, wp.pool)
	if err != nil {
		if parent.Err() == nil {
			wp.log.Warn("job queue observation did not complete")
		}
		return
	}
	if n > 0 {
		wp.log.Info("long-running or unowned jobs observed", "count", n, "host", wp.hostPrefix)
	}
	if exhausted {
		wp.log.Warn("queued job generation exhausted; manual review required")
	}
}

func (wp *WorkerPool) worker(ctx context.Context) {
	defer wp.wg.Done()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		for ctx.Err() == nil && wp.executeNext(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-wp.wakeCh:
		case <-tick.C:
		}
	}
}

func (wp *WorkerPool) executeNext(ctx context.Context) bool {
	wp.mu.Lock()
	fn, svc, stopping, leaseTTL := wp.execute, wp.service, wp.stopping, wp.leaseTTL
	wp.mu.Unlock()
	if stopping || fn == nil || ctx.Err() != nil {
		return false
	}

	kinds := []string{"full_cache"}
	if svc != nil {
		kinds = svc.executableKinds()
	}
	if len(kinds) == 0 {
		return false
	}
	claimCtx, release := jobControlContext(ctx, jobClaimLimit, wp.deadline(), false)
	job, err := wp.jobs.ClaimNextWithLease(claimCtx, wp.pool, wp.workerID, kinds, leaseTTL)
	release()
	if err != nil {
		if !errors.Is(err, repository.ErrNotFound) && ctx.Err() == nil {
			wp.log.Warn("job claim not confirmed")
		}
		return false
	}
	if job.WorkerID == nil || *job.WorkerID != wp.workerID || job.Attempts <= 0 || job.Status != "running" || ctx.Err() != nil {
		wp.log.Warn("job claim not executable", "job_id", job.ID)
		return false
	}
	x := &jobExecution{pool: wp, job: job, claim: repository.JobClaim{ID: job.ID, WorkerID: *job.WorkerID, Attempts: job.Attempts}}
	local, cancel := context.WithCancel(ctx)
	defer cancel()
	if svc != nil {
		defer svc.registerRun(x.claim, cancel)()
	}
	if err := checkJobExecution(local, wp.jobs, wp.pool, x); err != nil {
		wp.log.Warn("job ownership could not be confirmed before execution", "job_id", job.ID)
		return true
	}
	// A heartbeat belongs to this exact claim and is joined on every return,
	// including a recovered executor panic. No detached lease survives a job.
	hbCtx, stopHB := context.WithCancel(local)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		wp.heartbeat(hbCtx, x.claim, leaseTTL, cancel)
	}()
	defer func() {
		stopHB()
		<-hbDone
	}()
	callCtx := context.WithValue(local, jobExecutionKey{}, x)
	determined, err := wp.executeSafe(callCtx, fn, job.ID)
	if svc != nil {
		x.reportRunning(svc)
	}
	if determined && !x.entered.Load() {
		if isLocalBookCleanupJob(job) {
			err = writeJobTerminal(callCtx, wp.jobs, wp.pool, x, func(writeCtx context.Context, q repository.Querier) error {
				return wp.jobs.RequeueCleanup(writeCtx, q, job.ID, "storage_cleanup_pending", "executor stopped before applying local book cleanup", 5*time.Second, x.claim)
			})
		} else {
			result := writeJobTerminal(callCtx, wp.jobs, wp.pool, x, func(writeCtx context.Context, q repository.Querier) error {
				return wp.jobs.MarkFailed(writeCtx, q, job.ID, "internal_error", "executor stopped before applying work", x.claim)
			})
			if result == nil && svc != nil {
				svc.recordMetric(job.Type, "failed")
			}
			err = result
		}
	}
	if err != nil {
		wp.log.Warn("job execution did not confirm completion", "job_id", job.ID)
	}
	return true
}

func (wp *WorkerPool) heartbeat(ctx context.Context, claim repository.JobClaim, leaseTTL time.Duration, cancel context.CancelFunc) {
	interval := max(leaseTTL/3, 50*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			renew, release := jobControlContext(ctx, min(jobRenewLimit, interval), wp.deadline(), false)
			err := boundedJobWrite(renew, wp.pool, func(writeCtx context.Context, q repository.Querier) error {
				return wp.jobs.RenewLease(writeCtx, q, claim, leaseTTL)
			})
			release()
			if errors.Is(err, repository.ErrJobOwnership) {
				cancel()
				return
			}
			if err != nil && ctx.Err() == nil {
				wp.log.Warn("job lease renewal not confirmed", "job_id", claim.ID)
			}
		}
	}
}

func (wp *WorkerPool) executeSafe(ctx context.Context, fn func(context.Context, uuid.UUID) error, id uuid.UUID) (determined bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			known, ok := p.(jobFailureBeforeEffect)
			determined = ok && known.JobFailedBeforeEffect()
			err = errors.New("job executor panicked")
		}
	}()
	err = fn(ctx, id)
	var known jobFailureBeforeEffect
	if candidate, ok := err.(jobFailureBeforeEffect); ok {
		known = candidate
	}
	return known != nil && known.JobFailedBeforeEffect(), err
}

func checkJobExecution(ctx context.Context, jobs *repository.JobRepository, q repository.Querier, x *jobExecution) error {
	read, release := jobControlContext(ctx, jobReadLimit, x.pool.deadline(), false)
	defer release()
	return jobs.CheckClaim(read, q, x.claim)
}

func jobOutcomeReadback(ctx context.Context, jobs *repository.JobRepository, q repository.Querier, x *jobExecution, original error, detached bool) error {
	read, release := jobControlContext(ctx, jobReadbackLimit, x.pool.deadline(), detached)
	defer release()
	row, err := jobs.GetAny(read, q, x.claim.ID)
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return fmt.Errorf("job transition unconfirmed: row disappeared: %w", original)
	case err != nil:
		return fmt.Errorf("job transition unconfirmed: read-back unavailable: %w", original)
	case row.WorkerID == nil || *row.WorkerID != x.claim.WorkerID || row.Attempts != x.claim.Attempts:
		return fmt.Errorf("job transition unconfirmed: different claim: %w", original)
	case row.Status != "running":
		return fmt.Errorf("job transition unconfirmed: row already terminal: %w", original)
	default:
		return fmt.Errorf("job transition unconfirmed: same claim is still running: %w", original)
	}
}

// An ambiguous completion is only observed. Neither the business operation nor
// its terminal write is repeated without proof of the original intent.
func writeJobTerminal(ctx context.Context, jobs *repository.JobRepository, q transactionPool, x *jobExecution, write func(context.Context, repository.Querier) error) error {
	cause := context.Cause(ctx)
	// An expired task window must not also cancel the write that records it.
	detached := errors.Is(cause, errJobWindowExpired) ||
		(errors.Is(cause, errWorkerStopping) && !x.pool.deadline().IsZero())
	writeCtx, release := jobControlContext(ctx, jobFinishLimit, x.pool.deadline(), detached)
	err := boundedJobWrite(writeCtx, q, write)
	release()
	if err == nil {
		return nil
	}
	return jobOutcomeReadback(ctx, jobs, q, x, err, detached)
}

// Bound the server statement as well as the client's wait. A client
// deadline alone cannot stop a blocked backend from writing later.
func boundedJobWrite(ctx context.Context, q transactionPool, write func(context.Context, repository.Querier) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := q.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		rollback, release := jobControlContext(ctx, jobRollbackLimit, time.Time{}, true)
		defer release()
		if rollbackErr := tx.Rollback(rollback); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			err = errors.Join(err, rollbackErr)
		}
	}()
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("job control write requires a deadline")
	}
	remaining := time.Until(deadline).Milliseconds()
	if remaining <= 0 {
		return context.DeadlineExceeded
	}
	if _, err = tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%dms", remaining)); err != nil {
		return err
	}
	if err = write(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// StopAccepting stops workers from claiming new jobs immediately while
// in-flight work prepares to drain under Shutdown.
func (wp *WorkerPool) StopAccepting() {
	wp.mu.Lock()
	wp.stopping = true
	wp.mu.Unlock()
}

func (wp *WorkerPool) Shutdown(ctx context.Context) {
	wp.mu.Lock()
	wp.stopping = true
	if deadline, ok := ctx.Deadline(); ok {
		wp.shutdownDeadline = earlier(wp.shutdownDeadline, deadline)
	}
	cancel, started := wp.cancel, wp.started
	wp.mu.Unlock()
	if !started {
		return
	}
	cancel(errWorkerStopping)
	select {
	case <-wp.done:
	case <-ctx.Done():
		wp.log.Warn("worker shutdown deadline reached; active outcomes require review")
	}
}
