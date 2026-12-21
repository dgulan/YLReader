package fetcher

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWorkerResponseBudgetExactAndExpansion(t *testing.T) {
	f := New(Config{})
	ctx, b := WithResponseBudget(context.Background(), 12)
	response := func(body, media string) *http.Response {
		return &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{media}}}
	}
	for i := 0; i < 2; i++ {
		out, err := f.decodeWithContext(ctx, response("abc", "text/plain; charset=utf-8"), "https://fixture.invalid/book")
		if err != nil || string(out.Body) != "abc" {
			t.Fatalf("finite exact boundary %d: %v", i, err)
		}
	}
	if _, err := f.decodeWithContext(ctx, response("a", "text/plain; charset=utf-8"), "https://fixture.invalid/book"); !errors.Is(err, ErrBodyTooLarge) && !errors.Is(err, ErrResponseBudget) {
		t.Fatalf("budget not enforced: %v", err)
	}
	if !b.Exceeded() {
		t.Fatal("failed response did not preserve the exhausted state")
	}
	ctx, b = WithResponseBudget(context.Background(), 2)
	if _, err := f.decodeWithContext(ctx, response("\xe9", "text/plain; charset=windows-1252"), "https://fixture.invalid/book"); err == nil || !b.Exceeded() {
		t.Fatalf("decoded bytes must be independently charged: %v", err)
	}
	independent, _ := WithResponseBudget(context.Background(), 3)
	if out, err := f.decodeWithContext(independent, response("\xe9", "text/plain; charset=windows-1252"), "https://fixture.invalid/book"); err != nil || string(out.Body) != "é" {
		t.Fatalf("a new evaluation must have its own allowance: %v", err)
	}
}
