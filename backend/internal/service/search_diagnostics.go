package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
)

type searchSourceTraceKey struct{}
type searchSourceTrace struct {
	SourceKey                                                                          string
	RequestRuleUS                                                                      int64
	Round                                                                              uuid.UUID
	SourceSlot                                                                         int
	Started                                                                            bool
	QueueUS, AdmissionUS, ExecutionUS, ParseUS, HealthUS, PublishWaitUS, PublishWorkUS int64
	Attempts                                                                           []fetcher.SearchFetchAttempt
}

// WithSearchDiagnostics is opt-in and affects search only; no public API field is added.
func (s *SearchService) WithSearchDiagnostics(enable bool) *SearchService {
	s.diagnostics = enable
	if enable {
		s.traceKey = uuid.New()
	}
	return s
}

func (s *SearchService) traceSourceKey(user, source uuid.UUID) string {
	m := hmac.New(sha256.New, s.traceKey[:])
	m.Write(user[:])
	m.Write(source[:])
	return hex.EncodeToString(m.Sum(nil)[:12])
}

func timedSearchHealth(trace *searchSourceTrace, op func()) {
	if trace == nil {
		op()
		return
	}
	start := time.Now()
	defer func() { trace.HealthUS += time.Since(start).Microseconds() }()
	op()
}

func (s *SearchService) reportProbe(t *searchSourceTrace, err error, n int) {
	status := 0
	if len(t.Attempts) > 0 {
		status = t.Attempts[len(t.Attempts)-1].Status
	}
	var httpErr *fetcher.HTTPStatusError
	if errors.As(err, &httpErr) {
		status = httpErr.StatusCode
	}
	outcome := fetcher.SearchOutcomeCode(status, err)
	if err == nil && n == 0 {
		outcome = "empty"
	}
	if err == nil && n > 0 {
		outcome = "matched"
	}
	s.logger.Info("search diagnostic", "round", t.Round.String(), "source_slot", t.SourceSlot, "source_key", t.SourceKey,
		"started", t.Started, "outcome", outcome, "queue_us", t.QueueUS, "admission_us", t.AdmissionUS,
		"execution_us", t.ExecutionUS, "parse_us", t.ParseUS, "request_rule_us", t.RequestRuleUS, "health_us", t.HealthUS,
		"publish_wait_us", t.PublishWaitUS, "publish_work_us", t.PublishWorkUS,
		"attempts", t.Attempts)
}
