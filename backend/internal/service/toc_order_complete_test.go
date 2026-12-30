package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

func tocOrderRows(values ...string) string {
	var b strings.Builder
	for _, v := range values {
		title, href, _ := strings.Cut(v, "|")
		if href == "" {
			href = "/" + title
		}
		fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, href, title)
	}
	return b.String()
}

func tocOrderFixture(t *testing.T, pages map[string]string) (*TOCService, *headerRecordingFetcher) {
	t.Helper()
	f := &headerRecordingFetcher{fn: func(_ context.Context, u string, _ http.Header) (*fetcher.Response, error) {
		body, ok := pages[u]
		if !ok {
			return nil, fmt.Errorf("unexpected fixture URL %s", u)
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(body)}, nil
	}}
	return NewTOCService(nil, f, nil).WithSleep(func(context.Context, time.Duration) error { return nil }), f
}

func tocOrderCheck(t *testing.T, got []repository.Chapter, want ...string) {
	t.Helper()
	titles := make([]string, 0, len(got))
	var index int32
	for i, ch := range got {
		titles = append(titles, ch.Title)
		if ch.SortOrder != int32(i) {
			t.Fatalf("sort order %d: %d", i, ch.SortOrder)
		}
		if ch.IsVolume {
			if ch.ChapterIndex != nil || ch.URLHash != fmt.Sprintf("volume:%d", i) {
				t.Fatalf("volume order/hash %+v", ch)
			}
		} else {
			if ch.ChapterIndex == nil || *ch.ChapterIndex != index || ch.URLHash != sha256Hex(ch.URL) {
				t.Fatalf("readable order/hash %+v", ch)
			}
			index++
		}
	}
	if !reflect.DeepEqual(titles, want) {
		t.Fatalf("titles=%q want=%q", titles, want)
	}
}

func TestTOCOrderCompleteKeepLast(t *testing.T) {
	const start = "https://book.example/book"
	const p2 = "https://book.example/p2"
	s, _ := tocOrderFixture(t, map[string]string{
		start: tocOrderRows("第810章|/810", "感言|/note", "第809章|/809", "第808章|/808", "第一章|/1", "第二章|/2") + `<a class="next" href="/p2">next</a>`,
		p2:    `<li><a data-volume="true" href="/volume">第二卷</a></li>` + tocOrderRows("第808章|/808", "第809章|/809", "感言|/note", "第810章|/810"),
	})
	r := tocCompleteRules()
	r.IsVolume = "a@data-volume"
	got, err := s.fetchTOC(t.Context(), r, start)
	if err != nil {
		t.Fatal(err)
	}
	tocOrderCheck(t, got, "第一章", "第二章", "第二卷", "第808章", "第809章", "感言", "第810章")
}

func TestTOCOrderCompleteReverseAndPlus(t *testing.T) {
	const start = "https://book.example/book"
	for _, c := range []struct {
		name, rule  string
		body, other string
		want        []string
	}{
		{"reverse-single", "-li", tocOrderRows("3", "2", "1"), "", []string{"1", "2", "3"}},
		{"reverse-xpath", " -//li", tocOrderRows("3", "2", "1"), "", []string{"1", "2", "3"}},
		{"reverse-multi", "-li", tocOrderRows("4", "3") + `<a class="next" href="/p2">next</a>`, tocOrderRows("3", "2", "1"), []string{"1", "2", "3", "4"}},
		{"plus", "+li", tocOrderRows("2", "1", "3"), "", []string{"2", "1", "3"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := tocOrderFixture(t, map[string]string{start: c.body, "https://book.example/p2": c.other})
			r := tocCompleteRules()
			r.ChapterList = c.rule
			got, e := s.fetchTOC(t.Context(), r, start)
			if e != nil {
				t.Fatal(e)
			}
			tocOrderCheck(t, got, c.want...)
		})
	}
}

func TestTOCOrderCompleteBookInfoJump(t *testing.T) {
	const start = "https://book.example/book"
	const dest = "https://cdn.example/full"
	for _, form := range []string{`"bookInfo":{"tocUrl":"a.catalog@href"}`, `"ruleBookInfoTocUrl":"a.catalog@href"`, `"ruleBookInfo":{"tocUrl":"a.catalog@href"}`} {
		t.Run(form, func(t *testing.T) {
			s, f := tocOrderFixture(t, map[string]string{start: tocOrderRows("latest") + `<a class="catalog" href="https://cdn.example/full">all</a>`, dest: tocOrderRows("1", "2", "3")})
			r := parseTOCRules(json.RawMessage(`{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"},` + form + `}`))
			h := http.Header{"Cookie": {"synthetic"}, "Authorization": {"synthetic"}, "X-Auth-Token": {"synthetic"}, "User-Agent": {"synthetic-agent"}}
			got, err := s.fetchTOCWithHeaders(t.Context(), r, start, h)
			if err != nil {
				t.Fatal(err)
			}
			tocOrderCheck(t, got, "1", "2", "3")
			if len(f.calls) != 2 || f.calls[0].url != start || f.calls[1].url != dest {
				t.Fatalf("calls=%+v", f.calls)
			}
			for _, k := range []string{"Cookie", "Authorization", "X-Auth-Token"} {
				if f.calls[0].headers.Get(k) == "" || f.calls[1].headers.Get(k) != "" {
					t.Fatalf("scope %s", k)
				}
			}
			if f.calls[1].headers.Get("User-Agent") != "synthetic-agent" {
				t.Fatal("UA not retained")
			}
		})
	}
	for _, c := range []struct {
		name, link string
		fail       bool
	}{
		{"same", "/book#top", false}, {"empty", "", false}, {"invalid", "javascript:void(0)", true}, {"unsupported", "ftp://book.example/full", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := tocOrderFixture(t, map[string]string{start: tocOrderRows("1") + `<a class="catalog" href="` + c.link + `">all</a>`})
			r := parseTOCRules(json.RawMessage(`{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"},"bookInfo":{"tocUrl":"a.catalog@href"}}`))
			got, err := s.fetchTOC(t.Context(), r, start)
			if c.fail {
				if !errors.Is(err, sandbox.ErrRuleExecution) || len(got) != 0 {
					t.Fatalf("wanted failure, got %v %v", got, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				tocOrderCheck(t, got, "1")
			}
			if len(f.calls) != 1 {
				t.Fatalf("requests=%d", len(f.calls))
			}
		})
	}
}

func TestTOCOrderCompleteQueue(t *testing.T) {
	const start = "https://book.example/book"
	menu := `<select><option value="/book">1</option><option value="/p2">2</option><option value="/p3">3</option></select>`
	s, f := tocOrderFixture(t, map[string]string{start: tocOrderRows("1") + menu, "https://book.example/p2": tocOrderRows("2") + menu, "https://book.example/p3": tocOrderRows("3") + menu})
	r := tocCompleteRules()
	r.NextTocURL = "option@value"
	got, err := s.fetchTOC(t.Context(), r, start)
	if err != nil {
		t.Fatal(err)
	}
	tocOrderCheck(t, got, "1", "2", "3")
	if len(f.calls) != 3 {
		t.Fatalf("requests=%d", len(f.calls))
	}
}
func TestTOCOrderCompleteQueueFailures(t *testing.T) {
	const start = "https://book.example/book"
	for _, c := range []struct{ name, menu, second string }{
		{"single-cycle", `<option value="/book#x">1</option>`, ""},
		{"invalid-later", `<option value="/p2">2</option><option value="javascript:void(0)">bad</option>`, tocOrderRows("2")},
		{"empty-later", `<option value="/p2">2</option><option value="/p3">3</option>`, tocOrderRows("2")},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := tocOrderFixture(t, map[string]string{start: tocOrderRows("1") + c.menu, "https://book.example/p2": c.second, "https://book.example/p3": "<div>empty</div>"})
			r := tocCompleteRules()
			r.NextTocURL = "option@value"
			got, err := s.fetchTOC(t.Context(), r, start)
			if !errors.Is(err, sandbox.ErrRuleExecution) || len(got) != 0 {
				t.Fatalf("wanted atomic failure: rows=%v err=%v", got, err)
			}
		})
	}
}

func TestTOCOrderKeepLastURLAndSkipPlaceholders(t *testing.T) {
	const start = "https://book.example/book"
	body := `<li></li><li><a href="/same">短标题</a></li><li><a>   </a></li>
		<li><a href="/same">卷一</a><b>1</b></li>
		<li><a href="/first">第一章</a></li>
		<li><a href="/same">完整标题</a><i>1</i><time>2026-01-02</time></li>
		<li><a href="/same">卷二</a><b>1</b></li>`
	s, _ := tocOrderFixture(t, map[string]string{start: body})
	r := tocCompleteRules()
	r.IsVolume, r.IsVIP, r.UpdateTime = "b@text", "i@text", "time@text"
	got, err := s.fetchTOC(t.Context(), r, start)
	if err != nil || len(got) != 4 || !got[0].IsVolume || !got[3].IsVolume || got[0].ChapterIndex != nil || got[3].ChapterIndex != nil {
		t.Fatalf("rows=%+v err=%v", got, err)
	}
	if got[1].Title != "第一章" || *got[1].ChapterIndex != 0 || *got[2].ChapterIndex != 1 || got[2].Title != "完整标题" ||
		got[2].URL != "https://book.example/same" || !got[2].IsVIP || got[2].PublishedAt == nil || got[2].PublishedAt.Format(time.DateOnly) != "2026-01-02" {
		t.Fatalf("last occurrence metadata lost: %+v", got)
	}
	s, _ = tocOrderFixture(t, map[string]string{start: `<li></li><li><a>卷一</a><b>1</b></li>`})
	if rows, err := s.fetchTOC(t.Context(), r, start); len(rows) != 0 || !errors.Is(err, sandbox.ErrRuleExecution) || !strings.Contains(err.Error(), "no readable chapters extracted") {
		t.Fatalf("empty catalogue: rows=%v err=%v", rows, err)
	}
}

func TestTOCOrderCompleteQueueLimitAndScopedBranches(t *testing.T) {
	const start = "https://book.example/book"
	s, f := tocOrderFixture(t, map[string]string{start: tocOrderRows("1") + `<option value="https://cdn.example/p2">2</option><option value="https://book.example/p3">3</option>`, "https://cdn.example/p2": tocOrderRows("2"), "https://book.example/p3": tocOrderRows("3")})
	r := tocCompleteRules()
	r.NextTocURL = "option@value"
	h := http.Header{"Cookie": {"fixture"}, "Authorization": {"fixture"}, "User-Agent": {"fixture"}}
	got, err := s.fetchTOCWithHeaders(t.Context(), r, start, h)
	if err != nil {
		t.Fatal(err)
	}
	tocOrderCheck(t, got, "1", "2", "3")
	if len(f.calls) != 3 {
		t.Fatal(len(f.calls))
	}
	for _, i := range []int{1, 2} {
		if f.calls[i].headers.Get("Cookie") != "" || f.calls[i].headers.Get("Authorization") != "" || f.calls[i].headers.Get("User-Agent") != "fixture" {
			t.Fatalf("unsafe scoped branch %d", i)
		}
	}
	var b strings.Builder
	b.WriteString(tocOrderRows("1"))
	for i := 0; i < maxTOCPages; i++ {
		fmt.Fprintf(&b, `<option value="/page-%d">%d</option>`, i, i)
	}
	s, f = tocOrderFixture(t, map[string]string{start: b.String()})
	got, err = s.fetchTOC(t.Context(), r, start)
	if !errors.Is(err, sandbox.ErrRuleExecution) || !strings.Contains(err.Error(), "pagination limit") || len(got) != 0 || len(f.calls) != 1 {
		t.Fatalf("unbounded or partial queue: rows=%d req=%d err=%v", len(got), len(f.calls), err)
	}
}

func TestTOCOrderCompleteGuardedFetchAndExplicit(t *testing.T) {
	const start = "https://book.example/book"
	guarded := fetcher.New(fetcher.Config{})
	for _, mode := range []string{"book-info", "pagination"} {
		for _, bad := range []string{"http://127.0.0.1:80/", "http://10.23.0.1/", "http://169.254.169.254/"} {
			t.Run(mode+bad, func(t *testing.T) {
				f := &headerRecordingFetcher{fn: func(ctx context.Context, u string, h http.Header) (*fetcher.Response, error) {
					if u != start {
						return guarded.Get(ctx, u, h)
					}
					body := tocOrderRows("1") + `<a class="catalog" href="` + bad + `">complete</a><option value="` + bad + `">bad</option>`
					return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(body)}, nil
				}}
				s := NewTOCService(nil, f, nil).WithSleep(func(context.Context, time.Duration) error { return nil })
				r := tocCompleteRules()
				if mode == "book-info" {
					r.BookInfoTOCURL = "a.catalog@href"
				} else {
					r.NextTocURL = "option@value"
				}
				got, err := s.fetchTOC(t.Context(), r, start)
				if !errors.Is(err, fetcher.ErrSSRFBlocked) || len(got) != 0 || len(f.calls) != 2 {
					t.Fatalf("guarded fetch expected: rows=%d calls=%d err=%v", len(got), len(f.calls), err)
				}
			})
		}
	}
	s, f := tocOrderFixture(t, map[string]string{start: tocOrderRows("1") + `<a class="catalog" href="/must-not-fetch">all</a>`})
	r := tocCompleteRules()
	r.BookInfoTOCURL = "a.catalog@href"
	got, err := s.fetchTOCFromURL(t.Context(), r, start, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	tocOrderCheck(t, got, "1")
	if len(f.calls) != 1 {
		t.Fatal("explicit toc URL must win")
	}
}
