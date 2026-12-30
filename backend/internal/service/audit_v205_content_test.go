package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

type audit205Page string

func (p audit205Page) Get(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(p)}, nil
}

func TestAudit205LiteralComparison(t *testing.T) {
	const target = "https://books.invalid/1.html"
	src := &repository.BookSource{BookSourceURL: "https://books.invalid", Rules: []byte(`{"content":{"content":"#body@text"}}`)}
	run := func(sentence string) (string, string) {
		t.Helper()
		page := audit205Page(`<html><body><div id="body">` + sentence + `</div></body></html>`)
		s := NewContentService(nil, page, nil, nil, nil, nil)
		raw, err := s.fetchContent(context.Background(), parseContentRules(src.Rules), target)
		if err != nil {
			t.Fatal(err)
		}
		clean, _, _, err := s.fetchAndClean(context.Background(), uuid.Nil, uuid.Nil, src, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		return raw, clean
	}
	if _, got := run("若a &lt; b且c &gt; d，则继续。"); got != "若a < b且c > d，则继续。" {
		t.Fatalf("control %q", got)
	}
	raw, got := run("若a&lt;b且c&gt;d，则继续。")
	if raw != "若a<b且c>d，则继续。" {
		t.Fatalf("unexpected extraction: %q", raw)
	}
	if got != raw {
		t.Errorf("S2-02 plain text changed: %q => %q", raw, got)
	}

	for _, rule := range []string{"#body", "@css:#body@ownText", "#missing@text||#body@textNodes"} {
		src.Rules = []byte(`{"content":{"content":"` + rule + `"}}`)
		if _, got := run("若a&lt;b且c&gt;d，则继续。"); got != raw {
			t.Errorf("%s changed text to %q", rule, got)
		}
	}
	src.Rules = []byte(`{"content":{"content":"#body@html"}}`)
	if _, got := run("<p>第一段</p><p>第二段</p>"); got != "第一段\n第二段" {
		t.Errorf("HTML paragraphs: %q", got)
	}
	src.Rules = []byte(`{"content":{"content":"#body@text","replaceRegex":"##BREAK##<br>"}}`)
	if _, got := run("一BREAK二"); got != "一\n二" {
		t.Errorf("inserted line break: %q", got)
	}
}
