//go:build integration

package repository

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"yreader/backend/internal/repository/testutil"
)

func TestWave68CF0151MessagePrefix(t *testing.T) {
	pool := testutil.TestPool(t)
	repeat := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name, message, want string
		reject              bool
	}{
		{"empty", "", "", false},
		{"ascii511", repeat(511), repeat(511), false},
		{"ascii512", repeat(512), repeat(512), false},
		{"ascii513", repeat(513), repeat(512), false},
		{"multibyte_under", repeat(505) + "汉é", repeat(505) + "汉é", false},
		{"multibyte_exact", repeat(505) + "汉📚", repeat(505) + "汉📚", false},
		{"complete_boundary_with_tail", repeat(509) + "汉尾", repeat(509) + "汉", false},
		{"split2_tail", repeat(511) + "é尾", repeat(511), false},
		{"split3_tail", repeat(510) + "汉尾", repeat(510), false},
		{"split4_tail", repeat(509) + "📚尾", repeat(509), false},
		{"invalid_inside", "a\xff", "", true},
		{"nul_inside", "a\x00b", "", true},
		{"old_invalid_tail_discarded", repeat(512) + "\xff", repeat(512), false},
		{"old_nul_tail_discarded", repeat(512) + "\x00", repeat(512), false},
		{"old_split_invalid_tail", repeat(511) + "é\xff", "", true},
		{"old_split_nul_tail", repeat(511) + "é\x00", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tx := testutil.BeginTx(t, pool)
			uid := mustSeedUser(t, tx)
			src := seedSource(t, tx, uid, "w68-cf0151")
			err := NewSourceHealthRepository().RecordFailure(ctx, tx, uid, src.ID, FailureKindTimeout, "source_timeout", tc.message, 5*time.Minute)
			if tc.reject {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "22021" {
					t.Fatalf("W68 legacy storage rejection want SQLSTATE 22021, got %v", err)
				}
				return
			}
			if err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) {
					t.Fatalf("W68 legal message rejected: SQLSTATE=%s input_bytes=%d expected_prefix_bytes=%d", pgErr.Code, len(tc.message), len(tc.want))
				}
				t.Fatalf("RecordFailure: %v", err)
			}
			var msg, kind, code string
			var bytes, records, count, ttl int
			var checked bool
			err = tx.QueryRow(ctx, "SELECT f.message, octet_length(f.message), f.kind::text, f.error_code, extract(epoch from f.expires_at-f.occurred_at)::int, s.failure_count, s.last_checked_at IS NOT NULL, (SELECT count(*) FROM source_failures WHERE user_id=$1 AND source_id=$2)::int FROM source_failures f JOIN book_sources s ON s.id=f.source_id AND s.user_id=f.user_id WHERE f.user_id=$1 AND f.source_id=$2", uid, src.ID).Scan(&msg, &bytes, &kind, &code, &ttl, &count, &checked, &records)
			if err != nil {
				t.Fatal(err)
			}
			if msg != tc.want || !utf8.ValidString(msg) || bytes != len(tc.want) || bytes > 512 || kind != "timeout" || code != "source_timeout" || ttl != 300 || count != 1 || !checked || records != 1 {
				t.Fatalf("message/metadata mismatch: bytes=%d expected_bytes=%d kind=%s code=%s ttl=%d count=%d checked=%t records=%d", bytes, len(tc.want), kind, code, ttl, count, checked, records)
			}
			t.Logf("W68 readback message_bytes=%d count=%d ttl_seconds=%d", bytes, count, ttl)
		})
	}
}

func TestWave68CF0151HealthControl(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	a, b := mustSeedUser(t, tx), mustSeedUser(t, tx)
	src, peer := seedSource(t, tx, a, "w68-control"), seedSource(t, tx, b, "w68-control")
	rep := NewSourceHealthRepository()
	if err := rep.RecordFailure(ctx, tx, b, peer.ID, FailureKindTimeout, "source_timeout", "peer", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := rep.RecordFailure(ctx, tx, a, src.ID, FailureKindTimeout, "source_timeout", "first", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := rep.RecordSuccess(ctx, tx, a, src.ID, 120); err != nil {
		t.Fatal(err)
	}
	if err := rep.RecordFailure(ctx, tx, a, src.ID, FailureKindRule, "rule", "second", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	var closed, current, untouched, count int
	err := tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM source_failures WHERE user_id=$1 AND source_id=$2 AND message='first' AND resolved_at IS NOT NULL AND expires_at-occurred_at=interval '1 minute'), (SELECT count(*) FROM source_failures WHERE user_id=$1 AND source_id=$2 AND message='second' AND resolved_at IS NULL AND expires_at-occurred_at=interval '2 minutes'), (SELECT count(*) FROM source_failures WHERE user_id=$3 AND source_id=$4 AND message='peer' AND resolved_at IS NULL), (SELECT failure_count FROM book_sources WHERE user_id=$1 AND id=$2)", a, src.ID, b, peer.ID).Scan(&closed, &current, &untouched, &count)
	if err != nil || closed != 1 || current != 1 || untouched != 1 || count != 1 {
		t.Fatalf("closed=%d current=%d peer=%d count=%d err=%v", closed, current, untouched, count, err)
	}
}
