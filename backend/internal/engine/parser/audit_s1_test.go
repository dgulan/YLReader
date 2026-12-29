package parser

import (
	"context"
	"errors"
	"strings"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestAuditS1RegexMatchCountAndByteBudget(t *testing.T) {
	// Dense single-character matches exceeding maxRegexMatches.
	dense := strings.Repeat("a", maxRegexMatches+10)
	if _, err := evalRegex(`a`, dense); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalRegex dense matches: want ErrSandboxOutputLimit, got %v", err)
	}
	if _, err := evalListNodesRegex(`a`, dense); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalListNodesRegex dense matches: want ErrSandboxOutputLimit, got %v", err)
	}

	// Submatch budget scales down with capture group count.
	subexpRule := `(a)(b)?(c)?(d)?(e)?(f)?(g)?(h)?(i)?(j)?`
	// 11 slots per match -> budget is 200000/11 = 18181.
	overSubexp := strings.Repeat("a", 18_500)
	if _, err := evalRegex(subexpRule, overSubexp); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalRegex submatch budget: want ErrSandboxOutputLimit, got %v", err)
	}
	if _, err := evalListNodesRegex(subexpRule, overSubexp); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalListNodesRegex submatch budget: want ErrSandboxOutputLimit, got %v", err)
	}

	// Normal matches within budget continue to succeed.
	got, err := evalRegex(`(item-\d+)`, "item-1 item-2 item-3")
	if err != nil || len(got) != 3 || got[2] != "item-3" {
		t.Fatalf("normal regex failed: got=%v err=%v", got, err)
	}
}

func TestAuditS1NestedDOMAmplificationBudget(t *testing.T) {
	// Build a relatively small nested DOM (~55 KiB of HTML, within html parser's
	// 512-node stack limit) whose nested <div> ancestors amplify extracted text
	// to > 16 MiB when `div` matches every level.
	const levels = 400
	payload := strings.Repeat("x", 48_000)
	var b strings.Builder
	for i := 0; i < levels; i++ {
		b.WriteString("<div>")
	}
	b.WriteString(payload)
	for i := 0; i < levels; i++ {
		b.WriteString("</div>")
	}
	docHTML := b.String()

	if _, err := evalCSS("div@text", docHTML); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalCSS nested div@text: want ErrSandboxOutputLimit, got %v", err)
	}
	if _, err := evalCSS("div@html", docHTML); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("evalCSS nested div@html: want ErrSandboxOutputLimit, got %v", err)
	}

	node, err := NewReadingDocumentNode("div", docHTML)
	if err != nil {
		t.Fatalf("NewReadingDocumentNode: %v", err)
	}
	eng := New(nil)
	if _, err := eng.EvalContent(context.Background(), node, "div"); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("EvalContent nested div: want ErrSandboxOutputLimit, got %v", err)
	}
}

func TestAuditS1JoinContentBounded(t *testing.T) {
	chunk := strings.Repeat("p", 1024)
	if _, err := joinContentBounded([]string{chunk, chunk}, 1500); !errors.Is(err, sandbox.ErrSandboxOutputLimit) {
		t.Fatalf("joinContentBounded overflow: want ErrSandboxOutputLimit, got %v", err)
	}
	got, err := joinContentBounded([]string{" a ", "", " b "}, 10)
	if err != nil || got != "a\nb" {
		t.Fatalf("joinContentBounded normal: got=%q err=%v", got, err)
	}
}
