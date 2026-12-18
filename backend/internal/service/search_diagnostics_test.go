package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

type privacyFetcher struct{}

func (privacyFetcher) Get(context.Context, string, http.Header) (*fetcher.Response, error) {
	return nil, errors.New("PRIVATE_FULL_LOCATION PASSWORD_SENTINEL COOKIE_SENTINEL PRIVATE_RESPONSE_SENTINEL")
}

func TestSearchDiagnosticScopeAndPrivacy(t *testing.T) {
	var b bytes.Buffer
	s := NewSearchService(nil, privacyFetcher{}, nil).WithLogger(slog.New(slog.NewJSONHandler(&b, nil))).WithHealth(nil)
	account, src := uuid.New(), uuid.New()
	x := &repository.BookSource{ID: src, UserID: account, BookSourceURL: "https://fixture.invalid/PRIVATE_FULL_LOCATION", BookSourceName: "PRIVATE_NAME", Rules: []byte(`{"searchUrl":"search?q={{key}}","ruleSearch":{"bookList":"article","name":"a@text","bookUrl":"a@href"}}`)}
	search := func() {
		o := &SearchOutcome{}
		s.searchSources(t.Context(), account, []*repository.BookSource{x}, "PRIVATE_QUERY", 1, 20, o, nil, nil)
		if len(o.Failures) != 1 {
			t.Fatalf("failure not propagated: %+v", o)
		}
	}
	search()
	if b.Len() != 0 {
		t.Fatal("enabled by default")
	}
	s.WithSearchDiagnostics(true)
	search()
	search()
	dec := json.NewDecoder(&b)
	var rows []map[string]any
	for {
		var o map[string]any
		err := dec.Decode(&o)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, o)
		raw, _ := json.Marshal(o)
		for _, private := range []string{src.String(), account.String(), "PRIVATE_", "PASSWORD_SENTINEL", "COOKIE_SENTINEL"} {
			if strings.Contains(string(raw), private) {
				t.Fatal("diagnostic leaked private content")
			}
		}
	}
	if len(rows) != 2 || rows[0]["round"] == rows[1]["round"] || rows[0]["source_key"] != rows[1]["source_key"] || rows[0]["outcome"] != "fetch_error" || rows[0]["started"] != true {
		t.Fatalf("diagnostic identity/outcome not as expected")
	}
	if s.traceSourceKey(uuid.New(), src) == s.traceSourceKey(account, src) {
		t.Fatal("source comparison not account-scoped")
	}
}
