package service

import (
	"strings"
	"testing"
	"yreader/backend/internal/engine/sandbox"
)

func TestBatch4YLB010SourceReplace(t *testing.T) {
	for _, c := range []struct{ rule, input, want string }{
		{"##广告文本", "甲广告文本乙", "甲乙"},
		{"##foo##bar", "foo foo", "bar bar"},
		{"##foo##bar###", "foo foo", "bar foo"},
		{"foo##bar###", "foo foo", "bar foo"},
		{"##a\n##b##c", "aabb", "cc"},
		{"##[\n##foo##bar", "foo foo", "bar bar"},
		{"foo##bar", "foo foo", "bar bar"},
		{"foo", "foo end", " end"},
	} {
		t.Run(c.rule, func(t *testing.T) {
			if got := applySourceReplaceRegex(c.input, c.rule); got != c.want {
				t.Fatalf("%q want %q", got, c.want)
			}
		})
	}
}
func TestBatch4YLB013SearchTemplateComma(t *testing.T) {
	for _, c := range []struct{ rule, want, charset string }{
		{"https://example.com/search/{{key}},{{page}}.html", "https://example.com/search/book,2.html", ""},
		{"/s/{{key}},{{page}},{\"charset\":\"gbk\"}", "/s/book,2", "gbk"},
		{"/s/{{key}}, {{page}},{\"charset\":\"gbk\"}", "/s/book, 2", "gbk"},
	} {
		t.Run(c.rule, func(t *testing.T) {
			r, e := parseSearchRequest(c.rule, "book", 2)
			if e != nil || r.url != c.want || r.charset != c.charset {
				t.Fatal(r, e)
			}
		})
	}
	s := SearchService{sb: sandbox.New(sandbox.Config{}, nil)}
	r, e := s.buildSearchRequest(t.Context(), "https://example.com", `<js>"/s/{{key}},{{page}}"</js>,{"charset":"gbk"}`, "book", 2)
	if e != nil || r.url != "/s/book,2" || r.charset != "gbk" {
		t.Fatal(r, e)
	}
	// A comma inside an incomplete template is never interpreted as an options object.
	target, opts, e := searchRequestParts(`/s/{{key,{"charset":"gbk"}`)
	if e != nil || opts != nil || !strings.Contains(target, "charset") {
		t.Fatal(target, opts, e)
	}
}
