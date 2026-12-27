//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

const be04U1 = "https://be04.invalid/u1"
const be04U2 = "https://be04.invalid/u2"

type be04Fetcher struct {
	fail    string
	entered chan struct{}
	resume  chan struct{}
}

func (f *be04Fetcher) Get(ctx context.Context, url string, _ http.Header) (*fetcher.Response, error) {
	if f.entered != nil && url == be04U2 {
		close(f.entered)
		select {
		case <-f.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if url == f.fail {
		return nil, fmt.Errorf("%w: synthetic failure", fetcher.ErrUpstreamError)
	}
	if url != be04U1 && url != be04U2 {
		return nil, fmt.Errorf("unexpected fixture link %s", url)
	}
	body := fmt.Sprintf(`<ul><li><a href="%s/ch1">oldtitle</a></li><li><a href="%s/ch2">chapter2</a></li></ul>`, url, url)
	return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte(body)}, nil
}

type be04Fixture struct {
	relocationFixture
	m      *MappingService
	toc    *TOCService
	ft     *be04Fetcher
	u1, u2 uuid.UUID
}

func be04Seed(t *testing.T) *be04Fixture {
	t.Helper()
	f := &be04Fixture{relocationFixture: relocationSeed(t, 0), ft: &be04Fetcher{}}
	f.m = NewMappingService(f.pool)
	f.toc = NewTOCService(f.pool, f.ft, nil)
	ctx := t.Context()
	var old uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT id FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", f.book, f.b).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Delete(ctx, f.user, f.book, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE book_sources SET rules='{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"},"ruleContent":{"content":"p@text"}}' WHERE id=$1`, f.b); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO bookmarks(user_id,book_id,chapter_index,char_offset,chapter_title,note) VALUES($1,$2,40,7,'oldtitle','keep');`, f.user, f.book); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO chapter_source_overrides(user_id,book_id,chapter_index,source_id,chapter_url,chapter_title,normalized_title,status) VALUES($1,$2,0,$3,'https://be04.invalid/override','kept','kept','active')`, f.user, f.book, f.b); err != nil {
		t.Fatal(err)
	}
	x, e := f.m.Add(ctx, f.user, f.book, f.b, be04U1, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.u1 = x.ID
	f.refresh(t, be04U1)
	x, e = f.m.Add(ctx, f.user, f.book, f.b, be04U2, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.u2 = x.ID
	return f
}
func (f *be04Fixture) refresh(t *testing.T, want string) {
	t.Helper()
	v, e := f.toc.GetChapters(t.Context(), f.user, f.book, &f.b, true)
	if e != nil || v == nil || v.Total != 2 || len(v.Items) != 2 || v.Items[0].URL != want+"/ch1" || v.Items[1].URL != want+"/ch2" {
		t.Fatalf("refresh expected %s: %+v %v", want, v, e)
	}
}
func (f *be04Fixture) state(t *testing.T) string {
	t.Helper()
	var x string
	if e := f.pool.QueryRow(t.Context(), `SELECT jsonb_build_array(to_jsonb(b),(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.id) FROM reading_progress p WHERE p.book_id=b.id),(SELECT jsonb_agg(to_jsonb(o) ORDER BY o.id) FROM chapter_source_overrides o WHERE o.book_id=b.id),(SELECT jsonb_agg(to_jsonb(k) ORDER BY k.id) FROM bookmarks k WHERE k.book_id=b.id))::text FROM books b WHERE id=$1`, f.book).Scan(&x); e != nil {
		t.Fatal(e)
	}
	return x
}
func (f *be04Fixture) catalogue(t *testing.T) string {
	t.Helper()
	var x string
	if e := f.pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(url,'|' ORDER BY sort_order),'') FROM chapters WHERE book_id=$1 AND source_id=$2`, f.book, f.b).Scan(&x); e != nil {
		t.Fatal(e)
	}
	return x
}
func (f *be04Fixture) stamps(t *testing.T) string {
	t.Helper()
	var x string
	if e := f.pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(book_url||':'||(last_synced_at IS NOT NULL)::text,'|' ORDER BY book_url),'') FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, f.book, f.b).Scan(&x); e != nil {
		t.Fatal(e)
	}
	return x
}
func (f *be04Fixture) delete(t *testing.T, id uuid.UUID) {
	t.Helper()
	if e := f.m.Delete(t.Context(), f.user, f.book, id); e != nil {
		t.Fatal(e)
	}
}
func (f *be04Fixture) assertReject(t *testing.T, url *string, dry bool) {
	t.Helper()
	before := f.state(t)
	_, e := f.m.Switch(t.Context(), f.user, f.book, f.b, url, dry)
	if !errors.Is(e, ErrRelocationFailed) {
		t.Errorf("wrong directory accepted explicit=%t dry=%t err=%v", url != nil, dry, e)
	}
	if before != f.state(t) {
		t.Error("rejected switch mutated active/progress/bookmark/override")
	}
}
func (f *be04Fixture) accept(t *testing.T, url *string, want string) {
	t.Helper()
	before := f.state(t)
	if _, e := f.m.Switch(t.Context(), f.user, f.book, f.b, url, true); e != nil {
		t.Fatalf("preview: %v", e)
	}
	if before != f.state(t) {
		t.Fatal("preview mutated state")
	}
	if _, e := f.m.Switch(t.Context(), f.user, f.book, f.b, url, false); e != nil {
		t.Fatalf("switch: %v", e)
	}
	var got string
	if e := f.pool.QueryRow(t.Context(), "SELECT active_book_url FROM books WHERE id=$1", f.book).Scan(&got); e != nil || got != want {
		t.Fatalf("active URL %q %v", got, e)
	}
	if f.catalogue(t) != want+"/ch1|"+want+"/ch2" {
		t.Fatal("switched to wrong catalogue")
	}
}
func TestR2BE04MultiURLDeleteOwner(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, dry := range []bool{false, true} {
			t.Run(fmt.Sprintf("explicit_%t/preview_%t", explicit, dry), func(t *testing.T) {
				f := be04Seed(t)
				f.refresh(t, be04U2)
				if s := f.stamps(t); s != be04U1+":false|"+be04U2+":true" {
					t.Errorf("wrong owner stamps %s", s)
				}
				before := f.state(t)
				f.delete(t, f.u2)
				if before != f.state(t) {
					t.Error("delete mutated protected state")
				}
				if s := f.catalogue(t); s != "" {
					t.Errorf("stale physical catalogue %s", s)
				}
				var u *string
				if explicit {
					v := be04U1
					u = &v
				}
				f.assertReject(t, u, dry)
				if t.Failed() {
					return
				}
				f.refresh(t, be04U1)
				f.accept(t, u, be04U1)
			})
		}
	}
}
func TestR2BE04DeleteNonOwnerKeepsCatalogue(t *testing.T) {
	f := be04Seed(t)
	f.refresh(t, be04U2)
	// A further refresh without any Add must select the published owner even
	// when automatic timestamp triggers gave the invalidated sibling the same time.
	f.refresh(t, be04U2)
	f.delete(t, f.u1)
	if f.catalogue(t) != be04U2+"/ch1|"+be04U2+"/ch2" {
		t.Fatal("nonowner deletion lost valid catalogue")
	}
	f.accept(t, nil, be04U2)
}
func TestR2BE04HistoricalAmbiguity(t *testing.T) {
	f := be04Seed(t)
	f.refresh(t, be04U2)
	// Explicitly simulate pre-fix historical dual claim evidence; the directory
	// itself was created by real service fetches above.
	if _, e := f.pool.Exec(t.Context(), "UPDATE book_source_mappings SET last_synced_at=now() WHERE id=$1", f.u1); e != nil {
		t.Fatal(e)
	}
	f.assertReject(t, nil, true)
	f.delete(t, f.u2)
	if f.catalogue(t) != "" {
		t.Errorf("ambiguous historical catalogue retained %s", f.catalogue(t))
	}
	f.assertReject(t, nil, false)
	if t.Failed() {
		return
	}
	f.refresh(t, be04U1)
	f.accept(t, nil, be04U1)
}
func TestR2BE04FailedRefreshKeepsOwner(t *testing.T) {
	f := be04Seed(t)
	before := f.catalogue(t)
	stamps := f.stamps(t)
	protected := f.state(t)
	f.ft.fail = be04U2
	if _, e := f.toc.GetChapters(t.Context(), f.user, f.book, &f.b, true); e == nil {
		t.Fatal("fixture failure not observed")
	}
	if before != f.catalogue(t) || stamps != f.stamps(t) || protected != f.state(t) {
		t.Fatal("failed fetch changed publication")
	}
	f.delete(t, f.u2)
	f.accept(t, nil, be04U1)
}
func TestR2BE04PublishRollback(t *testing.T) {
	f := be04Seed(t)
	before, stamps, protected := f.catalogue(t), f.stamps(t), f.state(t)
	name := "be04_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	q := fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'BE04 injected publication failure'; END $$; CREATE TRIGGER %s BEFORE UPDATE ON book_source_mappings FOR EACH ROW WHEN(OLD.id='%s'::uuid AND NEW.last_synced_at IS NOT NULL) EXECUTE FUNCTION %s()`, name, name, f.u2, name)
	if _, e := f.pool.Exec(t.Context(), q); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, e := f.pool.Exec(context.Background(), fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON book_source_mappings; DROP FUNCTION IF EXISTS %s()", name, name)); e != nil {
			t.Error(e)
		}
	})
	if _, e := f.toc.GetChapters(t.Context(), f.user, f.book, &f.b, true); e == nil || !strings.Contains(e.Error(), "BE04 injected publication failure") {
		t.Fatalf("expected real injected DB failure, got %v", e)
	}
	if before != f.catalogue(t) || stamps != f.stamps(t) || protected != f.state(t) {
		t.Fatal("publication rollback changed state")
	}
	f.delete(t, f.u2)
	f.accept(t, nil, be04U1)
}
func TestR2BE04RefreshDeleteInterleave(t *testing.T) {
	for _, owner := range []bool{false, true} {
		t.Run(fmt.Sprintf("owner_%t", owner), func(t *testing.T) {
			f := be04Seed(t)
			if owner {
				f.refresh(t, be04U2)
			}
			before := f.catalogue(t)
			f.ft.entered = make(chan struct{})
			f.ft.resume = make(chan struct{})
			done := make(chan error, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			go func() { _, e := f.toc.GetChapters(ctx, f.user, f.book, &f.b, true); done <- e }()
			select {
			case <-f.ft.entered:
			case <-ctx.Done():
				t.Fatal("missing fetch barrier")
			}
			f.delete(t, f.u2)
			close(f.ft.resume)
			select {
			case e := <-done:
				if !errors.Is(e, ErrRelocationFailed) {
					t.Errorf("deleted mapping re-published %v", e)
				}
			case <-ctx.Done():
				t.Fatal("refresh did not terminate")
			}
			if owner {
				if f.catalogue(t) != "" {
					t.Errorf("deleted owner catalogue survived %s", f.catalogue(t))
				}
				f.assertReject(t, nil, true)
			} else {
				if before != f.catalogue(t) {
					t.Fatal("deleted nonowner removed valid catalogue")
				}
				f.accept(t, nil, be04U1)
			}
		})
	}
}
func TestR2BE04ScopeAndActiveProtection(t *testing.T) {
	f := be04Seed(t)
	other := be04Seed(t)
	f.refresh(t, be04U2)
	other.refresh(t, be04U2)
	otherState, otherCatalogue, otherStamps := other.state(t), other.catalogue(t), other.stamps(t)
	var active uuid.UUID
	if e := f.pool.QueryRow(t.Context(), "SELECT id FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", f.book, f.a).Scan(&active); e != nil {
		t.Fatal(e)
	}
	if e := f.m.Delete(t.Context(), f.user, f.book, active); !errors.Is(e, ErrMappingActive) {
		t.Fatalf("active deletion %v", e)
	}
	if e := f.m.Delete(t.Context(), other.user, f.book, f.u2); !errors.Is(e, repository.ErrNotFound) {
		t.Fatalf("foreign delete %v", e)
	}
	f.delete(t, f.u2)
	if otherState != other.state(t) || otherCatalogue != other.catalogue(t) || otherStamps != other.stamps(t) {
		t.Fatal("unrelated tenant changed")
	}
}

// An ordinary non-forced TOC read must never expose another URL's catalogue.
func TestR2BE04StandbyReadOwnership(t *testing.T) {
	t.Run("newer_pending_url", func(t *testing.T) {
		f := be04Seed(t)
		v, e := f.toc.GetChapters(t.Context(), f.user, f.book, &f.b, false)
		if e != nil || v == nil || v.Total != 2 || len(v.Items) != 2 || v.Items[0].URL != be04U2+"/ch1" {
			t.Errorf("ordinary read returned cached wrong URL instead of refreshing new target: %+v %v", v, e)
		}
	})
	t.Run("historical_dual_claim_refresh_failure", func(t *testing.T) {
		f := be04Seed(t)
		f.refresh(t, be04U2)
		if _, e := f.pool.Exec(t.Context(), "UPDATE book_source_mappings SET last_synced_at=now() WHERE id=$1", f.u1); e != nil {
			t.Fatal(e)
		}
		selected, e := repository.NewMappingRepository().GetBySourceID(t.Context(), f.pool, f.user, f.book, f.b)
		if e != nil {
			t.Fatal(e)
		}
		f.ft.fail = selected.BookURL
		before, stamps, protected := f.catalogue(t), f.stamps(t), f.state(t)
		if v, e := f.toc.GetChapters(t.Context(), f.user, f.book, &f.b, false); e == nil || v != nil {
			t.Errorf("historical ambiguous TOC reused %+v %v", v, e)
		}
		if before != f.catalogue(t) || stamps != f.stamps(t) || protected != f.state(t) {
			t.Fatal("failed historical refresh mutated state")
		}
		if t.Failed() {
			return
		}
		f.ft.fail = ""
		f.refresh(t, selected.BookURL)
		other := f.u1
		if selected.ID == f.u1 {
			other = f.u2
		}
		f.delete(t, other)
		f.accept(t, nil, selected.BookURL)
	})
}

func TestR2BE04CacheOwnership(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		t.Run(fmt.Sprintf("bounded_%t", bounded), func(t *testing.T) {
			f := be04Seed(t)
			f.refresh(t, be04U2)
			// Normalize the ownership fixture to one marker even on R1, so a real
			// job can be queued before simulating the old dual-claim state.
			if _, e := f.pool.Exec(t.Context(), "UPDATE book_source_mappings SET last_synced_at=NULL WHERE id=$1", f.u1); e != nil {
				t.Fatal(e)
			}
			var calls int
			ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
				calls++
				return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<p>synthetic</p>")}, nil
			})
			wp := NewWorkerPool(f.pool, 1, nil)
			js := NewJobService(f.pool, NewContentService(f.pool, ft, nil, cache.NewMemory(), nil, nil), wp, nil)
			wp.SetExecuteFunc(js.ExecuteJob)
			input := CacheBookInput{SourceID: &f.b}
			if bounded {
				v := 1
				input.ToChapter = &v
			}
			j, e := js.CacheBook(t.Context(), f.user, f.book, input)
			if e != nil {
				t.Fatal(e)
			}
			// A historically ambiguous catalogue was encountered after queueing.
			if _, e := f.pool.Exec(t.Context(), "UPDATE book_source_mappings SET last_synced_at=now() WHERE id=$1", f.u1); e != nil {
				t.Fatal(e)
			}
			if !wp.executeNext(t.Context()) {
				t.Fatal("cache worker did not claim")
			}
			final, e := js.Get(t.Context(), f.user, j.ID)
			if e != nil || final.Status != "succeeded" {
				t.Fatalf("terminal result %+v %v", final, e)
			}
			if calls != 0 {
				t.Errorf("ambiguous background catalogue fetched %d bodies", calls)
			}
			if j, e := js.CacheBook(t.Context(), f.user, f.book, input); !errors.Is(e, ErrRelocationFailed) {
				t.Errorf("ambiguous admission accepted %v", e)
				if j != nil {
					_ = js.Cancel(t.Context(), f.user, j.ID)
				}
			}
			if t.Failed() {
				return
			}
			selected, e := repository.NewMappingRepository().GetBySourceID(t.Context(), f.pool, f.user, f.book, f.b)
			if e != nil {
				t.Fatal(e)
			}
			f.refresh(t, selected.BookURL)
			j, e = js.CacheBook(t.Context(), f.user, f.book, input)
			if e != nil {
				t.Fatal(e)
			}
			if !wp.executeNext(t.Context()) {
				t.Fatal("recovered job not claimed")
			}
			final, e = js.Get(t.Context(), f.user, j.ID)
			if e != nil || final.Status != "succeeded" || calls != 2 {
				t.Fatalf("recovered owner cache job=%+v calls=%d err=%v", final, calls, e)
			}
		})
	}
}
