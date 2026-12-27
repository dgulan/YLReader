package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
)

func TestR2BE07JobTimeout(t *testing.T) {
	if isJobSourceTimeout(context.DeadlineExceeded) {
		t.Fatal("local deadline misclassified as source timeout")
	}
	for _, e := range []error{sandbox.ErrSandboxTimeout, fmt.Errorf("%w: %w", fetcher.ErrUpstreamError, context.DeadlineExceeded)} {
		if !isJobSourceTimeout(e) {
			t.Fatal(e)
		}
	}
	if isJobSourceTimeout(errors.New("local failure")) {
		t.Fatal("local failure misclassified")
	}
}
