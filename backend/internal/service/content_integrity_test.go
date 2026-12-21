package service

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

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
