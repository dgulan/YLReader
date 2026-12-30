package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/repository"
)

func TestTXTImportRejectsOversizedChapterCountBounded(t *testing.T) {
	var b strings.Builder
	// 25,000 short chapters exceeds txtMaxChapters (20,000).
	for i := 1; i <= txtMaxChapters+5000; i++ {
		b.WriteString("第1章 标题\n正文\n")
	}
	_, _, err := parseTXTRaw(t.Context(), b.String(), "too-many")
	if !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >%d chapters, got %v", txtMaxChapters, err)
	}
}

func TestApplyRuleListContextHonorsCancelAndRuleCap(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rules := []*repository.ReplaceRule{{ID: uuid.New(), Pattern: "a", Replacement: "b"}}
	if _, _, err := applyRuleListContext(ctx, rules, "aaa"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	many := make([]*repository.ReplaceRule, maxActiveReplaceRules+20)
	for i := range many {
		many[i] = &repository.ReplaceRule{ID: uuid.New(), Pattern: "x", Replacement: "x"}
	}
	many[maxActiveReplaceRules] = &repository.ReplaceRule{ID: uuid.New(), Pattern: "x", Replacement: "SHOULD_NOT_APPLY"}
	got, applied, err := applyRuleListContext(t.Context(), many, "x")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got != "x" || len(applied) != maxActiveReplaceRules {
		t.Fatalf("cap violated: got=%q applied=%d want=%d", got, len(applied), maxActiveReplaceRules)
	}
}
