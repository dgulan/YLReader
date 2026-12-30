package parser

import (
	"errors"
	"strings"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestXPathOutputBudgetEnforcedOnNestedHTML(t *testing.T) {
	// Nested divs multiply text extraction quadratically across //div.
	// 250 nested divs around 128KB of text would otherwise expand to ~32MB (>16MB limit).
	const depth = 250
	payload := strings.Repeat("a", 128<<10)
	var b strings.Builder
	b.Grow(depth*12 + len(payload))
	for i := 0; i < depth; i++ {
		b.WriteString("<div>")
	}
	b.WriteString(payload)
	for i := 0; i < depth; i++ {
		b.WriteString("</div>")
	}
	_, err := evalXPath("//div", b.String())
	if !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("expected ErrSandboxOutputLimit for nested XPath expansion, got %v", err)
	}
}

func TestJSONPathOutputBudgetEnforced(t *testing.T) {
	// Repeated projection of a 1MB string via && exceeds 16MB output budget.
	chunk := strings.Repeat("x", 1<<20)
	doc := `{"a":"` + chunk + `"}`
	rule := strings.Repeat("$.a&&", 17) + "$.a"
	_, err := evalJSON(rule, doc)
	if !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("expected ErrSandboxOutputLimit for JSONPath expansion, got %v", err)
	}

	// Empty rule on oversized content is also rejected.
	big := strings.Repeat("y", maxParsedOutputBytes+1)
	if _, err := evalJSON("", big); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("expected ErrSandboxOutputLimit for empty JSON rule, got %v", err)
	}
	if _, err := evalXPath("", big); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("expected ErrSandboxOutputLimit for empty XPath rule, got %v", err)
	}
}
