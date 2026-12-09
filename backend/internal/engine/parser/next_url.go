package parser

import (
	"context"
	"fmt"
	"html"
	"strings"

	"yreader/backend/internal/engine/sandbox"
)

// EvalNextURL returns the first non-empty value from the normal rule pipeline.
// The caller resolves and validates the target before fetching it.
func (e *Engine) EvalNextURL(ctx context.Context, nextRule, content string) (string, error) {
	values, err := e.EvalList(ctx, nextRule, content)
	if err != nil {
		return "", err
	}
	next := strings.TrimSpace(firstNonEmpty(values))
	if next == "" {
		return "", nil
	}

	// CSS and XPath already decode HTML entities while parsing the DOM.
	// Regex and standalone JS may instead extract a URL from raw markup.
	first := splitSourceRule(nextRule)[0]
	mode, _ := detectMode(first.raw)
	if mode == ModeRegex || first.mode == ModeJS {
		next = strings.TrimSpace(html.UnescapeString(next))
	}
	if strings.HasPrefix(next, "#") {
		return "", nil
	}
	if strings.HasPrefix(strings.ToLower(next), "javascript:") {
		return "", fmt.Errorf("%w: invalid next page link", sandbox.ErrRuleExecution)
	}
	return next, nil
}
