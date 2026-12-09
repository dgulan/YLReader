//go:build integration

package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func TestWave17SourceWeight(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, peerName, peerPass := seedUser(t, pool)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	target := seedSource(t, pool, user, "https://fixture.invalid/weight-target", "{}")
	edit := base + "/sources/" + target.String()
	state := func() string { return wave15SourceState(t, pool, user, target) }
	peerID := seedSource(t, pool, peer, "https://fixture.invalid/weight-peer", "{}")
	peerBefore := wave15SourceState(t, pool, peer, peerID)

	for _, tc := range []struct {
		name  string
		value int64
		valid bool
	}{
		{"min", -2147483648, true}, {"max", 2147483647, true},
		{"below-min", -2147483649, false}, {"above-max", 2147483648, false},
		{"wrap-zero", 4294967296, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputURL := "https://fixture.invalid/weight-" + tc.name
			status, raw := doJSON(t, http.MethodPost, base+"/sources", token, mustJSON(t, map[string]any{
				"book_source_url": inputURL, "book_source_name": "weight", "weight": tc.value,
			}))
			created := dbString(t, pool, "SELECT coalesce((SELECT jsonb_build_array(id, weight, version)::text FROM book_sources WHERE user_id=$1 AND book_source_url=$2),'')", user, inputURL)
			t.Logf("POST weight=%d HTTP=%d row[id,weight,version]=%s", tc.value, status, created)
			if tc.valid {
				got := decodeWave14[api.Source](t, raw)
				want := fmt.Sprintf("[%q, %d, 1]", got.Id, tc.value)
				if status != 201 || int64(got.Weight) != tc.value || created != want {
					t.Errorf("valid create must preserve weight and return the persisted projection, want %s", want)
				}
			} else if status != 400 || wave15ErrorCode(t, raw) != "validation_error" || created != "" {
				t.Error("out-of-range create must return validation_error and leave the URL absent")
			}

			before := state()
			version := dbInt(t, pool, "SELECT version FROM book_sources WHERE id=$1", target)
			status, raw = doJSON(t, http.MethodPut, edit, token, mustJSON(t, map[string]any{
				"version": version, "weight": tc.value,
			}))
			stored := dbString(t, pool, "SELECT jsonb_build_array(id,weight,version)::text FROM book_sources WHERE id=$1", target)
			t.Logf("PUT weight=%d input_version=%d HTTP=%d unchanged=%t row[id,weight,version]=%s", tc.value, version, status, before == state(), stored)
			if tc.valid {
				got := decodeWave14[api.Source](t, raw)
				if status != 200 || got.Id != target || int64(got.Weight) != tc.value || stored != fmt.Sprintf("[%q, %d, %d]", target, tc.value, version+1) {
					t.Error("valid edit must preserve weight and increment version once")
				}
			} else if status != 400 || wave15ErrorCode(t, raw) != "validation_error" || before != state() {
				t.Error("out-of-range edit must return validation_error and preserve the complete row")
			}
		})
	}
	version := dbInt(t, pool, "SELECT version FROM book_sources WHERE id=$1", target)
	before := state()
	for _, c := range []struct {
		token         string
		version, want int
	}{{token, version - 1, 409}, {peerToken, version, 404}} {
		status, raw := doJSON(t, http.MethodPut, edit, c.token, mustJSON(t, map[string]any{"version": c.version, "weight": int64(2147483648)}))
		t.Logf("PUT protection input_version=%d HTTP=%d code=%s unchanged=%t", c.version, status, wave15ErrorCode(t, raw), before == state())
		if status != c.want || before != state() || peerBefore != wave15SourceState(t, pool, peer, peerID) {
			t.Error("version or tenant protection changed")
		}
	}
}

func TestWave17ReplaceRuleFields(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	rules := base + "/replace-rules"
	body := func(name, group string) []byte {
		return mustJSON(t, map[string]any{"name": name, "group_name": group, "pattern": "fixture", "replacement": "kept", "scope": "title"})
	}
	rows := func() string {
		return dbString(t, pool, "SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY id)::text,'[]') FROM replace_rules r WHERE user_id=$1", user)
	}
	status, raw := doJSON(t, http.MethodPost, rules, token, body("original", "retained"))
	if status != 201 {
		t.Fatalf("seed through create HTTP=%d", status)
	}
	id := decodeWave14[api.ReplaceRule](t, raw).Id
	edit := rules + "/" + id.String()
	for _, tc := range []struct {
		label, name, group, wantName, wantGroup string
		valid                                   bool
	}{
		{"unicode-limits", strings.Repeat("书", 128), strings.Repeat("组", 64), strings.Repeat("书", 128), strings.Repeat("组", 64), true},
		{"trim", "　标题 ", " 　分组　", "标题", "分组", true},
		{"blank-group", "保留组", "　 ", "保留组", "", true},
		{"blank-name", "　 ", "组", "", "", false},
		{"name-129", strings.Repeat("书", 129), "组", "", "", false},
		{"group-65", "标题", strings.Repeat("组", 65), "", "", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			priorGroup := dbString(t, pool, "SELECT group_name FROM replace_rules WHERE id=$1 AND user_id=$2", id, user)
			for _, op := range []struct {
				method, url string
				want        int
			}{{http.MethodPost, rules, 201}, {http.MethodPut, edit, 200}} {
				before := rows()
				status, raw := doJSON(t, op.method, op.url, token, body(tc.name, tc.group))
				after := rows()
				t.Logf("%s %s name_runes=%d group_runes=%d HTTP=%d unchanged=%t", op.method, tc.label, len([]rune(tc.name)), len([]rune(tc.group)), status, before == after)
				if !tc.valid {
					if status != 400 || wave15ErrorCode(t, raw) != "validation_error" || before != after {
						t.Error("invalid name/group must return validation_error and preserve the complete tenant set")
					}
					continue
				}
				if status != op.want {
					t.Errorf("valid name/group: want %d", op.want)
					continue
				}
				got := decodeWave14[api.ReplaceRule](t, raw)
				wantGroup := tc.wantGroup
				if wantGroup == "" {
					wantGroup = "默认"
					if op.method == http.MethodPut {
						wantGroup = priorGroup
					}
				}
				stored := dbString(t, pool, "SELECT jsonb_build_array(name,group_name,pattern,replacement,scope)::text FROM replace_rules WHERE user_id=$1 AND id=$2", user, got.Id)
				want := fmt.Sprintf("[%q, %q, \"fixture\", \"kept\", \"title\"]", tc.wantName, wantGroup)
				t.Logf("returned id=%s stored[name,group,pattern,replacement,scope]=%s", got.Id, stored)
				if stored != want || got.Name != tc.wantName || got.GroupName == nil || *got.GroupName != wantGroup {
					t.Errorf("normalized response and persisted values must match %s", want)
				}
			}
		})
	}
}

func TestWave17OverrideOnlineCandidates(t *testing.T) {
	const (
		activeURL      = "https://active.fixture.invalid/book"
		targetURL      = "https://match.fixture.invalid/chapter"
		onlyVirtualURL = "https://only-virtual.fixture.invalid/chapter"
		preview        = "合成预览正文"
	)
	mock := newTOCMock(map[string]string{
		activeURL:      tocPage(false, []string{"/c/0", "/c/1"}, ""),
		targetURL:      "<div id=\"content\"><p>" + preview + "</p></div>",
		onlyVirtualURL: "<div id=\"content\"><p>" + preview + "</p></div>",
	})
	server, pool := newTestServer(t, mock)
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, peerName, peerPass := seedUser(t, pool)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", "")
	active := seedSource(t, pool, user, "https://active.fixture.invalid", rules)
	normal := seedSource(t, pool, user, "https://match.fixture.invalid", rules)
	internal := seedSource(t, pool, user, "local://match.fixture.invalid", rules)
	onlyInternal := seedSource(t, pool, user, "local://only-virtual.fixture.invalid", rules)
	disabled := seedSource(t, pool, user, "https://match.fixture.invalid/disabled", rules)
	foreign := seedSource(t, pool, peer, "https://match.fixture.invalid", rules)
	execWave14(t, pool, "UPDATE book_sources SET book_source_type=3, weight=200 WHERE id IN ($1,$2)", internal, onlyInternal)
	execWave14(t, pool, "UPDATE book_sources SET enabled=false, weight=300 WHERE id=$1", disabled)
	var book uuid.UUID
	seedBookWithTOC(t, base, token, &book, active, activeURL, "Wave17 override")
	path := base + "/books/" + book.String() + "/chapters/1/override"
	snapshot := func() string {
		return dbString(t, pool, "SELECT coalesce(jsonb_agg(to_jsonb(o) ORDER BY chapter_index)::text,'[]') FROM chapter_source_overrides o WHERE user_id=$1 AND book_id=$2", user, book)
	}
	for _, tc := range []struct {
		name, identity, url string
		source, want        uuid.UUID
		status              int
	}{
		{"auto-normal", token, targetURL, uuid.Nil, normal, 200},
		{"explicit-virtual", token, targetURL, internal, uuid.Nil, 400},
		{"auto-only-virtual", token, onlyVirtualURL, uuid.Nil, uuid.Nil, 422},
		{"explicit-normal", token, targetURL, normal, normal, 200},
		{"explicit-disabled", token, targetURL, disabled, uuid.Nil, 400},
		{"foreign-source", token, targetURL, foreign, uuid.Nil, 400},
		{"foreign-book", peerToken, targetURL, foreign, uuid.Nil, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := map[string]any{"chapter_url": tc.url}
			if tc.source != uuid.Nil {
				in["source_id"] = tc.source
			}
			before, hits := snapshot(), mock.Count()
			status, raw := doJSON(t, http.MethodPost, path, tc.identity, mustJSON(t, in))
			after := snapshot()
			t.Logf("case=%s candidate=%s wanted_source=%s HTTP=%d fetch_delta=%d before=%s after=%s", tc.name, tc.source, tc.want, status, mock.Count()-hits, before, after)
			if tc.want == uuid.Nil {
				if status != tc.status || after != before || mock.Count() != hits {
					t.Error("rejected candidate must not fetch or change override state")
				}
				return
			}
			got := decodeWave14[api.ChapterOverride](t, raw)
			stored := dbString(t, pool, "SELECT jsonb_build_array(user_id,book_id,source_id,chapter_index,chapter_url,status)::text FROM chapter_source_overrides WHERE user_id=$1 AND book_id=$2 AND chapter_index=1", user, book)
			want := fmt.Sprintf("[%q, %q, %q, 1, %q, \"active\"]", user, book, tc.want, tc.url)
			if status != 200 || got.SourceId != tc.want || got.ContentPreview != preview || stored != want || mock.Count() != hits+1 {
				t.Error("online candidate must supply the preview and be the only persisted override")
			}
		})
	}
}

func TestWave17ImportURLIdempotencyContract(t *testing.T) {
	const origin = "https://fixture.invalid/import.json"
	const source = "https://fixture.invalid/imported"
	mock := newTOCMock(map[string]string{origin: fmt.Sprintf("[{\"bookSourceUrl\":%q,\"bookSourceName\":\"imported\"}]", source)})
	server, pool := newTestServer(t, mock)
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	other, _, _ := seedUser(t, pool)
	token := login(t, base, name, pass)
	peer := seedSource(t, pool, other, source, "{}")
	peerBefore := wave15SourceState(t, pool, other, peer)
	client := &http.Client{Timeout: 5 * time.Second}
	for _, tc := range []struct {
		name    string
		keys    []string
		valid   bool
		payload string
		want    int
	}{
		{"too-short", []string{strings.Repeat("k", 7)}, false, origin, 400},
		{"too-long", []string{strings.Repeat("k", 129)}, false, origin, 400},
		{"duplicate", []string{"fixture1", "fixture2"}, false, origin, 400},
		{"minimum", []string{"fixture1"}, true, origin, 200},
		{"maximum", []string{strings.Repeat("k", 128)}, true, origin, 200},
		{"omitted", nil, true, origin, 200},
		{"bad-payload-url", []string{"fixture1"}, false, "invalid", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := dbString(t, pool, "SELECT coalesce(jsonb_agg(to_jsonb(s) ORDER BY id)::text,'[]') FROM book_sources s WHERE user_id=$1", user)
			hits := mock.Count()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/sources/import-url", bytes.NewReader(mustJSON(t, map[string]any{"url": tc.payload, "conflict_mode": "overwrite"})))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			for _, key := range tc.keys {
				req.Header.Add("Idempotency-Key", key)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			after := dbString(t, pool, "SELECT coalesce(jsonb_agg(to_jsonb(s) ORDER BY id)::text,'[]') FROM book_sources s WHERE user_id=$1", user)
			stored := dbString(t, pool, "SELECT coalesce((SELECT jsonb_build_array(book_source_url,book_source_name)::text FROM book_sources WHERE user_id=$1 AND book_source_url=$2),'')", user, source)
			t.Logf("case=%s keys=%d HTTP=%d fetch_delta=%d unchanged=%t row[url,name]=%s", tc.name, len(tc.keys), resp.StatusCode, mock.Count()-hits, before == after, stored)
			if resp.StatusCode != tc.want || peerBefore != wave15SourceState(t, pool, other, peer) {
				t.Error("unexpected status or change to peer source")
			}
			if tc.valid {
				if mock.Count() != hits+1 || stored != fmt.Sprintf("[%q, \"imported\"]", source) {
					t.Error("valid header or omission must reach normal import and persist the source")
				}
			} else if wave15ErrorCode(t, raw) != "validation_error" || before != after || mock.Count() != hits {
				t.Error("rejected request must leave the tenant unchanged and never call the fetcher")
			}
		})
	}
}
