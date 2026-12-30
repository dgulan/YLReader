package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestReadingBudgetsAndCancellation(t *testing.T) {
	rules := make([]titleRule, maxActiveReplaceRules+1)
	for i := range rules {
		rules[i] = titleRule{regexp.MustCompile("^other$"), "no"}
	}
	rules[maxActiveReplaceRules] = titleRule{regexp.MustCompile("^A$"), "B"}
	if title, err := displayTitle(t.Context(), "A", rules); err != nil || title != nil {
		t.Fatal("applied out-of-budget rule", title, err)
	}
	if score, e := chapterScore(t.Context(), strings.Repeat("第一章\n", txtMaxChapters+2)); e != nil || score != txtMaxChapters+1 {
		t.Fatal(score, e)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := displayTitle(ctx, "A", rules); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := chapterScore(ctx, "第一章"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := decodeTXTContext(ctx, []byte("plain")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
