//go:build integration

package api_test

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

func wave15ErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	return decodeWave14[struct{ Error struct{ Code string } }](t, body).Error.Code
}

func wave15SourceState(t *testing.T, pool *pgxpool.Pool, user, id uuid.UUID) string {
	t.Helper()
	return dbString(t, pool, `SELECT coalesce((SELECT to_jsonb(s)::text FROM book_sources s WHERE user_id=$1 AND id=$2),'')`, user, id)
}

func TestWave15PublicSourceTypeBounds(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, peerName, peerPass := seedUser(t, pool)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	target := seedSource(t, pool, user, "https://fixture.invalid/type-edit", "{}")
	execWave14(t, pool, `UPDATE book_sources SET respond_time=34,failure_count=1,
		last_checked_at='2026-01-02T03:04:05Z',last_success_at='2026-01-02T02:04:05Z' WHERE user_id=$1 AND id=$2`, user, target)
	const healthQuery = `SELECT jsonb_build_array(respond_time,failure_count,last_checked_at,last_success_at)::text
		FROM book_sources WHERE user_id=$1 AND id=$2`
	health := dbString(t, pool, healthQuery, user, target)
	editURL := base + "/sources/" + target.String()
	version := func() int {
		t.Helper()
		return dbInt(t, pool, "SELECT version FROM book_sources WHERE user_id=$1 AND id=$2", user, target)
	}
	for _, tc := range []struct {
		name, value string
		stage       string
		createType  int
		changeType  bool
	}{
		{"type0", "0", "valid", 0, true},
		{"type1", "1", "valid", 1, true},
		{"type2", "2", "valid", 2, true},
		{"omitted", "", "valid", 0, false},
		{"null", "null", "valid", 0, false},
		{"negative", "-1", "range", 0, false},
		{"internal", "3", "range", 0, false},
		{"above-range", "4", "range", 0, false},
		{"int16-overflow", "32768", "range", 0, false},
		{"wrap0", "65536", "range", 0, false},
		{"wrap1", "65537", "range", 0, false},
		{"max-int", "9223372036854775807", "range", 0, false},
		{"min-int", "-9223372036854775808", "range", 0, false},
		{"parse-overflow", "9223372036854775808", "parse", 0, false},
		{"fraction", "1.5", "parse", 0, false},
		{"wrong-json-type", `"1"`, "parse", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suffix := ""
			if tc.value != "" {
				suffix = `,"book_source_type":` + tc.value
			}
			url := "https://fixture.invalid/created-" + tc.name
			status, raw := doJSON(t, http.MethodPost, base+"/sources", token, []byte(fmt.Sprintf(
				`{"book_source_url":%q,"book_source_name":"Wave15 source"%s}`, url, suffix)))
			createdCount := dbInt(t, pool, "SELECT count(*) FROM book_sources WHERE user_id=$1 AND book_source_url=$2", user, url)
			createdType := dbInt(t, pool, "SELECT coalesce(min(book_source_type),-1) FROM book_sources WHERE user_id=$1 AND book_source_url=$2", user, url)
			t.Logf("POST %s %q HTTP=%d rows=%d persisted_type=%d", tc.stage, tc.value, status, createdCount, createdType)
			if tc.stage == "valid" {
				if status != 201 || createdCount != 1 || createdType != tc.createType {
					t.Errorf("valid create status=%d rows=%d stored=%d", status, createdCount, createdType)
				}
			} else if status != 400 || wave15ErrorCode(t, raw) != "validation_error" || createdCount != 0 {
				t.Errorf("rejected create should return validation_error and create no row")
			}

			current := version()
			before := wave15SourceState(t, pool, user, target)
			oldType := dbInt(t, pool, "SELECT book_source_type FROM book_sources WHERE user_id=$1 AND id=$2", user, target)
			status, raw = doJSON(t, http.MethodPut, editURL, token, []byte(fmt.Sprintf(
				`{"version":%d,"book_source_name":%q%s}`, current, tc.name, suffix)))
			after := wave15SourceState(t, pool, user, target)
			editType := dbInt(t, pool, "SELECT book_source_type FROM book_sources WHERE user_id=$1 AND id=$2", user, target)
			t.Logf("PUT %s %q HTTP=%d unchanged_row=%t persisted_type=%d", tc.stage, tc.value, status, before == after, editType)
			if tc.stage == "valid" {
				wantType := oldType
				if tc.changeType {
					wantType = tc.createType
				}
				if status != 200 || editType != wantType || version() != current+1 ||
					dbString(t, pool, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND id=$2", user, target) != tc.name ||
					dbString(t, pool, healthQuery, user, target) != health {
					t.Errorf("valid edit failed to preserve configuration/telemetry contract")
				}
			} else if status != 400 || wave15ErrorCode(t, raw) != "validation_error" || before != after {
				t.Errorf("rejected edit should return validation_error and preserve the full row")
			}
		})
	}
	current := version()
	before := wave15SourceState(t, pool, user, target)
	for _, control := range []struct {
		token              string
		ver, input, status int
	}{
		{token, current - 1, 2, 409},
		{token, current - 1, 65536, 409},
		{peerToken, current, 2, 404},
		{peerToken, current, 65536, 404},
	} {
		status, _ := doJSON(t, http.MethodPut, editURL, control.token, mustJSON(t, map[string]any{
			"version": control.ver, "book_source_type": control.input,
		}))
		if status != control.status || wave15SourceState(t, pool, user, target) != before {
			t.Errorf("existing version or ownership guard changed: input=%d status=%d want=%d", control.input, status, control.status)
		}
	}
	if n := dbInt(t, pool, "SELECT count(*) FROM book_sources WHERE user_id=$1", peer); n != 0 {
		t.Fatal("foreign target operation created a source for its caller")
	}
}

func wave15LocalBook(t *testing.T, base, token, key string) importedBook {
	t.Helper()
	status, raw := importBook(t, base, token, key+".txt", nil, nil, buildTXT([]string{"wave15 first text", "wave15 second text"}))
	if status != 201 {
		t.Fatalf("synthetic local book import status=%d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	if book.Book.ID == uuid.Nil || book.Book.BookType != "local" {
		t.Fatal("expected an imported local book with an identity")
	}
	return book
}

func TestWave15ExportOnlineSourcesOnly(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, peerName, peerPass := seedUser(t, pool)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	book := wave15LocalBook(t, base, token, "export-owner")
	peerBook := wave15LocalBook(t, base, peerToken, "export-peer")
	internal, peerInternal := localSourceIDOf(t, pool, user), localSourceIDOf(t, pool, peer)
	peerOnline := seedSource(t, pool, peer, "https://fixture.invalid/peer-online", "{}")
	type exported struct {
		URL     string            `json:"bookSourceUrl"`
		Name    string            `json:"bookSourceName"`
		Type    int               `json:"bookSourceType"`
		Enabled bool              `json:"enabled"`
		Header  map[string]string `json:"header"`
		Future  string            `json:"fixtureExtra"`
		Weight  int               `json:"weight"`
	}
	online := make([]uuid.UUID, 3)
	expected := make(map[string]int)
	for i := range online {
		url := fmt.Sprintf("https://fixture.invalid/export%d", i)
		online[i] = seedSource(t, pool, user, url, `{"fixtureExtra":"retained"}`)
		execWave14(t, pool, `UPDATE book_sources SET book_source_type=$1,enabled=$2,weight=7,
			header='{"X-Fixture":"synthetic"}' WHERE user_id=$3 AND id=$4`, i, i != 1, user, online[i])
		expected[url] = i
	}
	state := func() string {
		t.Helper()
		return dbString(t, pool, `SELECT jsonb_build_array(
			(SELECT jsonb_agg(to_jsonb(s) ORDER BY id) FROM book_sources s WHERE user_id IN ($1,$2)),
			(SELECT jsonb_agg(to_jsonb(b) ORDER BY id) FROM books b WHERE id IN ($3,$4)))::text`, user, peer, book.Book.ID, peerBook.Book.ID)
	}
	before := state()
	for _, tc := range []struct {
		name string
		ids  []uuid.UUID
		want map[string]int
	}{
		{"all", nil, expected},
		{"selected-online", []uuid.UUID{online[1]}, map[string]int{"https://fixture.invalid/export1": 1}},
		{"selected-local", []uuid.UUID{internal}, map[string]int{}},
		{"mixed", []uuid.UUID{online[0], internal, online[2], peerOnline, peerInternal}, map[string]int{"https://fixture.invalid/export0": 0, "https://fixture.invalid/export2": 2}},
		{"foreign-and-missing", []uuid.UUID{peerOnline, peerInternal, uuid.New()}, map[string]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := base + "/sources/export"
			if len(tc.ids) > 0 {
				ids := make([]string, len(tc.ids))
				for i, id := range tc.ids {
					ids[i] = id.String()
				}
				endpoint += "?ids=" + strings.Join(ids, ",")
			}
			status, raw := doJSON(t, http.MethodGet, endpoint, token, nil)
			if status != 200 {
				t.Fatalf("export status=%d", status)
			}
			data := decodeWave14[[]exported](t, raw)
			got := make(map[string]int)
			internalCount := 0
			for _, item := range data {
				if item.Type == 3 || strings.HasPrefix(item.URL, "local:") {
					internalCount++
					continue
				}
				if _, exists := got[item.URL]; exists {
					t.Error("duplicate exported source")
				}
				got[item.URL] = item.Type
				if item.Name != "src_"+item.URL || item.Enabled != (item.Type != 1) ||
					item.Header["X-Fixture"] != "synthetic" || item.Future != "retained" || item.Weight != 7 {
					t.Error("normal Legado serialized fields changed")
				}
			}
			t.Logf("Legado fixture=%s HTTP=%d export_items=%d internal_items=%d expected=%v actual_online=%v", tc.name, status, len(data), internalCount, tc.want, got)
			if data == nil || len(data) != len(tc.want) || internalCount != 0 || !maps.Equal(got, tc.want) {
				t.Error("export object set did not match the tenant's selected online sources")
			}
			if state() != before {
				t.Error("export changed a source or local book row")
			}
		})
	}
	status, raw := doJSON(t, http.MethodGet, base+"/sources/export?ids=", token, nil)
	// The generated UUID query binder rejects an empty UUID token. The
	// empty-result cases above are valid UUID lists with no eligible sources.
	if status != 400 {
		t.Errorf("explicit empty query should retain generated UUID parse error, status=%d bytes=%d", status, len(raw))
	}
}

func TestWave15VirtualSourceWriteProtection(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, peerName, peerPass := seedUser(t, pool)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	book := wave15LocalBook(t, base, token, "virtual-owner")
	local := localSourceIDOf(t, pool, user)
	localService := service.NewLocalSourceService(pool)
	peerLocal, err := localService.EnsureLocalSource(t.Context(), peer)
	if err != nil || peerLocal.ID == uuid.Nil || peerLocal.BookSourceType != 3 || !peerLocal.Enabled {
		t.Fatalf("peer EnsureLocalSource failed: %v", err)
	}
	again, err := localService.EnsureLocalSource(t.Context(), user)
	if err != nil || again.ID != local || again.BookSourceType != 3 || !again.Enabled || again.BookSourceURL != "local://"+user.String() {
		t.Fatalf("owner EnsureLocalSource did not reuse the local import identity: %v", err)
	}
	execWave14(t, pool, `INSERT INTO reading_progress(user_id,book_id,chapter_index,char_offset,version)
		VALUES ($1,$2,0,3,4)`, user, book.Book.ID)
	online := seedSource(t, pool, user, "https://fixture.invalid/online", "{}")
	scope := base + "/sources/"
	ownEndpoint := scope + local.String()
	oldOwner, oldPeer := wave15SourceState(t, pool, user, local), wave15SourceState(t, pool, peer, peerLocal.ID)
	bookState := func() string {
		t.Helper()
		return dbString(t, pool, `SELECT jsonb_build_array(
			(SELECT to_jsonb(b) FROM books b WHERE id=$2 AND user_id=$1),
			(SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM chapters c WHERE book_id=$2),
			(SELECT to_jsonb(r) FROM reading_progress r WHERE user_id=$1 AND book_id=$2),
			(SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM book_source_mappings m WHERE book_id=$2))::text`, user, book.Book.ID)
	}
	beforeBook := bookState()
	checkLocalRead := func() {
		t.Helper()
		code, raw := doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
		if code != 200 {
			t.Errorf("local read status=%d", code)
			return
		}
		body := decodeWave14[struct {
			Source  uuid.UUID `json:"source_id"`
			Content string
		}](t, raw)
		if body.Source != local || !strings.Contains(body.Content, "wave15 first text") {
			t.Error("local read did not use its original virtual source and synthetic content")
		}
	}
	checkLocalRead()
	status, raw := doJSON(t, http.MethodGet, base+"/sources", token, nil)
	page := decodeWave14[api.SourcePage](t, raw)
	if status != 200 || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Id != online {
		t.Fatal("online list previously excluded the virtual source")
	}
	if code, data := doJSON(t, http.MethodGet, ownEndpoint, token, nil); code != 200 || decodeWave14[api.Source](t, data).Id != local {
		t.Fatal("owned virtual source detail remains readable")
	}
	if code, _ := doJSON(t, http.MethodGet, ownEndpoint, peerToken, nil); code != 404 {
		t.Errorf("foreign virtual source GET=%d", code)
	}
	localVersion := dbInt(t, pool, "SELECT version FROM book_sources WHERE user_id=$1 AND id=$2", user, local)
	payload := mustJSON(t, map[string]any{"version": localVersion, "enabled": false, "book_source_name": "attempted rewrite"})
	for _, action := range []struct {
		name, method, endpoint, actor string
		data                          []byte
	}{
		{"foreign-update", http.MethodPut, ownEndpoint, peerToken, payload},
		{"foreign-delete", http.MethodDelete, ownEndpoint, peerToken, nil},
		{"attached-delete", http.MethodDelete, ownEndpoint, token, nil},
		{"own-update", http.MethodPut, ownEndpoint, token, payload},
		{"repeat-own-update", http.MethodPut, ownEndpoint, token, payload},
		{"unreferenced-delete", http.MethodDelete, scope + peerLocal.ID.String(), peerToken, nil},
		{"repeat-unreferenced-delete", http.MethodDelete, scope + peerLocal.ID.String(), peerToken, nil},
	} {
		code, data := doJSON(t, action.method, action.endpoint, action.actor, action.data)
		t.Logf("%s HTTP=%d owner_row_preserved=%t peer_row_preserved=%t", action.name, code, wave15SourceState(t, pool, user, local) == oldOwner,
			wave15SourceState(t, pool, peer, peerLocal.ID) == oldPeer)
		if code != 404 || wave15ErrorCode(t, data) != "not_found" {
			t.Errorf("%s should report no eligible write target", action.name)
		}
	}
	if wave15SourceState(t, pool, user, local) != oldOwner || wave15SourceState(t, pool, peer, peerLocal.ID) != oldPeer || bookState() != beforeBook {
		t.Error("rejected public write changed a source, book, mapping, chapter or progress")
	}
	checkLocalRead()
	if n := dbInt(t, pool, "SELECT count(*) FROM book_sources WHERE user_id=$1 AND book_source_type=3", user); n != 1 {
		t.Errorf("owner virtual source count=%d", n)
	}
	if code, _ := doJSON(t, http.MethodPost, base+"/sources", token, mustJSON(t, map[string]any{
		"book_source_url": "local://" + user.String(), "book_source_name": "reserved URL",
	})); code != 400 {
		t.Errorf("reserved local URL POST=%d", code)
	}
	version := dbInt(t, pool, "SELECT version FROM book_sources WHERE user_id=$1 AND id=$2", user, online)
	oldOnline := wave15SourceState(t, pool, user, online)
	if code, _ := doJSON(t, http.MethodPut, scope+online.String(), token, mustJSON(t, map[string]any{
		"version": version, "book_source_url": "local://" + user.String(),
	})); code != 400 || wave15SourceState(t, pool, user, online) != oldOnline {
		t.Errorf("reserved local URL PUT=%d or modified online source", code)
	}
}
