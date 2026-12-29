//go:build integration

package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

type w37TraceKey struct{}
type w37TraceEvent struct {
	request, phase, sql, group, scope, tag, outcome string
	pid                                             int32
}

type w37Trace struct {
	pending *w37TraceEvent
	events  chan w37TraceEvent
}

func (tr w37Trace) TraceQueryStart(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	request, _ := ctx.Value(w37TraceKey{}).(string)
	query := strings.Join(strings.Fields(d.SQL), " ")
	if request == "" || !strings.Contains(query, "replace_rules") {
		return ctx
	}
	e := w37TraceEvent{request: request, phase: "start", sql: query, pid: int32(c.PgConn().PID())}
	if strings.HasPrefix(query, "UPDATE replace_rules") && len(d.Args) == 9 {
		e.group, e.scope = fmt.Sprint(d.Args[3]), fmt.Sprint(d.Args[6])
	}
	tr.events <- e
	tr.pending = &e
	return context.WithValue(ctx, w37TraceKey{}, tr)
}

func (tr w37Trace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	entry, ok := ctx.Value(w37TraceKey{}).(w37Trace)
	if !ok {
		return
	}
	e := *entry.pending
	e.phase, e.tag = "end", d.CommandTag.String()
	if d.Err != nil {
		var pgErr *pgconn.PgError
		switch {
		case errors.Is(d.Err, context.Canceled):
			e.outcome = "context_canceled"
		case errors.As(d.Err, &pgErr):
			e.outcome = pgErr.Code
		default:
			e.outcome = fmt.Sprintf("%T", d.Err)
		}
	}
	tr.events <- e
}

type w37Actor struct {
	id    uuid.UUID
	token string
}

type w37Fixture struct {
	db, product *pgxpool.Pool
	handler     http.Handler
	events      chan w37TraceEvent
	a, b        w37Actor
}

func w37Setup(t *testing.T) w37Fixture {
	t.Helper()
	db := testutil.TestPool(t)
	var database, role string
	var super bool
	err := db.QueryRow(t.Context(), "SELECT current_database(), current_user, rolsuper FROM pg_roles WHERE rolname=current_user").Scan(&database, &role, &super)
	if err != nil || database != "yreader_wave37" || role != "wave37_app" || super {
		t.Fatalf("isolated Wave-37 instance and non-superuser role required")
	}
	t.Logf("database=%s role=%s superuser=%t", database, role, super)
	events := make(chan w37TraceEvent, 32)
	cfg := db.Config()
	cfg.MaxConns = 2
	cfg.ConnConfig.Tracer = w37Trace{events: events}
	cfg.ConnConfig.RuntimeParams["application_name"] = "wave37-product"
	product, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal("cannot create bounded product pool")
	}
	t.Cleanup(product.Close)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sessions, err := service.NewBrowserSessions(db, service.DefaultBrowserPersistenceDays)
	if err != nil {
		t.Fatal("cannot initialize browser sessions")
	}
	auth, err := NewBrowserAuth(sessions, "https://wave37.fixture.invalid")
	if err != nil {
		t.Fatal("cannot initialize browser auth")
	}
	handler := NewServer(Deps{ReplaceRules: service.NewReplaceRuleService(product, logger), Log: logger}).BrowserHandler(auth)
	pw := uuid.NewString()
	hash, err := service.HashPassword(pw)
	if err != nil {
		t.Fatal("synthetic password setup failed")
	}
	actor := func(label string) w37Actor {
		t.Helper()
		id := uuid.New()
		name := "w37_" + label + "_" + id.String()[:12]
		if _, err := db.Exec(t.Context(), "INSERT INTO users(id,username,password_hash) VALUES($1,$2,$3)", id, name, hash); err != nil {
			t.Fatal("synthetic user insertion failed")
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := db.Exec(ctx, "DELETE FROM users WHERE id=$1", id); err != nil {
				t.Error("synthetic user cleanup failed")
			}
		})
		_, info, secret, err := sessions.Login(t.Context(), name, pw, false)
		if err != nil {
			t.Fatal("synthetic authentication setup failed")
		}
		return w37Actor{id: id, token: info.ID.String() + "|" + secret}
	}
	return w37Fixture{db: db, product: product, handler: handler, events: events, a: actor("a"), b: actor("b")}
}

func (f w37Fixture) http(ctx context.Context, actor w37Actor, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, method, "/api/v1/replace-rules"+path, strings.NewReader(body))
	r.Host = "wave37.fixture.invalid"
	r.TLS = &tls.ConnectionState{}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://wave37.fixture.invalid")
	r.Header.Set(browserCSRFHeader, "1")
	r.Header.Set(browserAccountHeader, actor.id.String())
	if sid, secret, ok := strings.Cut(actor.token, "|"); ok {
		r.Header.Set(browserDeviceHeader, sid)
		r.AddCookie(&http.Cookie{Name: browserCookieName, Value: secret})
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func w37Rule(t *testing.T, w *httptest.ResponseRecorder, status int) ReplaceRule {
	t.Helper()
	var rule ReplaceRule
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &rule) != nil || rule.Id == uuid.Nil || rule.GroupName == nil {
		t.Fatalf("status=%d want=%d body=%s", w.Code, status, w.Body.String())
	}
	return rule
}

func w37Error(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body ErrorResponse
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &body) != nil || string(body.Error.Code) != code {
		t.Fatalf("status=%d want=%d/%s body=%s", w.Code, status, code, w.Body.String())
	}
}

func (f w37Fixture) row(t *testing.T, actor w37Actor, id uuid.UUID) repository.ReplaceRule {
	t.Helper()
	rule, err := repository.NewReplaceRuleRepository().Get(t.Context(), f.db, actor.id, id)
	if err != nil {
		t.Fatal(err)
	}
	return *rule
}

func (f w37Fixture) insert(t *testing.T, actor w37Actor, body string) ReplaceRule {
	t.Helper()
	return w37Rule(t, f.http(t.Context(), actor, http.MethodPost, "", body), http.StatusCreated)
}

func (f w37Fixture) update(ctx context.Context, id uuid.UUID, label, body string) <-chan *httptest.ResponseRecorder {
	reply := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		reply <- f.http(context.WithValue(ctx, w37TraceKey{}, label), f.a, http.MethodPut, "/"+id.String(), body)
	}()
	return reply
}

func w37Reply(t *testing.T, ctx context.Context, reply <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-reply:
		t.Logf("PUT response status=%d body=%s", w.Code, w.Body.String())
		return w
	case <-ctx.Done():
		t.Fatal("product response missing within scenario budget")
		return nil
	}
}

func (f w37Fixture) lock(t *testing.T, ctx context.Context, id uuid.UUID) (pgx.Tx, int32) {
	t.Helper()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(ctx)
	})
	var pid int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid() FROM replace_rules WHERE user_id=$1 AND id=$2 FOR UPDATE", f.a.id, id).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	t.Logf("coordinator BEGIN pid=%d row=%s row_lock=FOR_UPDATE", pid, id)
	return tx, pid
}

func (f w37Fixture) waitUpdate(t *testing.T, scenario context.Context, label string) int32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(scenario, 5*time.Second)
	defer cancel()
	for {
		select {
		case e := <-f.events:
			t.Logf("product trace request=%s pid=%d phase=%s group=%q scope=%q outcome=%q tag=%q sql=%q", e.request, e.pid, e.phase, e.group, e.scope, e.outcome, e.tag, e.sql)
			if e.request == label && e.phase == "start" && strings.HasPrefix(e.sql, "UPDATE replace_rules") {
				return e.pid
			}
		case <-ctx.Done():
			t.Fatalf("no observed SQL UPDATE for %s", label)
		}
	}
}

func w37WaitBlocked(t *testing.T, scenario context.Context, tx pgx.Tx, pid int32, blockers ...int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(scenario, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var got []int32
		if err := tx.QueryRow(ctx, "SELECT pg_blocking_pids($1)", pid).Scan(&got); err != nil {
			t.Fatalf("cannot observe blocked backend pid=%d: %v", pid, err)
		}
		for _, blocker := range blockers {
			if slices.Contains(got, blocker) {
				t.Logf("PG lock wait pid=%d actual_blockers=%v", pid, got)
				return
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("lock wait not proven for pid=%d actual_blockers=%v", pid, got)
		}
	}
}

func w37WaitServerCancel(t *testing.T, scenario context.Context, tx pgx.Tx, pid int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(scenario, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := tx.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
			t.Fatal(err)
		}
		var active bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND xact_start IS NOT NULL)", pid).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if !active {
			t.Logf("PG backend pid=%d transaction ended while coordinator still held row lock", pid)
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("backend cancellation not confirmed while row lock held: pid=%d", pid)
		}
	}
}

func (f w37Fixture) completed(t *testing.T, label string) w37TraceEvent {
	t.Helper()
	var found w37TraceEvent
	for len(f.events) != 0 {
		e := <-f.events
		t.Logf("product trace request=%s pid=%d phase=%s group=%q scope=%q outcome=%q tag=%q sql=%q", e.request, e.pid, e.phase, e.group, e.scope, e.outcome, e.tag, e.sql)
		if e.request == label && e.phase == "end" && strings.HasPrefix(e.sql, "UPDATE replace_rules") {
			found = e
		}
	}
	return found
}

func (f w37Fixture) noOpenProductTx(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var count int
		if err := f.db.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name='wave37-product' AND xact_start IS NOT NULL").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			t.Log("PG readback: product open transactions=0")
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("product transactions still open: %d", count)
		}
	}
}

func TestWave37ReplaceRuleConcurrency(t *testing.T) {
	f := w37Setup(t)
	const initRule = "{\"name\":\"seed\", \"group_name\":\"original\", \"pattern\":\"seed\", \"replacement\":\"before\", \"scope\":\"content\", \"is_enabled\":false, \"order_index\":3}"
	peer := f.insert(t, f.b, initRule)
	peerBefore := f.row(t, f.b, peer.Id)
	for _, same := range []bool{false, true} {
		name := "disjoint_fields"
		if same {
			name = "explicit_same_field"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			id := f.insert(t, f.a, initRule).Id
			before := f.row(t, f.a, id)
			t.Logf("initial full row=%+v", before)
			tx, coordinator := f.lock(t, ctx, id)
			bodyA := "{\"name\":\"seed\",\"group_name\":\" alpha \",\"pattern\":\"seed\",\"replacement\":\"before\",\"scope\":\"title\",\"is_enabled\":false,\"order_index\":3}"
			bodyB := "{\"name\":\"second\",\"pattern\":\"seed\",\"replacement\":\"after\",\"is_enabled\":false,\"order_index\":3}"
			expectedGroup := "alpha"
			if same {
				bodyB = "{\"name\":\"second\",\"group_name\":\"beta\",\"pattern\":\"seed\",\"replacement\":\"after\",\"scope\":\"title\",\"is_enabled\":false,\"order_index\":3}"
				expectedGroup = "beta"
			}
			t.Logf("PUT A body=%s; PUT B body=%s", bodyA, bodyB)
			a := f.update(ctx, id, "A", bodyA)
			pidA := f.waitUpdate(t, ctx, "A")
			w37WaitBlocked(t, ctx, tx, pidA, coordinator)
			b := f.update(ctx, id, "B", bodyB)
			pidB := f.waitUpdate(t, ctx, "B")
			if pidA == pidB || pidA == coordinator || pidB == coordinator {
				t.Fatalf("expected independent sessions: A=%d B=%d coordinator=%d", pidA, pidB, coordinator)
			}
			w37WaitBlocked(t, ctx, tx, pidB, pidA)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			t.Logf("coordinator COMMIT pid=%d", coordinator)
			gotA := w37Rule(t, w37Reply(t, ctx, a), http.StatusOK)
			gotB := w37Rule(t, w37Reply(t, ctx, b), http.StatusOK)
			f.completed(t, "B")
			after := f.row(t, f.a, id)
			t.Logf("persisted full row=%+v", after)
			if gotA.Name != "seed" || *gotA.GroupName != "alpha" || string(gotA.Scope) != "title" || gotA.Replacement != "before" || gotA.IsEnabled || gotA.OrderIndex != 3 {
				t.Fatalf("A response does not reflect A's write")
			}
			if !reflectRule(gotB, after) || after.Name != "second" || after.Replacement != "after" || after.Pattern != before.Pattern ||
				after.UserID != f.a.id || after.ID != id || after.IsEnabled || after.OrderIndex != 3 || !after.CreatedAt.Equal(before.CreatedAt) {
				t.Fatalf("B response / committed row mismatch or write order unproven")
			}
			f.noOpenProductTx(t)
			if after.GroupName != expectedGroup || after.Scope != "title" {
				t.Errorf("LOST_UPDATE: confirmed A then B wrote successfully: final group=%q scope=%q want=%q/title", after.GroupName, after.Scope, expectedGroup)
			}
		})
	}
	t.Run("blocked_statement_cancel", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		req, cancelRequest := context.WithCancel(ctx)
		defer cancelRequest()
		id := f.insert(t, f.a, initRule).Id
		initial := f.row(t, f.a, id)
		t.Logf("before canceled PUT row=%+v", initial)
		tx, coordinator := f.lock(t, ctx, id)
		res := f.update(req, id, "cancel", "{\"name\":\"must not persist\",\"pattern\":\"x\",\"scope\":\"all\"}")
		pid := f.waitUpdate(t, ctx, "cancel")
		w37WaitBlocked(t, ctx, tx, pid, coordinator)
		cancelRequest()
		w37Error(t, w37Reply(t, ctx, res), http.StatusInternalServerError, "internal_error")
		outcome := f.completed(t, "cancel")
		if outcome.outcome != "context_canceled" {
			t.Fatalf("canceled SQL attempt was not observed: %+v", outcome)
		}
		w37WaitServerCancel(t, ctx, tx, pid)
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		t.Logf("coordinator ROLLBACK pid=%d", coordinator)
		f.noOpenProductTx(t)
		after := f.row(t, f.a, id)
		t.Logf("after canceled PUT row=%+v", after)
		if after != initial {
			t.Error("canceled statement changed committed state")
		}
	})
	t.Run("omission_defaults_and_order", func(t *testing.T) {
		ctx := t.Context()
		id := f.insert(t, f.a, "{\"name\":\" defaults \",\"pattern\":\"x\"}").Id
		base := f.row(t, f.a, id)
		if base.Name != "defaults" || base.GroupName != "默认" || base.Scope != "content" || !base.IsEnabled || base.OrderIndex != 0 {
			t.Fatalf("create defaults changed: %+v", base)
		}
		for _, body := range []string{
			"{\"name\":\"next\",\"pattern\":\"x\",\"group_name\":\" custom \",\"scope\":\"all\",\"order_index\":-2147483648,\"is_enabled\":false,\"replacement\":\"before\"}",
			"{\"name\":\"next\",\"pattern\":\"x\",\"group_name\":\" \",\"scope\":\"\",\"order_index\":-2147483648}",
			"{\"name\":\"next\",\"pattern\":\"x\",\"group_name\":null,\"scope\":null,\"order_index\":-2147483648}",
			"{\"name\":\"next\",\"pattern\":\"x\",\"order_index\":-2147483648}",
		} {
			got := w37Rule(t, f.http(ctx, f.a, http.MethodPut, "/"+id.String(), body), http.StatusOK)
			row := f.row(t, f.a, id)
			t.Logf("body=%s persisted=%+v", body, row)
			if !reflectRule(got, row) || row.GroupName != "custom" || row.Scope != "all" || row.OrderIndex != -2147483648 {
				t.Fatalf("optional group/scope or ordering boundary changed: %+v", row)
			}
		}
		row := f.row(t, f.a, id)
		if !row.IsEnabled || row.Replacement != "" {
			t.Fatalf("omission defaults for enabled/replacement changed: %+v", row)
		}
		w := f.http(ctx, f.a, http.MethodGet, "", "")
		var list []ReplaceRule
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 4 || list[0].Id != id {
			t.Fatalf("GET sort/count changed: %d %s", w.Code, w.Body.String())
		}
		for i := 1; i < len(list); i++ {
			if list[i].OrderIndex < list[i-1].OrderIndex || (list[i].OrderIndex == list[i-1].OrderIndex && list[i].Id.String() < list[i-1].Id.String()) {
				t.Fatal("GET order/tie break changed")
			}
		}
		t.Logf("GET row count=%d sorted by order_index and id", len(list))
	})
	t.Run("validation_and_tenant", func(t *testing.T) {
		ctx := t.Context()
		id := f.insert(t, f.a, initRule).Id
		bound := strings.Repeat("字", 341) + "x"
		makeBody := func(values map[string]any) string {
			b, err := json.Marshal(values)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		valid := makeBody(map[string]any{"name": "规则", "group_name": strings.Repeat("字", 64), "pattern": bound, "replacement": bound, "order_index": 2147483647})
		ok := w37Rule(t, f.http(ctx, f.a, http.MethodPut, "/"+id.String(), valid), 200)
		initial := f.row(t, f.a, id)
		if !reflectRule(ok, initial) || len(initial.Pattern) != 1024 || len(initial.Replacement) != 1024 || initial.OrderIndex != 2147483647 {
			t.Fatal("independent UTF-8 bounds or high order boundary changed")
		}
		t.Logf("committed valid lengths pattern=%d replacement=%d group_runes=%d order=%d", len(initial.Pattern), len(initial.Replacement), len([]rune(initial.GroupName)), initial.OrderIndex)
		for _, tc := range []struct{ field, input string }{
			{"name", " "}, {"group_name", strings.Repeat("字", 65)}, {"scope", "TITLE"},
			{"pattern", bound + "x"}, {"replacement", bound + "x"}, {"pattern", ""}, {"name", "nul\x00"},
		} {
			body := map[string]any{"name": "legal", "pattern": "x", "replacement": ""}
			body[tc.field] = tc.input
			w37Error(t, f.http(ctx, f.a, http.MethodPut, "/"+id.String(), makeBody(body)), 400, "validation_error")
			t.Logf("invalid %s bytes=%d HTTP=400 unchanged=%t", tc.field, len(tc.input), f.row(t, f.a, id) == initial)
			if f.row(t, f.a, id) != initial {
				t.Error("validation failure changed a row")
			}
		}
		w37Error(t, f.http(ctx, f.a, http.MethodPut, "/"+id.String(), "{\"name\":\"legal\",\"pattern\":\"[\"}"), 400, "validation_error")
		w37Error(t, f.http(ctx, f.a, http.MethodPut, "/"+peer.Id.String(), valid), 404, "not_found")
		w37Error(t, f.http(ctx, f.b, http.MethodPut, "/"+id.String(), valid), 404, "not_found")
		w37Error(t, f.http(ctx, f.a, http.MethodPut, "/"+uuid.NewString(), valid), 404, "not_found")
		var n int
		if err := f.db.QueryRow(ctx, "SELECT count(*) FROM replace_rules WHERE user_id=ANY($1)", []uuid.UUID{f.a.id, f.b.id}).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if f.row(t, f.a, id) != initial || f.row(t, f.b, peer.Id) != peerBefore || n != 6 {
			t.Fatalf("validation or ownership changed rows, count=%d", n)
		}
		t.Logf("tenant readback rows=%d target and peer unchanged; both cross-tenant PUT and missing rule 404", n)
		f.noOpenProductTx(t)
	})
}

func reflectRule(out ReplaceRule, row repository.ReplaceRule) bool {
	return out.Id == row.ID && out.GroupName != nil && *out.GroupName == row.GroupName && out.Name == row.Name &&
		out.Pattern == row.Pattern && out.Replacement == row.Replacement && string(out.Scope) == row.Scope &&
		out.IsEnabled == row.IsEnabled && out.OrderIndex == int(row.OrderIndex) && out.CreatedAt != nil &&
		out.CreatedAt.Equal(row.CreatedAt) && out.UpdatedAt != nil && out.UpdatedAt.Equal(row.UpdatedAt)
}
