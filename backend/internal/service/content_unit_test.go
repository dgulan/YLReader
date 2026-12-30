package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/repository"
)

func TestNumericReferencesAndPlainTextInvalidateOldBodyCache(t *testing.T) {
	for _, tc := range []struct {
		source, replacement string
		changed             bool
	}{
		{`{"content":{"content":"p@html"}}`, "plain", false},
		{`{"content":{"content":"p@html"}}`, "第$1章", true},
		{`{"content":{"content":"p@text"}}`, "plain", true},
		{`{"content":{"content":"p@text"}}`, "第$1章", true},
		{`{"content":{"content":"p@text##(x)##$1章"}}`, "plain", true},
		{`{"content":{"replaceRegex":"##(x)##$1章"}}`, "plain", true},
	} {
		source := json.RawMessage(tc.source)
		rule := &repository.ReplaceRule{Pattern: "(x)", Replacement: tc.replacement}
		type oldRule struct {
			ID                   uuid.UUID
			Pattern, Replacement string
		}
		old, err := json.Marshal(struct {
			Pagination string
			Source     contentRules
			Rules      []oldRule
		}{"complete-pages-v11", parseContentRules(source), []oldRule{{rule.ID, rule.Pattern, rule.Replacement}}})
		if err != nil {
			t.Fatal(err)
		}
		got := contentRulesFingerprint(source, []*repository.ReplaceRule{rule})
		if (got != fmt.Sprintf("%x", sha256.Sum256(old))) != tc.changed {
			t.Errorf("unexpected cache revision for %+v", tc)
		}
	}
}

func TestChapterNumberReplacementInUserAndSourceRules(t *testing.T) {
	const input, want = "12、风起", "第12章风起"
	rule := &repository.ReplaceRule{Pattern: `^(\d+)、`, Replacement: "第$1章"}
	if got, applied := applyRuleList([]*repository.ReplaceRule{rule}, input); got != want || len(applied) != 1 {
		t.Errorf("user rule produced %q, applied=%v", got, applied)
	}
	if got := applySourceReplaceRegex(input, "##"+rule.Pattern+"##"+rule.Replacement); got != want {
		t.Errorf("source rule produced %q", got)
	}
}

func TestParseContentRules(t *testing.T) {
	nested := []byte(`{"content":{"content":"div#c@html","nextContentUrl":"a.next@href","replaceRegex":"a.*##"}}`)
	got := parseContentRules(nested)
	if got.Content != "div#c@html" || got.NextContentURL != "a.next@href" || got.ReplaceRegex != "a.*##" {
		t.Fatalf("nested parse = %+v", got)
	}

	flat := []byte(`{"ruleContent":".c@text","ruleContentNextContentUrl":"#next@href","ruleContentReplaceRegex":"x##y"}`)
	got = parseContentRules(flat)
	if got.Content != ".c@text" || got.NextContentURL != "#next@href" || got.ReplaceRegex != "x##y" {
		t.Fatalf("flat parse = %+v", got)
	}

	if empty := parseContentRules(nil); empty != (contentRules{}) {
		t.Fatalf("nil parse = %+v", empty)
	}
}

func TestNormalizeContent(t *testing.T) {
	in := "<p>第一段</p><br/><p>第二段\r\n\r\n\r\n第三段  </p>"
	want := "第一段\n第二段\n\n第三段"
	if got := normalizeContent(in); got != want {
		t.Fatalf("normalizeContent = %q, want %q", got, want)
	}
}

func TestApplySourceReplaceRegex(t *testing.T) {
	if got := applySourceReplaceRegex("abc123def", `\d+`); got != "abcdef" {
		t.Fatalf("plain regex = %q", got)
	}
	if got := applySourceReplaceRegex("广告词广告词", "广告词##广告"); got != "广告广告" {
		t.Fatalf("with replacement = %q", got)
	}
	if got := applySourceReplaceRegex("keep", "(["); got != "keep" {
		t.Fatalf("invalid regex must not change content: %q", got)
	}
}
