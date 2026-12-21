package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

func TestWave06ContentCaptureGroups(t *testing.T) {
	for _, tc := range []struct{ name, pattern, source, replacement, want string }{
		{"numbered", `(v)(\d)`, "v1 v2", "$2$1", "1v 2v"},
		{"named", `v(?P<count>\d)`, "v1 v2", "n=${count}", "n=1 n=2"},
		{"unmatched_capture", `v(?P<count>\d)?`, "v v2", "[${count}]", "[] [2]"},
		{"whole_and_dollar", `v\d`, "v1 v2", "$$[$0]", "$[v1] $[v2]"},
		{"empty_match", `^|$`, "ab", "|", "|ab|"},
		{"plain", "v", "v1 v2", "n", "n1 n2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, matched, capped := replaceBounded(regexp.MustCompile(tc.pattern), tc.source, tc.replacement, 32)
			if got != tc.want || !matched || capped {
				t.Fatalf("content=%q matched=%v capped=%v want=%q", got, matched, capped, tc.want)
			}
		})
	}
	t.Run("budget", func(t *testing.T) {
		got, matched, capped := replaceBounded(regexp.MustCompile("(ab)"), "ab ab", "$1$1", 8)
		if got != "ab ab" || matched || !capped {
			t.Fatalf("content=%q matched=%v capped=%v", got, matched, capped)
		}
	})
	t.Run("content_service", func(t *testing.T) {
		f := &contentIntegrityFetcher{}
		s := &ContentService{ft: f}
		src := &repository.BookSource{BookSourceURL: "https://fixture.invalid",
			Rules: json.RawMessage(`{"ruleContent":{"content":"section p@text","replaceRegex":"(o)(ne)##${2}${1}"}}`),
		}
		got, _, _, err := s.fetchAndClean(t.Context(), uuid.Nil, uuid.Nil, src, "https://fixture.invalid/chapter", nil)
		if got != "neo\ntwo\nthree" || err != nil || f.calls != 1 {
			t.Fatalf("chapter=%q err=%v requests=%d", got, err, f.calls)
		}
	})
}

type wave06SearchFetcher struct {
	body, finalURL, target string
	err                    error
	calls                  int
}

func (f *wave06SearchFetcher) Get(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	f.calls++
	f.target = target
	if f.err != nil {
		return nil, f.err
	}
	return &fetcher.Response{StatusCode: 200, FinalURL: f.finalURL, Body: []byte(f.body)}, nil
}

func TestWave06SearchWordCount(t *testing.T) {
	const listBody = `
<article><a href="/a">A</a><small> 42 </small></article>
<article><a href="/b">B</a><small>127</small></article>
<article><a href="/c">C</a></article>
<article><a href="/d">D</a><small>1.2万</small></article>
<article><a href="/e">E</a><small>0</small></article>`
	search := map[string]string{"bookList": "article", "name": "a@text", "bookUrl": "a@href", "wordCount": "small@text"}
	rule := map[string]any{"searchUrl": "/search", "ruleSearch": search}
	source := &repository.BookSource{BookSourceURL: "https://fixture.invalid"}
	t.Run("list_items", func(t *testing.T) {
		source.Rules, _ = json.Marshal(rule)
		f := &wave06SearchFetcher{body: listBody}
		got, err := NewSearchService(nil, f, nil).searchOne(t.Context(), source, "book", 1, 20)
		if err != nil || len(got) != 5 || f.calls != 1 {
			t.Fatalf("items=%+v err=%v calls=%d", got, err, f.calls)
		}
		for i, item := range got {
			if want := [...]int{42, 127, 0, 12000, 0}[i]; want != 0 {
				if item.WordCount == nil || *item.WordCount != want {
					t.Errorf("item %s word count=%v want=%d", item.Name, item.WordCount, want)
				}
			} else if item.WordCount != nil {
				t.Errorf("item %s should leave word_count absent, got %d", item.Name, *item.WordCount)
			}
		}
	})
	t.Run("unconfigured", func(t *testing.T) {
		delete(search, "wordCount")
		source.Rules, _ = json.Marshal(rule)
		got, err := NewSearchService(nil, &wave06SearchFetcher{body: listBody}, nil).searchOne(t.Context(), source, "book", 1, 20)
		if err != nil || len(got) != 5 || got[0].WordCount != nil {
			t.Fatalf("unconfigured items=%+v err=%v", got, err)
		}
	})
	t.Run("detail_fallback", func(t *testing.T) {
		rule["ruleBookInfo"] = map[string]string{"name": "h1@text", "wordCount": "small@text"}
		source.Rules, _ = json.Marshal(rule)
		f := &wave06SearchFetcher{body: "<h1>Book</h1><small>900</small>", finalURL: "https://fixture.invalid/book/1"}
		got, err := NewSearchService(nil, f, nil).searchOne(t.Context(), source, "book", 1, 20)
		if err != nil || len(got) != 1 || got[0].WordCount == nil || *got[0].WordCount != 900 {
			t.Fatalf("detail items=%+v err=%v", got, err)
		}
	})
}

func TestWave06SearchKeywordHealth(t *testing.T) {
	for _, tc := range []struct {
		name, keyword, request, kind, code string
		upstream, want                     error
		calls, successes, failures         int
	}{
		{"representable", "中文", `/search?q={{key}},{"charset":"gbk"}`, "", "", nil, nil, 1, 1, 0},
		{"unrepresentable", "😀", `/search?q={{key}},{"charset":"gbk"}`, "", "", nil, repository.ErrInvalidArgument, 0, 0, 0},
		{"invalid_charset", "😀", `/search?q={{key}},{"charset":"bad"}`, repository.FailureKindUnsupported, "unsupported_rule", nil, sandbox.ErrUnsupportedRule, 0, 0, 1},
		{"invalid_post_type", "😀", `/search,{"method":"POST","charset":"gbk","body":"q={{key}}","headers":{"Content-Type":"text/plain"}}`, repository.FailureKindUnsupported, "unsupported_rule", nil, sandbox.ErrUnsupportedRule, 0, 0, 1},
		{"upstream", "中文", `/search?q={{key}},{"charset":"gbk"}`, repository.FailureKindNetwork, "source_request_failed", fetcher.ErrUpstreamError, fetcher.ErrUpstreamError, 1, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"searchUrl": tc.request, "ruleSearch": map[string]string{
				"bookList": "article", "name": "a@text", "bookUrl": "a@href",
			}})
			source := &repository.BookSource{ID: uuid.New(), UserID: uuid.New(), BookSourceURL: "https://fixture.invalid", Rules: raw}
			f := &wave06SearchFetcher{body: `<article><a href="/book">Book</a></article>`, err: tc.upstream}
			health := &stubHealthStore{}
			svc := NewSearchService(nil, f, nil).WithHealth(NewSourceHealthServiceWithStore(health, nil))
			out := &SearchOutcome{}
			svc.searchSources(t.Context(), source.UserID, []*repository.BookSource{source}, tc.keyword, 1, 20, out, nil, nil)
			var gotErr error
			if len(out.Failures) == 1 {
				gotErr = out.Failures[0].Err
			}
			if !errors.Is(gotErr, tc.want) || len(out.Groups) != tc.successes || len(out.Failures) != 1-tc.successes ||
				f.calls != tc.calls || health.successCalls != tc.successes || health.failureCalls != tc.failures {
				t.Fatalf("failure=%v groups=%d calls=%d health success=%d failure=%d", gotErr, len(out.Groups), f.calls, health.successCalls, health.failureCalls)
			}
			if tc.failures > 0 && (health.lastKind != tc.kind || health.lastCode != tc.code) {
				t.Fatalf("health kind=%q code=%q, want %q/%q", health.lastKind, health.lastCode, tc.kind, tc.code)
			}
			if tc.name == "representable" && f.target != "https://fixture.invalid/search?q=%D6%D0%CE%C4" {
				t.Fatalf("target=%q", f.target)
			}
		})
	}
}
