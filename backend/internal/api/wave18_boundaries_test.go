//go:build integration

package api_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
)

func wave18CreateSource(t *testing.T, base, token, url, name string, weight int, enabled bool) uuid.UUID {
	t.Helper()
	status, raw := doJSON(t, "POST", base+"/sources", token, mustJSON(t, map[string]any{
		"book_source_url": url, "book_source_name": name, "book_source_group": "wave18", "weight": weight, "enabled": enabled,
	}))
	if status != 201 {
		t.Fatalf("create source status=%d response=%s", status, raw)
	}
	return decodeWave14[api.Source](t, raw).Id
}

func TestWave18SearchLinkProjection(t *testing.T) {
	const (
		a          = "https://a.fixture.invalid"
		b          = "http://b.fixture.invalid"
		deniedHost = "http://[fd00::1]/synthetic"
		deniedUser = "https://fixture@reject.fixture.invalid/synthetic"
	)
	doc := func(name, book, toc string) string {
		return fmt.Sprintf("<div class='book'><a class='name' href='%s'>%s</a><a class='toc' href='%s'>TOC</a></div>", book, name, toc)
	}
	mock := newTOCMock(map[string]string{
		a + "/search?searchKey=fixture&page=1": doc("Relative", "/book/1", "/toc/1") +
			doc("No TOC", b+"/book/2", "") +
			doc("Rejected TOC", "/book/3", deniedUser) +
			doc("Private fallback", deniedHost, "/etc-invalid") +
			doc("User info fallback", deniedUser, deniedHost) +
			doc("Bad book even with valid TOC", deniedUser, "/toc/4") +
			doc("", "/book/5", "/toc/5") + doc("No book", "", "/toc/6"),
		b + "/search?searchKey=fixture&page=1": doc("Other source", "/book/8", "https://toc.fixture.invalid/8"),
	})
	ts, pool := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	u, n, p := seedUser(t, pool)
	token := login(t, base, n, p)
	rules := func(origin string) string {
		return fmt.Sprintf("{\"search\":{\"searchUrl\":%q,\"bookList\":\"div.book\",\"name\":\".name@text\",\"bookUrl\":\".name@href\",\"tocUrl\":\".toc@href\"}}", origin+"/search")
	}
	aid := seedSource(t, pool, u, a, rules(a))
	bid := seedSource(t, pool, u, b, rules(b))
	type link struct {
		Name string
		Book string `json:"book_url"`
		TOC  string `json:"toc_url"`
	}
	type group struct {
		Source uuid.UUID `json:"source_id"`
		Items  []link
	}
	type result struct {
		Groups   []group
		Total    int
		Failures []struct{ Code string }
	}
	status, raw := doJSON(t, "GET", base+"/search?keyword=fixture", token, nil)
	if status != 200 {
		t.Fatalf("search HTTP=%d response=%s", status, raw)
	}
	got := decodeWave14[result](t, raw)
	expected := map[uuid.UUID][]link{
		aid: {{"Relative", a + "/book/1", a + "/toc/1"}, {"No TOC", b + "/book/2", b + "/book/2"}, {"Rejected TOC", a + "/book/3", a + "/book/3"}},
		bid: {{"Other source", b + "/book/8", "https://toc.fixture.invalid/8"}},
	}
	actual := make(map[uuid.UUID][]link)
	t.Logf("CF-0064 HTTP=%d origin_fetches=%d source_A=%s source_B=%s output=%s", status, mock.Count(), aid, bid, raw)
	for _, g := range got.Groups {
		if _, ok := actual[g.Source]; ok {
			t.Errorf("duplicate group for %s", g.Source)
		}
		actual[g.Source] = g.Items
	}
	if mock.Count() != 2 || len(got.Failures) != 0 || got.Total != 4 || !maps.EqualFunc(actual, expected, slices.Equal[[]link, link]) {
		t.Errorf("projection differs from allowed source/name/BookURL/TOCURL sets: got=%v expected=%v", actual, expected)
	}
}

func TestWave18BooksStatus(t *testing.T) {
	ts, pool := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	u, n, p := seedUser(t, pool)
	peer, pn, pp := seedUser(t, pool)
	token, peerToken := login(t, base, n, p), login(t, base, pn, pp)
	source := wave18CreateSource(t, base, token, "https://status.fixture.invalid", "status", 0, true)
	other := wave18CreateSource(t, base, peerToken, "https://status.fixture.invalid", "status", 0, true)
	want := map[string]uuid.UUID{}
	all := []uuid.UUID{}
	for _, v := range []string{"unknown", "serializing", "completed", "paused"} {
		status, book := createBook(t, base, token, "status "+v, source, "https://status.fixture.invalid/"+v)
		if status != 201 {
			t.Fatalf("seed book status=%d", status)
		}
		if v != "unknown" {
			status, raw := doJSON(t, "PATCH", base+"/books/"+book.ID.String(), token, mustJSON(t, map[string]any{"version": 1, "status": v}))
			if status != 200 {
				t.Fatalf("seed status %s HTTP=%d response=%s", v, status, raw)
			}
		}
		want[v] = book.ID
		all = append(all, book.ID)
	}
	if status, _ := createBook(t, base, peerToken, "peer status", other, "https://status.fixture.invalid/peer"); status != 201 {
		t.Fatal(status)
	}
	want["%20paused"] = want["paused"]
	state := func() string {
		return dbString(t, pool, "SELECT jsonb_agg(to_jsonb(b) ORDER BY id)::text FROM books b WHERE user_id IN ($1,$2)", u, peer)
	}
	before := state()
	for _, v := range []string{"foo", "COMPLETED", "%20paused", "unknown", "serializing", "completed", "paused", "", "[omitted]"} {
		t.Run(v, func(t *testing.T) {
			url := base + "/books"
			if v != "[omitted]" {
				url += "?status=" + v
			}
			status, raw := doJSON(t, "GET", url, token, nil)
			if status != 200 {
				code := wave15ErrorCode(t, raw)
				t.Logf("CF-0010 query=%q HTTP=%d code=%s unchanged=%t", v, status, code, before == state())
				if (v != "foo" && v != "COMPLETED") || status != 400 || code != "validation_error" || strings.Contains(string(raw), "22P02") || before != state() {
					t.Error("invalid enum must return public validation_error before SQL and preserve state")
				}
				return
			}
			page := decodeWave14[api.BookPage](t, raw)
			ids := []uuid.UUID{}
			for _, book := range page.Items {
				ids = append(ids, book.Id)
			}
			expected := all
			if id, ok := want[v]; ok {
				expected = []uuid.UUID{id}
			}
			t.Logf("CF-0010 query=%q HTTP=%d ids=%v unchanged=%t", v, status, ids, before == state())
			if v == "foo" || v == "COMPLETED" || len(ids) != len(expected) || page.Total != len(expected) || before != state() {
				t.Error("unexpected valid results or state change")
				return
			}
			for _, id := range expected {
				if !slices.Contains(ids, id) {
					t.Errorf("missing owned book %s", id)
				}
			}
		})
	}
}

func TestWave18SourcePageOffset(t *testing.T) {
	ts, pool := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	u, n, p := seedUser(t, pool)
	peer, pn, pp := seedUser(t, pool)
	token, peerToken := login(t, base, n, p), login(t, base, pn, pp)
	a := wave18CreateSource(t, base, token, "https://paging.fixture.invalid/a", "Gamma", 30, true)
	b := wave18CreateSource(t, base, token, "https://paging.fixture.invalid/b", "Alpha", 20, true)
	c := wave18CreateSource(t, base, token, "https://paging.fixture.invalid/c", "Beta", 10, true)
	d := wave18CreateSource(t, base, token, "https://paging.fixture.invalid/d", "Disabled", 100, false)
	wave18CreateSource(t, base, peerToken, "https://paging.fixture.invalid/a", "Foreign", 200, true)
	wave15LocalBook(t, base, token, "wave18-paging")
	state := func() string {
		return dbString(t, pool, "SELECT jsonb_agg(to_jsonb(s) ORDER BY id)::text FROM book_sources s WHERE user_id IN ($1,$2)", u, peer)
	}
	before := state()
	for _, tc := range []struct {
		name, query       string
		page, size, total int
		ids               []uuid.UUID
	}{
		{"default", "", 1, 20, 4, []uuid.UUID{d, a, b, c}},
		{"default-nonpositive", "&page=0&page_size=0", 1, 20, 4, []uuid.UUID{d, a, b, c}},
		{"normal", "&enabled=true&page=2&page_size=1", 2, 1, 3, []uuid.UUID{b}},
		{"sorted", "&enabled=true&sort=name_asc&page_size=2", 1, 2, 3, []uuid.UUID{b, c}},
		{"ordinary-empty", "&enabled=true&page=5&page_size=1", 5, 1, 3, nil},
		{"negative-wrap", "&enabled=true&page=92233720368547760&page_size=200", 92233720368547760, 100, 3, nil},
		{"zero-wrap", "&enabled=true&page=4611686018427387905", 4611686018427387905, 20, 3, nil},
		{"near-max", "&enabled=true&page=9223372036854775807&page_size=1", 9223372036854775807, 1, 3, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doJSON(t, "GET", base+"/sources?group=wave18"+tc.query, token, nil)
			if status != 200 {
				t.Fatalf("page HTTP=%d response=%s", status, raw)
			}
			page := decodeWave14[api.SourcePage](t, raw)
			ids := []uuid.UUID{}
			for _, source := range page.Items {
				ids = append(ids, source.Id)
			}
			unchanged := state() == before
			totalPages := -1
			if page.TotalPages != nil {
				totalPages = *page.TotalPages
			}
			t.Logf("CF-0353 query=%q page=%d size=%d total=%d total_pages=%d ids=%v unchanged=%t", tc.query, page.Page, page.PageSize, page.Total, totalPages, ids, unchanged)
			if page.Page != tc.page || page.PageSize != tc.size || page.Total != tc.total || page.TotalPages == nil ||
				*page.TotalPages != (tc.total+tc.size-1)/tc.size || !slices.Equal(ids, tc.ids) || !unchanged {
				t.Errorf("unexpected filtered page; expected exact IDs %v", tc.ids)
			}
		})
	}
}

func TestWave18ProjectionEvidence(t *testing.T) {
	ts, pool := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	u, n, p := seedUser(t, pool)
	_, pn, pp := seedUser(t, pool)
	token, peerToken := login(t, base, n, p), login(t, base, pn, pp)
	active := wave18CreateSource(t, base, token, "https://projection.fixture.invalid", "active", 0, true)
	backup := wave18CreateSource(t, base, token, "https://backup.fixture.invalid", "backup", 0, true)
	detach := wave18CreateSource(t, base, token, "https://detach.fixture.invalid", "detach", 0, true)
	makeBook := func(label string, id uuid.UUID, url string) uuid.UUID {
		t.Helper()
		status, book := createBook(t, base, token, label, id, url)
		if status != 201 {
			t.Fatalf("normal book create status=%d", status)
		}
		return book.ID
	}
	online := makeBook("Projection Online", active, "https://projection.fixture.invalid/1")
	noActive := makeBook("Projection Detached", detach, "https://detach.fixture.invalid/1")
	if status, raw := doJSON(t, "POST", base+"/books/"+online.String()+"/mappings", token, mustJSON(t, map[string]any{
		"source_id": backup, "book_url": "https://backup.fixture.invalid/1",
	})); status != 201 {
		t.Fatalf("normal mapping setup status=%d: %s", status, raw)
	}
	if status, raw := doJSON(t, "DELETE", base+"/sources/"+detach.String(), token, nil); status != 204 {
		t.Fatalf("normal source deletion status=%d: %s", status, raw)
	}
	local := wave15LocalBook(t, base, token, "wave18-projection").Book.ID
	state := func(pool *pgxpool.Pool) string {
		return dbString(t, pool, "SELECT jsonb_build_object('books',(SELECT jsonb_agg(to_jsonb(b) ORDER BY b.id) FROM books b WHERE user_id=$1),'mappings',(SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM book_source_mappings m WHERE m.book_id IN (SELECT id FROM books WHERE user_id=$1)))::text", u)
	}
	before := state(pool)
	t.Logf("CONTRACT-PG %s", before)
	get := func(label, path, auth string, want int) {
		t.Helper()
		status, raw := doJSON(t, "GET", base+path, auth, nil)
		t.Logf("CONTRACT-HTTP %s status=%d %s", label, status, raw)
		if status != want {
			t.Fatalf("%s expected %d", label, want)
		}
	}
	get("list", "/books", token, 200)
	get("peer-list", "/books", peerToken, 200)
	for _, c := range []struct {
		label string
		id    uuid.UUID
	}{{"online", online}, {"detached", noActive}, {"local", local}} {
		path := "/books/" + c.id.String()
		get(c.label+"-detail", path, token, 200)
		get(c.label+"-mappings", path+"/mappings", token, 200)
		get(c.label+"-peer-detail", path, peerToken, 404)
		get(c.label+"-peer-mappings", path+"/mappings", peerToken, 404)
	}
	if state(pool) != before {
		t.Fatal("projection inspection changed persisted books or mappings")
	}
}
