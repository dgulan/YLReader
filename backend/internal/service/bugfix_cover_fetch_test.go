package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

type coverFetchWitness struct {
	fn func(context.Context, string, http.Header, int64) (*fetcher.Response, error)
}

func (f coverFetchWitness) Get(ctx context.Context, u string, h http.Header) (*fetcher.Response, error) {
	return f.fn(ctx, u, h, 0)
}
func (f coverFetchWitness) GetImage(ctx context.Context, u string, h http.Header, limit int64) (*fetcher.Response, error) {
	return f.fn(ctx, u, h, limit)
}
func TestCoverFetchRefererRetry(t *testing.T) {
	png := coverPixels(t, 24, 36)
	for _, tc := range []struct {
		name    string
		status  int
		retry   bool
		body    []byte
		err     error
		cancel  bool
		success bool
	}{
		{"403-retry", 403, true, png, nil, false, true},
		{"404-retry", 404, true, png, nil, false, true},
		{"first-success", 200, false, png, nil, false, true},
		{"401-no-retry", 401, false, png, nil, false, false},
		{"500-no-retry", 500, false, png, nil, false, false},
		{"blocked-no-retry", 0, false, nil, fetcher.ErrUnsafeURL, false, false},
		{"cancel-no-retry", 403, false, png, nil, true, false},
		{"retry-svg", 403, true, []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), nil, false, false},
		{"retry-oversized", 404, true, make([]byte, maxCoverProxyBytes+1), nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			calls := 0
			original := http.Header{"Referer": {"https://books.example/"}, "User-Agent": {"synthetic"}, "Accept": {"image/*"}}
			f := coverFetchWitness{fn: func(c context.Context, u string, h http.Header, limit int64) (*fetcher.Response, error) {
				calls++
				d, ok := c.Deadline()
				if !ok || d != deadline || limit != maxCoverProxyBytes {
					t.Fatalf("context/budget drift %v %v", d, limit)
				}
				if h.Get("Cookie") != "" || h.Get("Authorization") != "" || h.Get("User-Agent") != "synthetic" || h.Get("Accept") != "image/*" {
					t.Fatal("header boundary")
				}
				if calls == 1 {
					if h.Get("Referer") != "https://books.example/" {
						t.Fatal("first Referer missing")
					}
					if tc.cancel {
						cancel()
					}
					return &fetcher.Response{StatusCode: tc.status, Body: tc.body}, tc.err
				}
				if calls != 2 || h.Get("Referer") != "" {
					t.Fatal("retry referer or count")
				}
				return &fetcher.Response{StatusCode: 200, Body: tc.body}, nil
			}}
			svc := NewBookService(nil, nil, nil).WithFetcher(f, nil)
			data, typ, err := svc.fetchRemoteCover(ctx, "https://image.example/cover.png", original)
			if tc.success {
				if err != nil || typ != "image/png" || len(data) != len(png) {
					t.Errorf("image rejected %v %s", err, typ)
				}
			} else if !errors.Is(err, repository.ErrNotFound) {
				t.Errorf("expected fail closed, got %v", err)
			}
			expected := 1
			if tc.retry {
				expected = 2
			}
			if calls != expected {
				t.Errorf("requests=%d want=%d", calls, expected)
			}
			if original.Get("Referer") != "https://books.example/" {
				t.Error("original header mutated")
			}
		})
	}
}
func TestCoverFetchSearchListMultiAndAliases(t *testing.T) {
	svc := NewSearchService(nil, nil, nil)
	body := `<article><a class="book" href="/book">书名</a><a class="cover" data-cover="data:image/png,blank&#10;/cover/yes.png&#10;/cover/no.png">cover</a></article>`
	for _, c := range []struct {
		name string
		raw  string
	}{
		{"nested", `{"search":{"bookList":"article","name":"a.book@text","bookUrl":"a.book@href","coverUrl":"a.cover@data-cover"}}`},
		{"nestedAlias", `{"search":{"bookList":"article","name":"a.book@text","bookUrl":"a.book@href","coverURL":"a.cover@data-cover"}}`},
		{"flatAlias", `{"ruleSearchList":"article","ruleSearchName":"a.book@text","ruleSearchBookUrl":"a.book@href","ruleSearchCoverURL":"a.cover@data-cover"}`},
		{"legacyAlias", `{"ruleSearch":{"bookList":"article","name":"a.book@text","bookUrl":"a.book@href","coverURL":"a.cover@data-cover"}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			x, err := svc.parseBookList(t.Context(), body, "https://books.example/list", parseSearchRules(json.RawMessage(c.raw)))
			if err != nil || len(x) != 1 || x[0].CoverURL != "https://books.example/cover/yes.png" {
				t.Fatalf("book list %+v err %v", x, err)
			}
		})
	}
	r := parseSearchRules(json.RawMessage(`{"search":{"coverUrl":"first","coverURL":"second"},"ruleSearchCoverURL":"third"}`))
	if r.CoverURL != "first" {
		t.Fatalf("canonical priority %q", r.CoverURL)
	}
}
func TestCoverFetchGBKDetail(t *testing.T) {
	target := os.Getenv("COVER_FETCH_CHARSET_URL")
	if target == "" {
		t.Skip("isolated documentation-IP fixture not configured")
	}
	if !strings.HasPrefix(target, "http://192.0.2.23:8080/") {
		t.Fatal("fixture must stay on dedicated documentation-IP network")
	}
	charset := "gbk"
	src := &repository.BookSource{BookSourceURL: target, Charset: &charset, Rules: json.RawMessage(`{"bookInfo":{"coverUrl":"a[data-label='掳ABC']@href"}}`)}
	svc := NewBookService(nil, nil, nil).WithFetcher(fetcher.New(fetcher.Config{}), nil)
	if got := derefString(svc.fetchBookCover(t.Context(), src, target)); got != "http://192.0.2.23:8080/gbk-cover.png" {
		t.Fatalf("real GBK detail without declared response charset: cover %q", got)
	}
}
func TestCoverFetchSSRFDirect(t *testing.T) {
	svc := NewBookService(nil, nil, nil).WithFetcher(fetcher.New(fetcher.Config{}), nil)
	for _, url := range []string{"http://127.0.0.1/cover.png", "http://10.0.0.1/cover.png", "http://169.254.169.254/cover.png"} {
		if _, _, err := svc.fetchRemoteCover(t.Context(), url, http.Header{"Referer": {"https://books.example/"}}); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("unsafe target accepted %s %v", url, err)
		}
	}
}
