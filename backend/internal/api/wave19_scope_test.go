//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func wave19Pair(t *testing.T, base, user, password string) api.TokensResponse {
	t.Helper()
	status, body := doJSON(t, "POST", base+"/auth/login", "", mustJSON(t, map[string]string{"username": user, "password": password}))
	var pair api.TokensResponse
	if status != 200 || json.Unmarshal(body, &pair) != nil || pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatalf("fixture login failed HTTP=%d", status)
	}
	return pair
}

func TestWave19DisabledRefreshRevokes(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	uid, name, pass := seedUser(t, pool)
	peer, pn, pp := seedUser(t, pool)
	pair := wave19Pair(t, base, name, pass)
	sibling := wave19Pair(t, base, name, pass)
	peerPair := wave19Pair(t, base, pn, pp)
	if status, _ := doJSON(t, "GET", base+"/auth/me", pair.AccessToken, nil); status != 200 {
		t.Fatal("enabled control unavailable")
	}
	row := func(id uuid.UUID) string {
		return dbString(t, pool, "SELECT coalesce(jsonb_agg(jsonb_build_array(id, revoked_at, expires_at) ORDER BY created_at, id)::text,'[]') FROM auth_sessions WHERE user_id=$1", id)
	}
	peerBefore := row(peer)
	before := row(uid)
	version := dbInt(t, pool, "SELECT token_version FROM users WHERE id=$1", uid)
	execWave14(t, pool, "UPDATE users SET is_disabled=true WHERE id=$1", uid)
	status, raw := doJSON(t, "POST", base+"/auth/refresh", "", mustJSON(t, map[string]string{"refresh_token": pair.RefreshToken}))
	after := row(uid)
	t.Logf("CF-0004 disabled refresh status=%d class=%s before=%s after=%s peer_unchanged=%t", status, wave15ErrorCode(t, raw), before, after, peerBefore == row(peer))
	if status != 401 || wave15ErrorCode(t, raw) != "unauthorized" || strings.Contains(string(raw), "access_token") {
		t.Error("disabled refresh must reject without issuing a token")
	}
	if before == after || dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NOT NULL", uid) != 1 || dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1", uid) != 2 {
		t.Error("only the attempted session must be durably revoked, with no replacement")
	}
	if row(peer) != peerBefore || dbInt(t, pool, "SELECT token_version FROM users WHERE id=$1", uid) != version {
		t.Error("unexpected peer or version change")
	}
	execWave14(t, pool, "UPDATE users SET is_disabled=false WHERE id=$1", uid)
	if row(uid) != after {
		t.Error("re-enable must preserve the recorded session state")
	}
	for _, token := range []string{sibling.AccessToken, peerPair.AccessToken} {
		if status, _ := doJSON(t, "GET", base+"/auth/me", token, nil); status != 200 {
			t.Error("enabled access control failed")
		}
	}
}

func TestWave19DisabledAccessProtection(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	uid, n, p := seedUser(t, pool)
	pair := wave19Pair(t, base, n, p)
	if status, _ := doJSON(t, "GET", base+"/auth/me", pair.AccessToken, nil); status != 200 {
		t.Fatal("expected enabled control")
	}
	execWave14(t, pool, "UPDATE users SET is_disabled=true WHERE id=$1", uid)
	before := dbString(t, pool, "SELECT jsonb_build_array(token_version,is_disabled,last_login_at)::text FROM users WHERE id=$1", uid)
	status, raw := doJSON(t, "GET", base+"/auth/me", pair.AccessToken, nil)
	after := dbString(t, pool, "SELECT jsonb_build_array(token_version,is_disabled,last_login_at)::text FROM users WHERE id=$1", uid)
	t.Logf("CF-0004 disabled access status=%d unchanged=%t", status, before == after)
	if status != 401 || wave15ErrorCode(t, raw) != "unauthorized" || before != after {
		t.Fatal("disabled profile access must reject without updating identity")
	}
}

func TestWave19BearerScheme(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	uid, n, p := seedUser(t, pool)
	token := login(t, base, n, p)
	query := "SELECT jsonb_agg(jsonb_build_array(id,revoked_at,expires_at) ORDER BY id)::text FROM auth_sessions WHERE user_id=$1"
	before := dbString(t, pool, query, uid)
	for _, tc := range []struct {
		label, header string
		status        int
	}{
		{"canonical", "Bearer " + token, 200}, {"lower", "bearer " + token, 200}, {"upper", "BEARER " + token, 200},
		{"multiple-spaces", "bEaReR   " + token, 200}, {"missing", "", 401}, {"wrong-scheme", "Basic " + token, 401},
		{"tab-separator", "Bearer\t" + token, 401}, {"missing-token", "Bearer ", 401}, {"extra-part", "Bearer " + token + " trailing", 401},
		{"invalid-token", "Bearer invalid", 401},
	} {
		t.Run(tc.label, func(t *testing.T) {
			status, raw := doJSONH(t, "GET", base+"/auth/me", "", nil, map[string]string{"Authorization": tc.header})
			unchanged := before == dbString(t, pool, query, uid)
			t.Logf("CF-0006 %s HTTP=%d unchanged=%t", tc.label, status, unchanged)
			if status != tc.status || !unchanged {
				t.Errorf("want HTTP=%d with unchanged session", tc.status)
				return
			}
			if status == 200 {
				if decodeWave14[api.User](t, raw).Id != uid {
					t.Error("wrong authenticated account")
				}
			} else if wave15ErrorCode(t, raw) != "unauthorized" {
				t.Error("expected public unauthorized")
			}
		})
	}
}

func TestWave19SourceQueryDocumentation(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	uid, n, p := seedUser(t, pool)
	peer, pn, pp := seedUser(t, pool)
	token, other := login(t, base, n, p), login(t, base, pn, pp)
	a := wave18CreateSource(t, base, token, "https://q.fixture.invalid/a", "Wave19-rate%", 30, true)
	b := wave18CreateSource(t, base, token, "https://q.fixture.invalid/b", "Wave19-rateX", 20, true)
	c := wave18CreateSource(t, base, token, "http://q.fixture.invalid/c", "Wave19-rate_", 10, true)
	d := wave18CreateSource(t, base, token, "https://other.fixture.invalid/d", "Wave19-path\\Leaf", 0, true)
	foreign := wave18CreateSource(t, base, other, "https://q.fixture.invalid/a", "Wave19-rate%", 90, true)
	query := "SELECT jsonb_agg(to_jsonb(s) ORDER BY id)::text FROM book_sources s WHERE user_id IN ($1,$2)"
	before := dbString(t, pool, query, uid, peer)
	for _, v := range []struct {
		label, q string
		want     []uuid.UUID
	}{
		{"plain", "wave19-rate", []uuid.UUID{a, b, c}}, {"percent", "%", []uuid.UUID{a, b, c, d}},
		{"underscore", "Wave19-rate_", []uuid.UUID{a, b, c}}, {"escaped-percent", "Wave19-rate\\%", []uuid.UUID{a}},
		{"one-backslash", "\\", []uuid.UUID{a}}, {"two-backslashes", "Wave19-path\\\\Leaf", []uuid.UUID{d}},
		{"https-prefix", "https://q.fixture.invalid/", []uuid.UUID{a, b}}, {"http-prefix", "http://q.fixture.invalid/", []uuid.UUID{c}},
		{"non-url-fragment", "q.fixture.invalid", nil},
	} {
		t.Run(v.label, func(t *testing.T) {
			status, raw := doJSON(t, "GET", base+"/sources?q="+url.QueryEscape(v.q), token, nil)
			if status != 200 {
				t.Errorf("CF-0027 q=%q status=%d code=%s", v.q, status, wave15ErrorCode(t, raw))
				return
			}
			p := decodeWave14[api.SourcePage](t, raw)
			ids := []uuid.UUID{}
			for _, s := range p.Items {
				ids = append(ids, s.Id)
			}
			t.Logf("CF-0027 q=%q status=%d ids=%v total=%d want=%v", v.q, status, ids, p.Total, v.want)
			if !slices.Equal(ids, v.want) || p.Total != len(v.want) {
				t.Error("source predicate differs")
			}
		})
	}
	status, raw := doJSON(t, "GET", base+"/sources?q=%25", other, nil)
	got := decodeWave14[api.SourcePage](t, raw)
	if status != 200 || len(got.Items) != 1 || got.Items[0].Id != foreign || before != dbString(t, pool, query, uid, peer) {
		t.Fatal("query crossed tenant or changed source state")
	}
	t.Logf("CF-0027 peer HTTP=%d ids=[%s] full_rows_unchanged=true", status, foreign)
}

func TestWave19ImportAliasDocumentation(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	const fixture = "https://alias.fixture.invalid/source"
	ids := []uuid.UUID{}
	for _, format := range []string{"legado_json", "yreader_export"} {
		t.Run(format, func(t *testing.T) {
			uid, n, p := seedUser(t, pool)
			token := login(t, base, n, p)
			body := func(format, data string) []byte {
				return mustJSON(t, map[string]string{"format": format, "data": data})
			}
			data := fmt.Sprintf("[{\"bookSourceUrl\":%q,\"bookSourceName\":\"Alias fixture\",\"enabled\":true}]", fixture)
			req := func(fmt, data string) (int, []byte) {
				return doJSON(t, "POST", base+"/sources/import", token, body(fmt, data))
			}
			status, raw := req(format, data)
			if status != 200 {
				t.Fatalf("CF-0388 format=%s status=%d", format, status)
			}
			report := decodeWave14[api.ImportResult](t, raw)
			var id uuid.UUID
			if err := pool.QueryRow(t.Context(), "SELECT id FROM book_sources WHERE user_id=$1 AND book_source_url=$2 AND book_source_name='Alias fixture' AND enabled", uid, fixture).Scan(&id); err != nil {
				t.Fatal("expected exact imported row")
			}
			if report.Imported != 1 || report.Skipped != 0 || report.Updated != 0 || len(report.Failed) != 0 || slices.Contains(ids, id) {
				t.Fatal("import statistics or new tenant identity differ")
			}
			ids = append(ids, id)
			t.Logf("CF-0388 format=%s HTTP=%d id=%s response=%s", format, status, id, raw)
			before := wave15SourceState(t, pool, uid, id)
			status, raw = req(format, data)
			rep := decodeWave14[api.ImportResult](t, raw)
			if status != 200 || rep.Imported != 0 || rep.Skipped != 1 || rep.DuplicateCount == nil || *rep.DuplicateCount != 1 || wave15SourceState(t, pool, uid, id) != before {
				t.Error("duplicate skip contract changed")
			}
			t.Logf("CF-0388 duplicate format=%s status=%d response=%s", format, status, raw)
			for _, bad := range []struct{ format, data string }{{"unknown_format", data}, {format, "{not-json"}} {
				status, raw = req(bad.format, bad.data)
				code := wave15ErrorCode(t, raw)
				t.Logf("CF-0388 rejected format=%s HTTP=%d code=%s", bad.format, status, code)
				if status != 400 || code != "validation_error" || strings.Contains(string(raw), "SQLSTATE") || wave15SourceState(t, pool, uid, id) != before || sourceCount(t, pool, uid) != 1 {
					t.Error("rejected import changed state or classification")
				}
			}
			st, list := doJSON(t, "GET", base+"/sources", token, nil)
			mine := decodeWave14[api.SourcePage](t, list)
			if st != 200 || mine.Total != 1 || len(mine.Items) != 1 || mine.Items[0].Id != id {
				t.Error("tenant must see only its normal alias import")
			}
		})
	}
}

func TestWave19ProjectionEvidence(t *testing.T) {
	const source = "https://projection19.fixture.invalid"
	const bookURL = source + "/book"
	const overrideURL = source + "/override"
	const cover = source + "/cover.jpg"
	mock := newTOCMock(map[string]string{
		bookURL:     tocPage(false, []string{"/c/0", "/c/1"}, ""),
		overrideURL: "<div id='content'>Projection fixture</div>",
	})
	server, pool := newTestServer(t, mock)
	base := server.URL + "/api/v1"
	uid, n, p := seedUser(t, pool)
	token := login(t, base, n, p)
	write := func(method, path string, body map[string]any, want int) []byte {
		t.Helper()
		status, raw := doJSON(t, method, base+path, token, mustJSON(t, body))
		if status != want {
			t.Fatalf("normal fixture %s %s HTTP=%d response=%s", method, path, status, raw)
		}
		return raw
	}
	raw := write("POST", "/sources", map[string]any{"book_source_url": source, "book_source_name": "Projection source", "rules": json.RawMessage(contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", ""))}, 201)
	sid := decodeWave14[api.Source](t, raw).Id
	var book uuid.UUID
	seedBookWithTOC(t, base, token, &book, sid, bookURL, "Projection 19")
	path := "/books/" + book.String()
	version := dbInt(t, pool, "SELECT version FROM books WHERE id=$1 AND user_id=$2", book, uid)
	write("PATCH", path, map[string]any{"version": version, "custom_cover_url": cover}, 200)
	write("POST", path+"/mappings", map[string]any{"source_id": sid, "book_url": source + "/alternate"}, 201)
	write("POST", path+"/chapters/1/override", map[string]any{"source_id": sid, "chapter_url": overrideURL}, 200)
	status, raw := doJSONH(t, "PUT", base+path+"/progress", token, mustJSON(t, map[string]any{"chapter_index": 1, "char_offset": 12, "chapter_ratio": 0.5}), map[string]string{"If-Match": "\"1\""})
	if status != 200 {
		t.Fatalf("normal progress status=%d response=%s", status, raw)
	}
	state := func() string {
		return dbString(t, pool, "SELECT jsonb_build_object('book',(SELECT to_jsonb(b) FROM books b WHERE id=$1 AND user_id=$2),'mappings',(SELECT jsonb_agg(to_jsonb(m) ORDER BY id) FROM book_source_mappings m WHERE book_id=$1),'progress',(SELECT to_jsonb(p) FROM reading_progress p WHERE book_id=$1 AND user_id=$2),'overrides',(SELECT jsonb_agg(to_jsonb(o) ORDER BY id) FROM chapter_source_overrides o WHERE book_id=$1 AND user_id=$2))::text", book, uid)
	}
	before := state()
	t.Logf("PROJECTION19-PG %s", before)
	for _, get := range []string{"/books", path, path + "/mappings", path + "/progress"} {
		status, raw = doJSON(t, "GET", base+get, token, nil)
		t.Logf("PROJECTION19-HTTP %s status=%d %s", get, status, raw)
		if status != 200 {
			t.Error("projection read failed")
		}
	}
	if state() != before {
		t.Error("projection reads changed persistence")
	}
}

func TestWave19AuthCompatibility(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	pair := wave19Pair(t, base, name, password)
	state := func() string {
		return dbString(t, pool, "SELECT jsonb_agg(jsonb_build_array(id, revoked_at, expires_at) ORDER BY id)::text FROM auth_sessions WHERE user_id=$1", uid)
	}
	before := state()
	status, _ := doJSON(t, "POST", base+"/auth/logout", pair.AccessToken, nil)
	t.Logf("CF-0392 authorized empty logout HTTP=%d sessions_unchanged=%t", status, state() == before)
	if status != 204 || state() != before {
		t.Fatal("existing empty logout contract changed")
	}
	status, raw := doJSON(t, "POST", base+"/auth/refresh", "", mustJSON(t, map[string]string{"refresh_token": pair.RefreshToken}))
	var next api.TokensResponse
	if status != 200 || json.Unmarshal(raw, &next) != nil || next.User.Id != uid || next.AccessToken == "" || next.RefreshToken == "" {
		t.Fatalf("normal rotation HTTP=%d", status)
	}
	if dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NULL", uid) != 1 ||
		dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NOT NULL", uid) != 1 {
		t.Fatal("normal rotation must retain the revoked row and issue one live replacement")
	}
	status, _ = doJSON(t, "POST", base+"/auth/logout", next.AccessToken, mustJSON(t, map[string]string{"refresh_token": next.RefreshToken}))
	if status != 204 || dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NULL", uid) != 0 {
		t.Fatal("normal logout must revoke the current refresh session")
	}
	execWave14(t, pool, "UPDATE users SET token_version=token_version+1 WHERE id=$1", uid)
	status, raw = doJSON(t, "GET", base+"/auth/me", next.AccessToken, nil)
	t.Logf("Auth compatibility normal rotation and logout recorded; stale version HTTP=%d", status)
	if status != 401 || wave15ErrorCode(t, raw) != "unauthorized" {
		t.Fatal("obsolete token version must fail existing authorization")
	}
}
