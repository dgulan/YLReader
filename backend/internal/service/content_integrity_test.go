package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

type contentIntegrityFetcher struct {
	calls int
}

func (f *contentIntegrityFetcher) Get(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	f.calls++
	return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(`<section><p>one</p><p>two</p><p>three</p></section>`)}, nil
}

func TestContentServicePreservesParagraphs(t *testing.T) {
	for _, tc := range []struct{ rule, want string }{
		{"section p@ownText", "one\ntwo\nthree"},
		{"section p@text\n<js>result.toUpperCase()</js>", "ONE\nTWO\nTHREE"},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"ruleContent": map[string]string{"content": tc.rule}})
			if err != nil {
				t.Fatal(err)
			}
			f := &contentIntegrityFetcher{}
			s := &ContentService{ft: f, sb: sandbox.New(sandbox.Config{}, nil)}
			src := &repository.BookSource{BookSourceURL: "https://fixture.invalid", Rules: raw}
			got, _, _, err := s.fetchAndClean(context.Background(), uuid.Nil, uuid.Nil, src, "https://fixture.invalid/chapter", nil)
			if got != tc.want || f.calls != 1 || err != nil {
				t.Fatalf("content=%q, requests=%d, error=%v, want %q from one request", got, f.calls, err, tc.want)
			}
		})
	}
}

type localRuleFailurePool struct {
	transactionPool
	err error
}

func (p localRuleFailurePool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, p.err
}

type localRuleStorage struct{ noopStorage }

func (localRuleStorage) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("raw fixture")), nil
}

func TestLocalRulesFailureNeverReturnsUnprocessedContent(t *testing.T) {
	failure := errors.New("rule query unavailable")
	svc := ContentService{pool: localRuleFailurePool{err: failure}, storage: localRuleStorage{}, rules: repository.NewReplaceRuleRepository()}
	src, idx := uuid.New(), int32(1)
	got, err := svc.getLocalContent(t.Context(), uuid.New(), &repository.Book{ID: uuid.New(), ActiveSourceID: &src}, &repository.Chapter{ChapterIndex: &idx})
	if got != nil || !errors.Is(err, failure) {
		t.Fatalf("unexpected response %+v %v", got, err)
	}
}

func TestDisplayTitleKeepsLogicalFallbackAndBounds(t *testing.T) {
	ordered := []titleRule{{regexp.MustCompile(`^第([0-9]+)章`), `卷${1}`}, {regexp.MustCompile("卷"), "节"}}
	if title, err := displayTitle(t.Context(), "第10章 山", ordered); err != nil || title == nil || *title != "节10 山" {
		t.Fatalf("ordered capture replacement: %v", title)
	}
	for _, fn := range []titleRule{
		{regexp.MustCompile(".+"), " "},
		{regexp.MustCompile("山"), strings.Repeat("山", 300)},
	} {
		if title, err := displayTitle(t.Context(), strings.Repeat("山", 8), []titleRule{fn}); err != nil || title != nil {
			t.Fatal("empty/oversized projection replaced the original")
		}
	}
}
