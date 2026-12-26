package parser

import (
	"context"
	"fmt"
	"html"
	"strings"

	"yreader/backend/internal/engine/sandbox"
)

// EvalNextURL returns the first non-empty document link from the normal rule pipeline.
// The caller resolves and validates the target before fetching it.
func (e *Engine) EvalNextURL(ctx context.Context, nextRule, content string) (string, error) {
	values, err := e.evalNextURLs(ctx, nextRule, content, true)
	if err != nil || len(values) == 0 {
		return "", err
	}
	return values[0], nil
}

// EvalNextURLs returns all distinct non-empty document links in rule order.
// The single-link API keeps its original short-circuit behavior; callers
// requesting a page list must not ignore an invalid later candidate.
func (e *Engine) EvalNextURLs(ctx context.Context, nextRule, content string) ([]string, error) {
	return e.evalNextURLs(ctx, nextRule, content, false)
}

func (e *Engine) evalNextURLs(ctx context.Context, nextRule, content string, firstOnly bool) ([]string, error) {
	values, err := e.EvalList(ctx, nextRule, content)
	if err != nil {
		return nil, err
	}
	if firstNonEmpty(values) == "" {
		return nil, nil
	}

	// CSS and XPath already decode HTML entities while parsing the DOM.
	// Regex and standalone JS may instead extract a URL from raw markup.
	first := splitSourceRule(nextRule)[0]
	mode, _ := detectMode(first.raw)
	var out []string
	seen := make(map[string]bool)
	for _, value := range values {
		next := strings.TrimSpace(value)
		if mode == ModeRegex || first.mode == ModeJS {
			next = strings.TrimSpace(html.UnescapeString(next))
		}
		if next == "" || strings.HasPrefix(next, "#") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(next), "javascript:") {
			return nil, fmt.Errorf("%w: invalid next page link", sandbox.ErrRuleExecution)
		}
		if !seen[next] {
			out = append(out, next)
			seen[next] = true
		}
		if firstOnly {
			break
		}
	}
	return out, nil
}
