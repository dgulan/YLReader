//go:build integration

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

func TestIntegrationCoverFetchBackfill(t *testing.T) {
	pool := testutil.TestPool(t)
	ctx := t.Context()
	uid, _, _ := seedUser(t, pool)
	const origin = "https://cover-fixture.invalid"
	rules := `{"bookInfo":{"coverUrl":"a.cover@href","tocUrl":"a.catalog@href"},"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"}}`
	src := seedSource(t, pool, uid, origin, rules)
	bs := service.NewBookService(pool, nil, nil)
	repo := repository.NewBookRepository()
	newBook := func(name string, existing *string) *repository.Book {
		t.Helper()
		b, _, e := bs.Create(ctx, uid, service.CreateBookInput{Name: name, Author: "synthetic", SourceID: src, BookURL: origin + "/book-" + name, CoverURL: existing})
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	var calls []string
	variant := "normal"
	var racingBook uuid.UUID
	f := mockFetcher{fn: func(_ context.Context, u string, h http.Header) (*fetcher.Response, error) {
		calls = append(calls, u)
		if variant == "concurrent-custom" && strings.Contains(u, "/book-") {
			if _, e := pool.Exec(ctx, "UPDATE books SET custom_cover_url=$1 WHERE id=$2", origin+"/concurrent.png", racingBook); e != nil {
				return nil, e
			}
		}
		body := `<a class="cover" href="/detail-cover.png">cover</a><a class="catalog" href="/catalog">catalog</a>`
		if strings.HasSuffix(u, "/catalog") {
			body = `<li><a href="/one">One</a></li><li><a href="/two">Two</a></li><a class="cover" href="/wrong-page.png">cover</a>`
			if variant == "conflict" {
				body += `<li><a href="/one">Conflict</a></li>`
			}
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(body)}, nil
	}}
	toc := service.NewTOCService(pool, f, nil)
	refresh := func(b *repository.Book, ok bool) {
		t.Helper()
		calls = nil
		got, e := toc.GetChapters(ctx, uid, b.ID, nil, true)
		if ok && (e != nil || got.Total != 2) {
			t.Fatalf("refresh %v %v", got, e)
		}
		if !ok && e == nil {
			t.Fatal("conflict accepted")
		}
		if len(calls) != 2 || calls[0] != *b.ActiveBookURL || calls[1] != origin+"/catalog" {
			t.Fatalf("extra/wrong requests %v", calls)
		}
	}
	read := func(id uuid.UUID) *repository.Book {
		t.Helper()
		b, e := repo.Get(ctx, pool, uid, id)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	want := origin + "/detail-cover.png"
	existing := origin + "/existing.png"
	custom := origin + "/custom.png"
	for _, mode := range []string{"empty", "existing", "custom", "both", "atomic-conflict", "concurrent-custom"} {
		t.Run(mode, func(t *testing.T) {
			variant = "normal"
			var pre *string
			if mode == "existing" || mode == "both" {
				pre = &existing
			}
			b := newBook(mode, pre)
			if mode == "concurrent-custom" {
				racingBook = b.ID
				variant = mode
			}
			if mode == "custom" || mode == "both" {
				if _, e := pool.Exec(ctx, "UPDATE books SET custom_cover_url=$1 WHERE id=$2", custom, b.ID); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "atomic-conflict" {
				variant = "conflict"
				refresh(b, false)
				x := read(b.ID)
				if x.CoverURL != nil || x.TotalChapters != 0 {
					t.Fatal("failed catalogue changed cover or chapters")
				}
				return
			}
			refresh(b, true)
			x := read(b.ID)
			if mode == "concurrent-custom" {
				if x.CustomCoverURL == nil || *x.CustomCoverURL != origin+"/concurrent.png" || x.CoverURL != nil {
					t.Fatal("locked current custom cover not preserved")
				}
				variant = "normal"
			}
			if mode == "empty" {
				if x.CoverURL == nil || *x.CoverURL != want {
					t.Errorf("empty cover not backfilled from detail: %v", x.CoverURL)
				}
			} else if pre != nil {
				if x.CoverURL == nil || *x.CoverURL != *pre {
					t.Error("existing cover overwritten")
				}
			} else if x.CoverURL != nil {
				t.Error("custom-only cover got backfilled")
			}
			if mode == "custom" || mode == "both" {
				if x.CustomCoverURL == nil || *x.CustomCoverURL != custom {
					t.Fatal("custom overwritten")
				}
			}
			version, updated := x.Version, x.UpdatedAt
			refresh(b, true)
			y := read(b.ID)
			if y.Version != version || !y.UpdatedAt.Equal(updated) {
				t.Fatalf("unchanged refresh updated books version/time %d -> %d", version, y.Version)
			}
		})
	}
	t.Run("explicit-toc", func(t *testing.T) {
		variant = "normal"
		b := newBook("explicit", nil)
		if _, e := pool.Exec(ctx, "UPDATE book_source_mappings SET toc_url=$1 WHERE book_id=$2 AND source_id=$3", origin+"/catalog", b.ID, src); e != nil {
			t.Fatal(e)
		}
		calls = nil
		got, e := toc.GetChapters(ctx, uid, b.ID, nil, true)
		if e != nil || got.Total != 2 || read(b.ID).CoverURL != nil || len(calls) != 1 || calls[0] != origin+"/catalog" {
			t.Fatalf("explicit mapping leaked catalog cover or extra calls %v %v %v", got, e, calls)
		}
	})

}

func TestIntegrationCoverFetchProxy(t *testing.T) {
	pool := testutil.TestPool(t)
	ctx := t.Context()
	uid, _, _ := seedUser(t, pool)
	const origin = "https://cover-proxy-fixture.invalid"
	src := seedSource(t, pool, uid, origin, "{}")
	if _, e := pool.Exec(ctx, `UPDATE book_sources SET header='{"Cookie":"synthetic","Authorization":"synthetic"}'::jsonb WHERE id=$1`, src); e != nil {
		t.Fatal(e)
	}
	bs := service.NewBookService(pool, nil, nil)
	link := "https://image-fixture.invalid/a.png"
	b, _, e := bs.Create(ctx, uid, service.CreateBookInput{Name: "proxy", Author: "synthetic", SourceID: src, BookURL: origin + "/book", CoverURL: &link})
	if e != nil {
		t.Fatal(e)
	}
	data := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82}
	calls := 0
	f := mockFetcher{fn: func(_ context.Context, u string, h http.Header) (*fetcher.Response, error) {
		calls++
		if u != link || h.Get("Cookie") != "" || h.Get("Authorization") != "" || h.Get("Accept") != "image/*" || h.Get("User-Agent") == "" {
			t.Fatal("unsafe cover proxy headers or URL")
		}
		if calls == 1 {
			if h.Get("Referer") != origin+"/" {
				t.Fatal("initial referer")
			}
			return &fetcher.Response{StatusCode: 403}, nil
		}
		if calls != 2 || h.Get("Referer") != "" {
			t.Fatal("retry boundary")
		}
		return &fetcher.Response{StatusCode: 200, Body: data}, nil
	}}
	got, typ, e := bs.WithFetcher(f, nil).FetchCover(ctx, uid, b.ID)
	if e != nil || typ != "image/png" || len(got) != len(data) || calls != 2 {
		t.Fatalf("cover proxy %v %s %d calls=%d", e, typ, len(got), calls)
	}
	if _, _, e = bs.FetchCover(ctx, uuid.New(), b.ID); e == nil || calls != 2 {
		t.Fatal("cross-user proxy fetch")
	}

	// Search preview cover proxy: enforces source ownership, enabled status, safe headers and 403 retry.
	calls = 0
	got, typ, e = bs.FetchSearchCover(ctx, uid, src, link, origin+"/detail/1")
	if e != nil || typ != "image/png" || len(got) != len(data) || calls != 2 {
		t.Fatalf("search cover proxy %v %s %d calls=%d", e, typ, len(got), calls)
	}
	if _, _, e = bs.FetchSearchCover(ctx, uuid.New(), src, link, ""); e == nil || calls != 2 {
		t.Fatal("cross-user search cover fetch")
	}
	if _, _, e = bs.FetchSearchCover(ctx, uid, src, "http://127.0.0.1/secret.png", ""); e == nil || calls != 2 {
		t.Fatal("SSRF search cover fetch")
	}
	if _, e := pool.Exec(ctx, "UPDATE book_sources SET enabled=false WHERE id=$1", src); e != nil {
		t.Fatal(e)
	}
	if _, _, e = bs.FetchSearchCover(ctx, uid, src, link, ""); e == nil || calls != 2 {
		t.Fatal("disabled source search cover fetch")
	}
}
