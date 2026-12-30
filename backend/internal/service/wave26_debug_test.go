package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/sandbox"
)

func TestWave26CF0096Debug(t *testing.T) {
	debug, user, source := wave26Debug(t)
	const input = "<span class=\"value\">selected</span>"
	for _, tc := range []struct{ name, rule, want string }{
		{"js", ".value@text@js:result + '-next'", "selected-next"},
		{"template", "<js>'first-step'</js>{{result}}", "first-step"},
		{"single", "@js:result", input},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, steps, err := debug.Debug(t.Context(), user, source, "content", tc.rule, nil, map[string]any{"html": input, "result": "caller-sentinel"}, 64)
			if err != nil || got != tc.want || len(steps) == 0 || steps[len(steps)-1].ErrorCode != "" {
				t.Errorf("result=%q trace=%+v err=%v want=%q", got, steps, err, tc.want)
			}
		})
	}
}

func TestWave26CF0105Debug(t *testing.T) {
	debug, user, source := wave26Debug(t)
	for _, tc := range []struct {
		name, rule string
		count      int
	}{
		{"later_template", "<js>'first'</js>{{invalid(}}", 2},
		{"first_template", "{{invalid(}}", 1},
		{"later_js", "<js>'first'</js>@js:invalid(", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, steps, err := debug.Debug(t.Context(), user, source, "content", tc.rule, nil, map[string]any{"content": "inline-input"}, 64)
			if got != "" || err != nil || len(steps) != tc.count {
				t.Fatalf("result=%q trace=%+v err=%v want %d trace steps", got, steps, err, tc.count)
			}
			if tc.count == 2 && (steps[0].OutputPreview != "first" || steps[0].ErrorCode != "") {
				t.Errorf("first step=%+v", steps[0])
			}
			last := steps[len(steps)-1]
			if last.ErrorCode != "rule_execution_failed" || last.Index != tc.count || last.Hit || last.OutputPreview != "" {
				t.Errorf("failed step=%+v", last)
			}
		})
	}
}

type blockingDebugSandboxClient struct {
	entered chan struct{}
	release chan struct{}
}

func (c blockingDebugSandboxClient) Do(context.Context, string, string, []byte) ([]byte, error) {
	close(c.entered)
	<-c.release
	return []byte("ok"), nil
}

func TestDebugSandboxQueueTimeoutPropagates(t *testing.T) {
	debug, user, source := wave26Debug(t)
	client := blockingDebugSandboxClient{entered: make(chan struct{}), release: make(chan struct{})}
	sb := sandbox.New(sandbox.Config{
		ScriptTimeout: 500 * time.Millisecond,
		QueueTimeout:  20 * time.Millisecond,
		MaxConcurrent: 1,
	}, client)
	debug.sb = sb

	done := make(chan error, 1)
	go func() {
		_, err := sb.Eval(t.Context(), `java.ajax("https://synthetic.invalid")`, nil)
		done <- err
	}()
	select {
	case <-client.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("sandbox slot holder never entered")
	}
	defer func() {
		close(client.release)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("holder eval: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("holder eval stuck")
		}
	}()

	const input = `<span class="value">selected</span>`
	// Step 1 (CSS) succeeds and emits a step trace; step 2 (JS) hits sandbox queue saturation.
	got, steps, err := debug.Debug(t.Context(), user, source, "content", ".value@text@js:result + '-next'", nil, map[string]any{"html": input}, 64)
	if !errors.Is(err, sandbox.ErrSandboxQueueTimeout) || got != "" || steps != nil {
		t.Fatalf("Debug()=(%q, %+v, %v); want ErrSandboxQueueTimeout with empty result/steps", got, steps, err)
	}
}

// A single fixed repository reply over net.Pipe exercises the concrete pool,
// repository, DebugService and parser without listeners, DNS, or a database.
func wave26Debug(t *testing.T) (*DebugService, uuid.UUID, uuid.UUID) {
	t.Helper()
	user := uuid.MustParse("00000000-0000-4000-8000-000000000026")
	source := uuid.MustParse("00000000-0000-4000-8000-000000000027")
	cfg, err := pgxpool.ParseConfig("host=192.0.2.26 port=1 user=fixture dbname=fixture password=fixture sslmode=disable connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		if host != "192.0.2.26" {
			return nil, fmt.Errorf("unexpected host")
		}
		return []string{host}, nil
	}
	cfg.ShouldPing = func(context.Context, pgxpool.ShouldPingParams) bool { return false }
	done := make(chan error, 1)
	cfg.ConnConfig.DialFunc = func(_ context.Context, _, endpoint string) (net.Conn, error) {
		if endpoint != "192.0.2.26:1" {
			return nil, fmt.Errorf("unexpected endpoint %q", endpoint)
		}
		client, peer := net.Pipe()
		go func() {
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
			done <- wave26SourceReply(peer, user, source)
		}()
		return client, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("synthetic repository peer did not finish")
		}
	})
	return NewDebugService(pool, nil, sandbox.New(sandbox.Config{}, nil)), user, source
}

func wave26SourceReply(conn net.Conn, user, source uuid.UUID) error {
	peer := pgproto3.NewBackend(conn, conn)
	if msg, err := peer.ReceiveStartupMessage(); err != nil {
		return err
	} else if _, ok := msg.(*pgproto3.StartupMessage); !ok {
		return fmt.Errorf("unexpected fixture startup %T", msg)
	}
	peer.Send(&pgproto3.AuthenticationOk{})
	peer.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	peer.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	peer.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := peer.Flush(); err != nil {
		return err
	}
	const stamp = "2026-12-04 00:00:00+00"
	values := []string{source.String(), user.String(), "https://fixture.invalid/", "fixture", "", "0", "t", "f", "0", "0", "", "", "{}", "", "", "{}", "0", "", "", "1", stamp, stamp}
	oids := []uint32{pgtype.UUIDOID, pgtype.UUIDOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.Int2OID, pgtype.BoolOID, pgtype.BoolOID, pgtype.Int4OID, pgtype.Int4OID, pgtype.TextOID, pgtype.TextOID, pgtype.JSONBOID, pgtype.TextOID, pgtype.TextOID, pgtype.JSONBOID, pgtype.Int4OID, pgtype.TimestamptzOID, pgtype.TimestamptzOID, pgtype.Int8OID, pgtype.TimestamptzOID, pgtype.TimestamptzOID}
	fields := make([]pgproto3.FieldDescription, len(values))
	row := make([][]byte, len(values))
	for i, value := range values {
		fields[i] = pgproto3.FieldDescription{DataTypeOID: oids[i]}
		if value != "" {
			row[i] = []byte(value)
		}
	}
	row[4] = []byte{} // non-null book_source_group
	for {
		msg, err := peer.Receive()
		if err != nil {
			return err
		}
		switch msg := msg.(type) {
		case *pgproto3.Terminate:
			return nil
		case *pgproto3.Query:
			want := "FROM book_sources WHERE user_id = '" + user.String() + "' AND id = '" + source.String() + "'"
			if !strings.HasPrefix(msg.String, "SELECT id, user_id,") || !strings.HasSuffix(strings.Join(strings.Fields(msg.String), " "), want) {
				return fmt.Errorf("unexpected synthetic source lookup")
			}
			peer.Send(&pgproto3.RowDescription{Fields: fields})
			peer.Send(&pgproto3.DataRow{Values: row})
			peer.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			peer.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if err := peer.Flush(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected fixture message %T", msg)
		}
	}
}
