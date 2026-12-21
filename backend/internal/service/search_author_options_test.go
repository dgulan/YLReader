package service

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestSearchAuthorOptionBoundary(t *testing.T) {
	s := &SearchService{sb: sandbox.New(sandbox.Config{}, nil)}
	for _, tc := range []struct {
		name, rule, method, url, body, contentType string
		reject                                     bool
	}{
		{"fixed GET", "/books?q={{key}}&p={{page}}", http.MethodGet, "/books?q=%E4%B8%AD+%E6%96%87&p=2", "", "", false},
		{"dynamic URL", "<js>'/books?q=' + java.encodeURI(key)</js>", http.MethodGet, "/books?q=%E4%B8%AD%20%E6%96%87", "", "", false},
		{"author fixed POST", "<js>'/books'</js>,{\"method\":\"POST\",\"charset\":\"gbk\",\"body\":\"q={{key}}\"}", http.MethodPost, "/books", "q=%D6%D0+%CE%C4", "application/x-www-form-urlencoded; charset=gbk", false},
		{"declared dynamic POST", "<js>'/books,{\"method\":\"POST\",\"body\":\"q={{key}}&p={{page}}\"}'</js>,{\"dynamicPostBody\":true,\"charset\":\"gbk\"}", http.MethodPost, "/books", "q=%D6%D0+%CE%C4&p=2", "application/x-www-form-urlencoded; charset=gbk", false},
		{"legacy needs author declaration", "@js:'/books,{\"method\":\"POST\",\"body\":\"q=Meadow\"}'", "", "", "", "", true},
		{"declaration does not permit runtime charset", "<js>'/books,{\"method\":\"POST\",\"body\":\"q=Meadow\",\"charset\":\"gbk\"}'</js>,{\"dynamicPostBody\":true}", "", "", "", "", true},
		{"declared form does not allow returned GET", "<js>'/books,{\"method\":\"GET\",\"body\":\"\"}'</js>,{\"dynamicPostBody\":true}", "", "", "", "", true},
		{"declaration cannot conflict with fixed body", "<js>'/books,{\"method\":\"POST\",\"body\":\"q=Meadow\"}'</js>,{\"dynamicPostBody\":true,\"body\":\"q=Hills\"}", "", "", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := s.buildSearchRequest(t.Context(), "https://books.invalid/", tc.rule, "中 文", 2)
			if tc.reject {
				if !errors.Is(err, sandbox.ErrUnsupportedRule) {
					t.Fatalf("wanted an explicit unsupported-rule result: %v", err)
				}
				if tc.name == "legacy needs author declaration" && !strings.Contains(err.Error(), "author-declared dynamicPostBody") {
					t.Fatalf("expected migration hint: %v", err)
				}
				return
			}
			if err != nil || r.method != tc.method || r.url != tc.url || r.body != tc.body || r.header.Get("Content-Type") != tc.contentType {
				t.Fatalf("result = %+v, %v; want %s %s %q %q", r, err, tc.method, tc.url, tc.body, tc.contentType)
			}
		})
	}
}
