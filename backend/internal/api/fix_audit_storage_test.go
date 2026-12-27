package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"yreader/backend/internal/engine/fetcher"
)

func TestAuditStorageP2_2ImportPayload(t *testing.T) {
	for _, p := range []string{"null", "123", "true", `"book"`} {
		if x, e := parseImportPayload(p); e == nil {
			t.Errorf("accepted scalar %s: %+v", p, x)
		}
	}
	for _, p := range []string{`{}`, `[]`, `[{}]`} {
		if _, e := parseImportPayload(p); e != nil {
			t.Errorf("rejected object or array %s: %v", p, e)
		}
	}
}
func TestAuditStorageP2_5LocalDeadline(t *testing.T) {
	if n, c := mapErrorToCode(fmt.Errorf("local query: %w", context.DeadlineExceeded)); n != http.StatusServiceUnavailable || c != "service_unavailable" {
		t.Errorf("local timeout misclassified %d %s", n, c)
	}
	if n, c := mapErrorToCode(fmt.Errorf("%w: %w", fetcher.ErrUpstreamError, context.DeadlineExceeded)); n != 504 || c != "source_timeout" {
		t.Errorf("upstream contract changed %d %s", n, c)
	}
}
