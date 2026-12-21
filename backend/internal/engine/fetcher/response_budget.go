package fetcher

import (
	"context"
	"errors"
	"io"
)

// ResponseBudget bounds cumulative App-side work for a single serial Worker
// evaluation. It is not shared between evaluations or used by source import.
// Reads are charged even when a response is rejected or a read fails.
type ResponseBudget struct {
	remaining int64
	exhausted bool
}
type responseBudgetKey struct{}

func WithResponseBudget(ctx context.Context, bytes int64) (context.Context, *ResponseBudget) {
	b := &ResponseBudget{remaining: max(bytes, 0)}
	return context.WithValue(ctx, responseBudgetKey{}, b), b
}

func (b *ResponseBudget) Charge(bytes int64) bool {
	if b.exhausted || bytes < 0 || bytes > b.remaining {
		b.exhausted = true
		return false
	}
	b.remaining -= bytes
	return true
}

func (b *ResponseBudget) Exceeded() bool { return b.exhausted }

func readBudgetedResponse(ctx context.Context, r io.Reader, limit int64, probe bool) ([]byte, error) {
	if probe {
		limit++
	}
	b, _ := ctx.Value(responseBudgetKey{}).(*ResponseBudget)
	if b != nil {
		if b.exhausted {
			return nil, ErrResponseBudget
		}
		// One extra byte detects overflow without allocating the upstream body.
		if limit > b.remaining {
			limit = b.remaining + 1
		}
	}
	body, err := io.ReadAll(io.LimitReader(r, limit))
	if b != nil && !b.Charge(int64(len(body))) {
		return nil, ErrResponseBudget
	}
	return body, err
}

var ErrResponseBudget = errors.New("fetcher: worker response budget exceeded")
