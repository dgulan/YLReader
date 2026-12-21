package service

import (
	"net/url"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestB2KeywordEncodingByURLComponent(t *testing.T) {
	const keyword = "三 国 + %20"
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(keyword)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, rule, pathPrefix, decoded, fragment, q, body, literal string
	}{
		{"utf8-relative-get", "/novels/{{key}}/p{{page}}?q={{key}}&literal=%2B#foot", "/novels/", keyword, "foot", keyword, "", "%2B"},
		{"gbk-absolute-get", "https://reader.example.test/novels/{{key}}/p{{page}}?q={{key}}, {\"charset\":\"gbk\"}", "/novels/", gbk, "", gbk, "", ""},
		{"utf8-fixed-post", "/novels/{{key}}/p{{page}}, {\"method\":\"POST\",\"body\":\"q={{key}}&page={{page}}\"}", "/novels/", keyword, "", "", "q=" + url.QueryEscape(keyword) + "&page=2", ""},
		{"network-relative", "//reader.example.test/novels/{{key}}/p{{page}}?q={{key}}", "/novels/", keyword, "", keyword, "", ""},
		{"query-only", "/novels/static/p2?q={{key}}#foot", "/novels/", "static", "foot", keyword, "", ""},
		{"query-with-escaped-literal", "/novels/static/p2?q={{key}}&literal=%2B", "/novels/", "static", "", keyword, "", "%2B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseSearchRequest(tc.rule, keyword, 2)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(r.url)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.pathPrefix + tc.decoded + "/p2"; u.Path != want {
				t.Errorf("decoded URL path %q; want %q; escaped path %q", u.Path, want, u.EscapedPath())
			}
			if u.Fragment != tc.fragment || u.Query().Get("q") != tc.q || r.body != tc.body {
				t.Errorf("query, fragment or form changed: raw query %q, fragment %q, form %q", u.RawQuery, u.Fragment, r.body)
			}
			if tc.literal != "" && u.Query().Get("literal") != "+" {
				t.Errorf("existing escape changed: %s", u.RawQuery)
			}
		})
	}
}
