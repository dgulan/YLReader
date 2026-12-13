//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/repository/testutil"
)

type r1RangeWitness struct {
	Querier
	sql  string
	args []any
}

func (q *r1RangeWitness) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.Querier.Query(ctx, sql, args...)
}

type r1RangeNode struct {
	Relation  string `json:"Relation Name"`
	Alias     string
	Rows      *float64 `json:"Actual Rows"`
	Loops     *float64 `json:"Actual Loops"`
	Filtered  *float64 `json:"Rows Removed by Filter"`
	Rechecked *float64 `json:"Rows Removed by Index Recheck"`
	Plans     []r1RangeNode
}

func (n r1RangeNode) chapterVisits(alias string) (int, float64) {
	var nodes int
	var total float64
	if n.Relation == "chapters" && n.Alias == alias && n.Rows != nil && n.Loops != nil {
		nodes = 1
		value := *n.Rows
		if n.Filtered != nil {
			value += *n.Filtered
		}
		if n.Rechecked != nil {
			value += *n.Rechecked
		}
		total = value * *n.Loops
	}
	for _, child := range n.Plans {
		number, visits := child.chapterVisits(alias)
		nodes += number
		total += visits
	}
	return nodes, total
}

func TestOPT13LastReadableIndexStopsAtFirstRow(t *testing.T) {
	ctx := t.Context()
	tx := testutil.BeginTx(t, testutil.TestPool(t))
	key := func(n int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("13170000-0000-4000-8000-%012d", n)) }
	owner, outsider, book := key(1), key(2), key(30)
	main, volume, empty, alternate := key(11), key(12), key(13), key(14)
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec("INSERT INTO users(id,username,password_hash) VALUES($1,'r1-owner','synthetic-only'),($2,'r1-other','synthetic-only')", owner, outsider)
	for i, id := range []uuid.UUID{main, volume, empty, alternate} {
		mustExec("INSERT INTO book_sources(id,user_id,book_source_url,book_source_name) VALUES($1,$2,$3,$4)", id, owner, fmt.Sprintf("https://r1-synth%d.invalid", i), fmt.Sprintf("source-%d", i))
	}
	mustExec("INSERT INTO books(id,user_id,normalized_name,name,active_source_id,active_book_url) VALUES($1,$2,'r1 catalogue','r1 catalogue',$3,'https://r1-synth0.invalid/book')", book, owner, main)
	repo := NewChapterRepository()
	for _, in := range []struct {
		source uuid.UUID
		size   int
		volume bool
	}{{main, 2400, true}, {volume, 0, true}, {alternate, 3, false}} {
		n, err := repo.ReplaceTOC(ctx, tx, owner, book, in.source, buildTOC(in.size, in.volume))
		if err != nil || n != in.size {
			t.Fatalf("seed readable count=%d want=%d err=%v", n, in.size, err)
		}
	}
	mustExec("ANALYZE chapters; ANALYZE books")
	cases := []struct {
		name         string
		user, source uuid.UUID
		from         *int
		to           int
		last         int32
		want         []int32
	}{
		{"empty_tail", owner, main, ptr(2401), 2410, 2400, nil},
		{"tail_hits", owner, main, ptr(2398), 2400, 2400, []int32{2398, 2399, 2400}},
		{"volume_only", owner, volume, nil, 999, -1, nil},
		{"empty_catalogue", owner, empty, nil, 999, -1, nil},
		{"other_source", owner, alternate, nil, 999, 3, []int32{1, 2, 3}},
		{"other_user", outsider, main, nil, 999, -1, nil},
	}
	for _, mode := range []string{"default", "restricted"} {
		if mode == "restricted" {
			mustExec("SET LOCAL enable_seqscan=off; SET LOCAL enable_bitmapscan=off")
		}
		var seq, bitmap string
		if err := tx.QueryRow(ctx, "SELECT current_setting('enable_seqscan'),current_setting('enable_bitmapscan')").Scan(&seq, &bitmap); err != nil {
			t.Fatal(err)
		}
		if mode == "default" && (seq != "on" || bitmap != "on") {
			t.Fatalf("not a default planner session: %s %s", seq, bitmap)
		}
		t.Logf("R1_PLANNER mode=%s enable_seqscan=%s enable_bitmapscan=%s", mode, seq, bitmap)
		for _, c := range cases {
			t.Run(mode+"_"+c.name, func(t *testing.T) {
				w := &r1RangeWitness{Querier: tx}
				got, last, err := repo.ListByBookSourceRangeWithLastIndex(ctx, w, c.user, book, c.source, c.from, c.to)
				var indexes []int32
				for _, row := range got {
					if row.ChapterIndex == nil || row.IsVolume {
						t.Fatal("volume leaked to readable chapters")
					}
					indexes = append(indexes, *row.ChapterIndex)
				}
				if err != nil || last != c.last || !reflect.DeepEqual(indexes, c.want) {
					t.Fatalf("semantic result indexes=%v last=%d err=%v; want %v/%d", indexes, last, err, c.want, c.last)
				}
				if len(w.args) != 5 {
					t.Fatalf("unexpected parameter count %d", len(w.args))
				}
				from := "NULL"
				if c.from != nil {
					from = fmt.Sprint(*c.from)
				}
				t.Logf("R1_SQL=%q R1_ARGS=[%T:%s %T:%s %T:%s %T:%s %T:%d] R1_RESULT=%v LAST=%d", w.sql, w.args[0], c.user, w.args[1], book, w.args[2], c.source, w.args[3], from, w.args[4], c.to, indexes, last)
				var raw []byte
				if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) "+w.sql, w.args...).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				t.Logf("R1_PLAN %s", raw)
				var ex []struct{ Plan r1RangeNode }
				if err := json.Unmarshal(raw, &ex); err != nil || len(ex) != 1 {
					t.Fatalf("invalid plan: %v", err)
				}
				lastNodes, lastVisits := ex[0].Plan.chapterVisits("c_1")
				rangeNodes, rangeVisits := ex[0].Plan.chapterVisits("c")
				t.Logf("R1_METRIC last_nodes=%d last_visited_est=%g range_nodes=%d range_visited_est=%g", lastNodes, lastVisits, rangeNodes, rangeVisits)
				if mode == "restricted" && c.name == "empty_tail" {
					if lastNodes != 1 || rangeNodes != 1 {
						t.Fatal("plan branches cannot be separated")
					}
					if lastVisits < 1 || lastVisits > 2 {
						t.Fatalf("OPT13_R1_LAST_BRANCH_WORK: last chapter branch visited %g rows; request branch estimated %g", lastVisits, rangeVisits)
					}
				}
			})
		}
	}
}
