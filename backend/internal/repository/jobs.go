package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Job 是 jobs 表的一行（后台异步任务）。
type Job struct {
	ID           uuid.UUID
	UserID       uuid.UUID
	Type         string
	Status       string
	Payload      json.RawMessage
	Result       *json.RawMessage
	Progress     int16
	ErrorCode    *string
	ErrorMessage *string
	Attempts     int16
	CreatedAt    time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
	ExpiresAt    *time.Time
	WorkerID     *string
}

const jobColumns = `id, user_id, type, status, payload, result, progress, error_code, error_message,
	attempts, created_at, started_at, finished_at, expires_at, worker_id`

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.UserID, &j.Type, &j.Status, &j.Payload, &j.Result, &j.Progress,
		&j.ErrorCode, &j.ErrorMessage, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.ExpiresAt, &j.WorkerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &j, nil
}

// JobRepository 访问 jobs 表。
type JobRepository struct{}

// NewJobRepository 构造任务仓储。
func NewJobRepository() *JobRepository { return &JobRepository{} }

// Create 插入一条 queued 任务。
func (r *JobRepository) Create(ctx context.Context, q Querier, userID uuid.UUID, jobType string, payload json.RawMessage) (*Job, error) {
	return scanJob(q.QueryRow(ctx, `INSERT INTO jobs (user_id, type, payload)
		VALUES ($1, $2::job_type, $3)
		RETURNING `+jobColumns, userID, jobType, payload))
}

// CreateDelayed 插入一条延迟可认领的 queued 任务（通过 expires_at 表达最早执行时间）。
func (r *JobRepository) CreateDelayed(ctx context.Context, q Querier, userID uuid.UUID, jobType string, payload json.RawMessage, delay time.Duration) (*Job, error) {
	delayMS := delay.Milliseconds()
	if delayMS <= 0 {
		return r.Create(ctx, q, userID, jobType, payload)
	}
	return scanJob(q.QueryRow(ctx, `INSERT INTO jobs (user_id, type, payload, expires_at)
		VALUES ($1, $2::job_type, $3, now() + ($4::bigint * interval '1 millisecond'))
		RETURNING `+jobColumns, userID, jobType, payload, delayMS))
}

// CompleteQueuedCleanup 在导入事务提交或同步清理成功后关闭尚未被认领的内部对账/清理任务。
func (r *JobRepository) CompleteQueuedCleanup(ctx context.Context, q Querier, jobID uuid.UUID) error {
	if jobID == uuid.Nil {
		return nil
	}
	_, err := q.Exec(ctx, `UPDATE jobs
		SET status = 'succeeded', progress = 100, finished_at = now(), expires_at = NULL
		WHERE id = $1 AND status = 'queued' AND COALESCE(payload->>'op', '') = $2`,
		jobID, LocalBookCleanupOp)
	return err
}

// CompleteUnusedReconcileJob atomically closes an import reconciliation job inside
// the import transaction only if no worker has ever claimed it (status='queued'
// and attempts=0). Returns ErrJobOwnership if a worker already claimed or closed it,
// ensuring an import never commits a book whose chapter files were already removed.
func (r *JobRepository) CompleteUnusedReconcileJob(ctx context.Context, q Querier, jobID uuid.UUID) error {
	if jobID == uuid.Nil {
		return nil
	}
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs
		SET status = 'succeeded', progress = 100, finished_at = now(), expires_at = NULL
		WHERE id = $1 AND status = 'queued' AND attempts = 0 AND COALESCE(payload->>'op', '') = $2`,
		jobID, LocalBookCleanupOp))
}

// ExhaustedCleanupSupersededCode marks an exhausted local-book cleanup row that
// was atomically superseded by a fresh claimable reconciliation job.
const ExhaustedCleanupSupersededCode = "attempts_exhausted_superseded"

// RolloverExhaustedCleanups atomically supersedes queued local-book cleanup jobs
// whose SMALLINT attempts counter reached 32767 (and whose backoff window has
// elapsed) by inserting a fresh claimable reconciliation job (attempts=0,
// reconcile=true) while preserving the exhausted row as a failed audit record.
// Must be invoked inside a transaction.
func (r *JobRepository) RolloverExhaustedCleanups(ctx context.Context, q Querier) (int64, error) {
	rows, err := q.Query(ctx, `SELECT id, user_id, payload, attempts FROM jobs
		WHERE type = 'full_cache'
		  AND status = 'queued'
		  AND attempts >= 32767
		  AND (expires_at IS NULL OR expires_at <= now())
		  AND COALESCE(payload->>'op', '') = $1
		ORDER BY created_at, id
		FOR UPDATE SKIP LOCKED
		LIMIT 32`, LocalBookCleanupOp)
	if err != nil {
		return 0, err
	}
	type exhaustedRow struct {
		id       uuid.UUID
		userID   uuid.UUID
		payload  json.RawMessage
		attempts int16
	}
	var pending []exhaustedRow
	for rows.Next() {
		var item exhaustedRow
		if err := rows.Scan(&item.id, &item.userID, &item.payload, &item.attempts); err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	var rolled int64
	for _, item := range pending {
		var fields map[string]any
		if err := json.Unmarshal(item.payload, &fields); err != nil || fields == nil {
			fields = map[string]any{}
		}
		fields["op"] = LocalBookCleanupOp
		// Always re-verify books table before deleting on rollover.
		fields["reconcile"] = true
		fields["superseded_job_id"] = item.id.String()
		nextPayload, err := json.Marshal(fields)
		if err != nil {
			return rolled, err
		}
		successor, err := r.Create(ctx, q, item.userID, "full_cache", nextPayload)
		if err != nil {
			return rolled, err
		}
		auditResult, err := json.Marshal(map[string]any{
			"superseded_by":      successor.ID.String(),
			"exhausted_attempts": item.attempts,
		})
		if err != nil {
			return rolled, err
		}
		if err := checkJobWrite(q.Exec(ctx, `UPDATE jobs
			SET status = 'failed',
			    error_code = $2,
			    error_message = 'cleanup attempt counter exhausted; superseded by fresh reconciliation job',
			    result = $3,
			    finished_at = now(),
			    expires_at = NULL
			WHERE id = $1 AND status = 'queued' AND attempts >= 32767 AND COALESCE(payload->>'op', '') = $4`,
			item.id, ExhaustedCleanupSupersededCode, auditResult, LocalBookCleanupOp)); err != nil {
			return rolled, err
		}
		rolled++
	}
	return rolled, nil
}

// ScheduleQueuedCleanup 调整尚未被认领的内部本地书清理/对账任务的执行延迟。
func (r *JobRepository) ScheduleQueuedCleanup(ctx context.Context, q Querier, jobID uuid.UUID, delay time.Duration) error {
	if jobID == uuid.Nil {
		return nil
	}
	delayMS := delay.Milliseconds()
	if delayMS < 0 {
		delayMS = 0
	}
	_, err := q.Exec(ctx, `UPDATE jobs
		SET expires_at = CASE WHEN $3::bigint > 0 THEN now() + ($3::bigint * interval '1 millisecond') ELSE NULL END
		WHERE id = $1 AND status = 'queued' AND COALESCE(payload->>'op', '') = $2`,
		jobID, LocalBookCleanupOp, delayMS)
	return err
}

// LocalBookCleanupOp marks internal jobs table rows created atomically inside
// local-book deletion so orphaned storage prefixes are cleaned up idempotently.
const LocalBookCleanupOp = "cleanup_local_book"

// GetByID 读取当前用户的任务（排除内部本地书存储清理任务）。
func (r *JobRepository) GetByID(ctx context.Context, q Querier, userID, jobID uuid.UUID) (*Job, error) {
	return scanJob(q.QueryRow(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE id = $1 AND user_id = $2 AND COALESCE(payload->>'op', '') <> $3`, jobID, userID, LocalBookCleanupOp))
}

// GetAny 按 id 读取任务（不限定用户；仅供 Worker 执行时使用）。
func (r *JobRepository) GetAny(ctx context.Context, q Querier, jobID uuid.UUID) (*Job, error) {
	return scanJob(q.QueryRow(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = $1`, jobID))
}

// GetStatus 只读任务状态（ExecuteJob 的取消感知用）。
func (r *JobRepository) GetStatus(ctx context.Context, q Querier, jobID uuid.UUID) (string, error) {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, jobID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	return status, nil
}

// HasActiveFullCache 判断该书 + 目标源是否已有进行中的 full_cache 任务。
// S5-2 起防重粒度为 (book, source)：同书不同源可并行预热。
func (r *JobRepository) HasActiveFullCache(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs
		WHERE user_id = $1 AND type = 'full_cache' AND status IN ('queued','running')
		  AND COALESCE(payload->>'op', '') <> $4
		  AND payload->>'book_id' = $2 AND payload->>'source_id' = $3)`,
		userID, bookID.String(), sourceID.String(), LocalBookCleanupOp).Scan(&exists)
	return exists, err
}

// HasMappingForSource 判断 (book, source) 是否已建立书源映射（含 pending/stale）。
func (r *JobRepository) HasMappingForSource(ctx context.Context, q Querier, userID, bookID, sourceID uuid.UUID) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM book_source_mappings m
		JOIN books b ON b.id = m.book_id AND b.user_id = $1
		WHERE m.book_id = $2 AND m.source_id = $3)`, userID, bookID, sourceID).Scan(&exists)
	return exists, err
}

// JobClaim is the exact identity issued by ClaimNext for a running row.
type JobClaim struct {
	ID       uuid.UUID
	WorkerID string
	Attempts int16
}

// ErrJobOwnership means that the requested execution transition was not confirmed.
var ErrJobOwnership = errors.New("job claim no longer owns the row")

func (c JobClaim) valid(id uuid.UUID) bool {
	return c.ID == id && id != uuid.Nil && c.WorkerID != "" && c.Attempts > 0
}

// DefaultJobLeaseTTL and DefaultLegacyJobMaxAge govern running-job ownership.
const (
	DefaultJobLeaseTTL     = 2 * time.Minute
	DefaultLegacyJobMaxAge = 2 * time.Hour
)

// ClaimNext increments the generation while the queued row is locked. An
// exhausted generation is left queued for operator inspection.
func (r *JobRepository) ClaimNext(ctx context.Context, q Querier, worker string, kinds []string) (*Job, error) {
	return r.ClaimNextWithLease(ctx, q, worker, kinds, DefaultJobLeaseTTL)
}

// ClaimNextWithLease issues a claim and its lease using the database clock.
func (r *JobRepository) ClaimNextWithLease(ctx context.Context, q Querier, worker string, kinds []string, leaseTTL time.Duration) (*Job, error) {
	if leaseTTL.Milliseconds() <= 0 {
		return nil, errors.New("job lease TTL must be at least one millisecond")
	}
	if worker == "" || len(kinds) == 0 {
		return nil, ErrJobOwnership
	}
	return scanJob(q.QueryRow(ctx, `UPDATE jobs
		SET status = 'running', worker_id = $1, started_at = now(),
		expires_at = now() + ($3::bigint * interval '1 millisecond'), attempts = attempts + 1
		WHERE id = (
			SELECT id FROM jobs
			WHERE status = 'queued' AND (expires_at IS NULL OR expires_at <= now()) AND attempts < 32767 AND type::text = ANY($2::text[])
			ORDER BY created_at, id
			FOR UPDATE SKIP LOCKED LIMIT 1
		) RETURNING `+jobColumns, worker, kinds, leaseTTL.Milliseconds()))
}

// ClaimByID atomically claims a specific queued job (used by synchronous fast-path
// cleanup right after local-book deletion commits).
func (r *JobRepository) ClaimByID(ctx context.Context, q Querier, jobID uuid.UUID, worker string, leaseTTL time.Duration) (*Job, error) {
	if leaseTTL.Milliseconds() <= 0 {
		return nil, errors.New("job lease TTL must be at least one millisecond")
	}
	if jobID == uuid.Nil || worker == "" {
		return nil, ErrJobOwnership
	}
	return scanJob(q.QueryRow(ctx, `UPDATE jobs
		SET status = 'running', worker_id = $2, started_at = now(),
		expires_at = now() + ($3::bigint * interval '1 millisecond'), attempts = attempts + 1
		WHERE id = $1 AND status = 'queued' AND (expires_at IS NULL OR expires_at <= now()) AND attempts < 32767
		RETURNING `+jobColumns, jobID, worker, leaseTTL.Milliseconds()))
}

// RequeueCleanup returns an idempotent local-book cleanup claim back to queued
// with a retry delay so transient storage errors are retried automatically.
func (r *JobRepository) RequeueCleanup(ctx context.Context, q Querier, jobID uuid.UUID, code, message string, retryAfter time.Duration, claims ...JobClaim) error {
	if len(claims) != 1 || !claims[0].valid(jobID) {
		return ErrJobOwnership
	}
	delayMS := retryAfter.Milliseconds()
	if delayMS < 0 {
		delayMS = 0
	}
	claim := claims[0]
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs
		SET status = 'queued', worker_id = NULL, error_code = $2, error_message = $3,
		    expires_at = CASE WHEN $4::bigint > 0 THEN now() + ($4::bigint * interval '1 millisecond') ELSE NULL END
		WHERE id = $1 AND status = 'running' AND worker_id = $5 AND attempts = $6
		  AND COALESCE(payload->>'op', '') = $7`,
		jobID, code, message, delayMS, claim.WorkerID, claim.Attempts, LocalBookCleanupOp))
}

// RenewLease extends only the same running claim; a terminal or replaced claim
// cannot renew. The database clock, not an executor's wall clock, sets expiry.
func (r *JobRepository) RenewLease(ctx context.Context, q Querier, claim JobClaim, leaseTTL time.Duration) error {
	if !claim.valid(claim.ID) {
		return ErrJobOwnership
	}
	if leaseTTL.Milliseconds() <= 0 {
		return errors.New("job lease TTL must be at least one millisecond")
	}
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs
		SET expires_at = now() + ($4::bigint * interval '1 millisecond')
		WHERE id = $1 AND status = 'running' AND worker_id = $2 AND attempts = $3`,
		claim.ID, claim.WorkerID, claim.Attempts, leaseTTL.Milliseconds()))
}

// ReclaimExpired marks conclusively expired or abandoned legacy claims failed.
// Only local book cleanup is requeued. Hostnames are never ownership evidence.
func (r *JobRepository) ReclaimExpired(ctx context.Context, q Querier, legacyMaxAge time.Duration) (int64, error) {
	if legacyMaxAge.Milliseconds() <= 0 {
		return 0, errors.New("legacy job maximum age must be positive")
	}
	// Idempotent local-book storage cleanup jobs must be requeued on lease expiry
	// rather than abandoned, otherwise orphaned files would block Format 2 backups.
	cleanupTag, err := q.Exec(ctx, `UPDATE jobs
		SET status = 'queued', worker_id = NULL, expires_at = NULL,
			error_code = 'storage_cleanup_pending',
			error_message = 'worker lease expired; local book file cleanup requeued'
		WHERE status = 'running'
		AND COALESCE(payload->>'op', '') = $2
		AND ((expires_at IS NOT NULL AND expires_at < now())
			OR worker_id IS NULL
			OR (expires_at IS NULL AND started_at < now() - ($1::bigint * interval '1 millisecond')))`,
		legacyMaxAge.Milliseconds(), LocalBookCleanupOp)
	if err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE jobs
		SET status = 'failed', error_code = 'worker_lease_expired',
			error_message = 'worker lease expired before job completion', finished_at = now()
		WHERE status = 'running'
		AND COALESCE(payload->>'op', '') <> $2
		AND ((expires_at IS NOT NULL AND expires_at < now())
			OR worker_id IS NULL
			OR (expires_at IS NULL AND started_at < now() - ($1::bigint * interval '1 millisecond')))`,
		legacyMaxAge.Milliseconds(), LocalBookCleanupOp)
	if err != nil {
		return 0, err
	}
	return cleanupTag.RowsAffected() + tag.RowsAffected(), nil
}

// CheckClaim reads current ownership without acquiring or changing the row.
func (r *JobRepository) CheckClaim(ctx context.Context, q Querier, claim JobClaim) error {
	if !claim.valid(claim.ID) {
		return ErrJobOwnership
	}
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM jobs
		WHERE id = $1 AND status = 'running' AND worker_id = $2 AND attempts = $3`,
		claim.ID, claim.WorkerID, claim.Attempts).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrJobOwnership
	}
	return err
}

func checkJobWrite(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	switch tag.RowsAffected() {
	case 1:
		return nil
	case 0:
		return ErrJobOwnership
	default:
		return errors.New("job transition affected more than one row")
	}
}

// UpdateProgress advances the successful-chapter percentage for one claim.
func (r *JobRepository) UpdateProgress(ctx context.Context, q Querier, jobID uuid.UUID, progress int16, claims ...JobClaim) error {
	if len(claims) != 1 || !claims[0].valid(jobID) || progress < 0 || progress > 100 {
		return ErrJobOwnership
	}
	claim := claims[0]
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs SET progress = $2
		WHERE id = $1 AND status = 'running' AND worker_id = $3 AND attempts = $4 AND progress <= $2`,
		jobID, progress, claim.WorkerID, claim.Attempts))
}

// MarkSucceeded confirms a successful terminal transition by exact claim.
func (r *JobRepository) MarkSucceeded(ctx context.Context, q Querier, jobID uuid.UUID, progress int16, result map[string]any, claims ...JobClaim) error {
	if len(claims) != 1 || !claims[0].valid(jobID) || progress < 0 || progress > 100 {
		return ErrJobOwnership
	}
	var raw []byte
	if result != nil {
		var err error
		raw, err = json.Marshal(result)
		if err != nil {
			return err
		}
	}
	claim := claims[0]
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs SET status = 'succeeded', progress = $2, result = $3, finished_at = now()
		WHERE id = $1 AND status = 'running' AND worker_id = $4 AND attempts = $5 AND progress <= $2`,
		jobID, progress, raw, claim.WorkerID, claim.Attempts))
}

// MarkFailed confirms a failure by exact claim and preserves committed progress.
func (r *JobRepository) MarkFailed(ctx context.Context, q Querier, jobID uuid.UUID, code, message string, claims ...JobClaim) error {
	if len(claims) != 1 || !claims[0].valid(jobID) {
		return ErrJobOwnership
	}
	claim := claims[0]
	return checkJobWrite(q.Exec(ctx, `UPDATE jobs SET status = 'failed', error_code = $2, error_message = $3, finished_at = now()
		WHERE id = $1 AND status = 'running' AND worker_id = $4 AND attempts = $5`,
		jobID, code, message, claim.WorkerID, claim.Attempts))
}

// CancelConfirmed returns the row that was canceled by this owner.
func (r *JobRepository) CancelConfirmed(ctx context.Context, q Querier, userID, jobID uuid.UUID) (*Job, error) {
	return scanJob(q.QueryRow(ctx, `UPDATE jobs SET status = 'canceled', finished_at = now()
		WHERE id = $1 AND user_id = $2 AND status IN ('queued','running')
		  AND COALESCE(payload->>'op', '') <> $3 RETURNING `+jobColumns, jobID, userID, LocalBookCleanupOp))
}

// Cancel reports whether the owner canceled a queued or running job.
func (r *JobRepository) Cancel(ctx context.Context, q Querier, userID, jobID uuid.UUID) (bool, error) {
	_, err := r.CancelConfirmed(ctx, q, userID, jobID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Observe reports counts only. ReclaimExpired separately applies the lease policy.
func (r *JobRepository) Observe(ctx context.Context, q Querier) (longRunning int64, exhausted bool, err error) {
	err = q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM jobs WHERE status = 'running'
			AND (worker_id IS NULL OR started_at < now() - interval '2 hours')),
		EXISTS(SELECT 1 FROM jobs WHERE status = 'queued' AND attempts = 32767)`).
		Scan(&longRunning, &exhausted)
	return longRunning, exhausted, err
}

// IsUniqueViolation 供服务层识别 23505（同 job 防重等场景）。
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
