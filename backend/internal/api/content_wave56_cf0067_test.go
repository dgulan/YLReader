//go:build integration

package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
)

// TestWave56CF0067_ContentFirstPageBaseUrlAndRedirect verifies that the first page
// content rule receives the current page baseUrl (including post-302 redirect FinalURL)
// across @js:, @get:{baseUrl}, and {{baseUrl}} syntaxes.
func TestWave56CF0067_ContentFirstPageBaseUrlAndRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/book/toc.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list">
			<li><a href="/book/ch0-alias">Ch 0</a></li>
			<li><a href="/book/ch1.html">Ch 1</a></li>
		</ul></body></html>`)
	})
	mux.HandleFunc("/book/ch0-alias", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cdn/book/ch0-final.html", http.StatusFound)
	})
	mux.HandleFunc("/cdn/book/ch0-final.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="body">First chapter paragraph</div></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	finalURL := srcSrv.URL + "/cdn/book/ch0-final.html"
	cases := []struct {
		name        string
		contentRule string
		wantText    string
	}{
		{
			name:        "js_baseUrl",
			contentRule: `div#body@text` + "\n" + `@js:result + "\n[base=" + baseUrl + "]"`,
			wantText:    "First chapter paragraph\n[base=" + finalURL + "]",
		},
		{
			name:        "get_baseUrl",
			contentRule: `@put:{txt:div#body@text}@get:{txt} [get=@get:{baseUrl}]`,
			wantText:    "First chapter paragraph [get=" + finalURL + "]",
		},
		{
			name:        "template_baseUrl",
			contentRule: `@put:{txt:div#body@text}@get:{txt} [tpl={{baseUrl}}]`,
			wantText:    "First chapter paragraph [tpl=" + finalURL + "]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ft := newW56LoopbackFetcher(srcSrv)
			ts, pool := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			userID, username, password := seedUser(t, pool)
			token := login(t, base, username, password)

			rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", tc.contentRule, "")
			srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, srcID, srcSrv.URL+"/book/toc.html", "Wave56 Content First Page "+tc.name)

			status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if status != http.StatusOK {
				t.Fatalf("GET /content status=%d want 200", status)
			}
			if resp.Content != tc.wantText {
				t.Fatalf("content = %q, want %q", resp.Content, tc.wantText)
			}
			if resp.NextChapterIndex == nil || *resp.NextChapterIndex != 1 {
				t.Fatalf("next_chapter_index=%v want 1", resp.NextChapterIndex)
			}
		})
	}
}

// TestWave56CF0067_ContentMultiPageAndNextContentURLBaseUrl verifies that multi-page
// chapter content and nextContentUrl rules each receive their current page baseUrl,
// updating on every page, while preserving next-chapter URL truncation.
func TestWave56CF0067_ContentMultiPageAndNextContentURLBaseUrl(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/book/toc.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list">
			<li><a href="/ch/10-p1.html">Chapter 10</a></li>
			<li><a href="/ch/11-p1.html">Chapter 11</a></li>
		</ul></body></html>`)
	})
	mux.HandleFunc("/ch/10-p1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="body">Ch10 Page1</div><span class="next-page" data-file="10-p2.html">Next</span></body></html>`)
	})
	mux.HandleFunc("/ch/10-p2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="body">Ch10 Page2</div><span class="next-page" data-file="10-p3.html">Next</span></body></html>`)
	})
	mux.HandleFunc("/ch/10-p3.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Points to Chapter 11 URL to verify next-chapter truncation stops before fetching Chapter 11.
		_, _ = io.WriteString(w, `<html><body><div id="body">Ch10 Page3</div><span class="next-page" data-file="11-p1.html">Next Chapter</span></body></html>`)
	})
	mux.HandleFunc("/ch/11-p1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="body">MUST NOT BE APPENDED TO CH10</div></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	rules := contentRulesJSON(
		"ul.list li", "a@text", "a@href", "", "",
		`div#body@text`+"\n"+`@js:result + " (" + baseUrl + ")"`,
		`span.next-page@data-file`+"\n"+`@js:result ? baseUrl.replace(/[^/]+$/, result) : ""`,
	)
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	var bookID uuid.UUID
	seedBookWithTOC(t, base, token, &bookID, srcID, srcSrv.URL+"/book/toc.html", "Wave56 Content Multi-Page BaseUrl")

	status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
	if status != http.StatusOK {
		t.Fatalf("GET /content status=%d want 200", status)
	}

	p1 := srcSrv.URL + "/ch/10-p1.html"
	p2 := srcSrv.URL + "/ch/10-p2.html"
	p3 := srcSrv.URL + "/ch/10-p3.html"
	wantContent := strings.Join([]string{
		"Ch10 Page1 (" + p1 + ")",
		"Ch10 Page2 (" + p2 + ")",
		"Ch10 Page3 (" + p3 + ")",
	}, "\n")
	if resp.Content != wantContent {
		t.Fatalf("content mismatch:\ngot:  %q\nwant: %q", resp.Content, wantContent)
	}
	if strings.Contains(resp.Content, "MUST NOT BE APPENDED") {
		t.Fatalf("next-chapter content leaked into chapter 0: %q", resp.Content)
	}

	wantCalls := []string{srcSrv.URL + "/book/toc.html", p1, p2, p3}
	if got := ft.Calls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("HTTP fetch sequence = %v, want %v", got, wantCalls)
	}
}

// TestWave56CF0067_ContentEmptyFinalURLFallbackBaseUrl verifies the existing
// fallback contract (base = pageURL with fragment stripped when resp.FinalURL is empty).
func TestWave56CF0067_ContentEmptyFinalURLFallbackBaseUrl(t *testing.T) {
	const (
		tocURL  = "https://fallback-content.example.com/book/toc.html"
		ch0URL  = "https://fallback-content.example.com/book/ch0.html"
		ch0Frag = ch0URL + "#sec1"
	)
	ft := mockFetcher{fn: func(_ context.Context, u string, _ http.Header) (*fetcher.Response, error) {
		switch u {
		case tocURL:
			return &fetcher.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       []byte(`<html><body><ul class="list"><li><a href="` + ch0Frag + `">Ch 0</a></li></ul></body></html>`),
				FinalURL:   tocURL,
			}, nil
		case ch0URL:
			return &fetcher.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       []byte(`<html><body><div id="body">Fallback body</div></body></html>`),
				FinalURL:   "", // Explicitly empty -> must fall back to contentPageURL(pageURL).
			}, nil
		default:
			return nil, fmt.Errorf("unexpected url %q", u)
		}
	}}
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	rules := contentRulesJSON(
		"ul.list li", "a@text", "a@href", "", "",
		`div#body@text`+"\n"+`@js:result + " [" + baseUrl + "]"`,
		"",
	)
	srcID := seedSource(t, pool, userID, "https://fallback-content.example.com", rules)
	var bookID uuid.UUID
	seedBookWithTOC(t, base, token, &bookID, srcID, tocURL, "Wave56 Content Empty FinalURL Fallback")

	status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
	if status != http.StatusOK {
		t.Fatalf("GET /content status=%d want 200", status)
	}
	want := "Fallback body [" + ch0URL + "]"
	if resp.Content != want {
		t.Fatalf("content = %q, want %q", resp.Content, want)
	}
}

// TestWave56CF0067_ContentUserCustomVarsPreservedAcrossPages verifies that setting
// baseUrl per page in ContentService does NOT clear user-defined @put variables
// carried across continuation pages.
func TestWave56CF0067_ContentUserCustomVarsPreservedAcrossPages(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/carry/toc.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list"><li><a href="/carry/c1-p1.html">Ch 1</a></li></ul></body></html>`)
	})
	mux.HandleFunc("/carry/c1-p1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="body">Part1</div><span class="carry">TOKEN-W56</span><span class="next" data-file="c1-p2.html">Next</span></body></html>`)
	})
	mux.HandleFunc("/carry/c1-p2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Intentionally has NO span.carry; must read the variable put on page 1.
		_, _ = io.WriteString(w, `<html><body><div id="body">Part2</div></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	rules := contentRulesJSON(
		"ul.list li", "a@text", "a@href", "", "",
		`div#body@text`+"\n"+`@js:result + " carry=" + (typeof carried === "string" ? carried : "NONE") + " base=" + baseUrl`,
		`@put:{carried:span.carry@text}span.next@data-file`+"\n"+`@js:result ? baseUrl.replace(/[^/]+$/, result) : ""`,
	)
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	var bookID uuid.UUID
	seedBookWithTOC(t, base, token, &bookID, srcID, srcSrv.URL+"/carry/toc.html", "Wave56 Content Carry Custom Vars")

	status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
	if status != http.StatusOK {
		t.Fatalf("GET /content status=%d want 200", status)
	}
	want := strings.Join([]string{
		"Part1 carry=NONE base=" + srcSrv.URL + "/carry/c1-p1.html",
		"Part2 carry=TOKEN-W56 base=" + srcSrv.URL + "/carry/c1-p2.html",
	}, "\n")
	if resp.Content != want {
		t.Fatalf("content mismatch:\ngot:  %q\nwant: %q", resp.Content, want)
	}
}

// TestWave56CF0067_ContentNormalSourceAndNextChapterStopNoRegression is a positive
// control verifying normal CSS content rules without baseUrl, relative nextContentUrl
// resolution, and next-chapter truncation do not regress.
func TestWave56CF0067_ContentNormalSourceAndNextChapterStopNoRegression(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/normc/toc.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list">
			<li><a href="/normc/ch1.html">Ch 1</a></li>
			<li><a href="/normc/ch2.html">Ch 2</a></li>
		</ul></body></html>`)
	})
	mux.HandleFunc("/normc/ch1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="content"><p>Normal P1</p></div><a class="next" href="ch1_2.html">Next</a></body></html>`)
	})
	mux.HandleFunc("/normc/ch1_2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="content"><p>Normal P2</p></div><a class="next" href="ch2.html">Next Chapter</a></body></html>`)
	})
	mux.HandleFunc("/normc/ch2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><div id="content"><p>Chapter 2 Body</p></div></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", "a.next@href")
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	var bookID uuid.UUID
	seedBookWithTOC(t, base, token, &bookID, srcID, srcSrv.URL+"/normc/toc.html", "Wave56 Content Normal Control")

	status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
	if status != http.StatusOK {
		t.Fatalf("GET /content status=%d want 200", status)
	}
	want := "Normal P1\nNormal P2"
	if resp.Content != want {
		t.Fatalf("content = %q, want %q", resp.Content, want)
	}
}
