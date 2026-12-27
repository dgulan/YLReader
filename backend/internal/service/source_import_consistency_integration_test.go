//go:build integration

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/pkg/crypto"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func TestWave12ImportConcurrentURL(t *testing.T) {
	for _, mode := range []string{"skip", "update"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			pool := testutil.TestPool(t)
			user, other := seedUserForServiceTest(t, pool), seedUserForServiceTest(t, pool)
			url := "https://fixture.invalid/race"
			entry := func(name string) []json.RawMessage {
				return []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"bookSourceUrl":%q,"bookSourceName":%q}`, url, name))}
			}
			plain := NewSourceService(pool)
			if r, err := plain.Import(ctx, other, entry("other"), repository.ImportOptions{}); err != nil || r.Success != 1 {
				t.Fatal("could not seed independent tenant")
			}
			var winner *repository.ImportReport
			var winnerErr error
			tr := &consistencyTracer{match: func(sql string) bool { return strings.Contains(sql, "SELECT id, book_source_name, version FROM book_sources") }}
			tr.end = func() {
				if tr.count == 1 {
					winner, winnerErr = plain.Import(ctx, user, entry("winner"), repository.ImportOptions{})
				}
			}
			importer := NewSourceService(consistencyPool(t, pool, tr))
			result, err := importer.Import(ctx, user, entry("contender"), repository.ImportOptions{Overwrite: mode})
			if err != nil || winnerErr != nil || result == nil || winner == nil || winner.Success != 1 {
				t.Fatal("invalid competing import fixture")
			}
			var count int
			var name, otherName string
			if err := pool.QueryRow(ctx, "SELECT count(*), min(book_source_name) FROM book_sources WHERE user_id=$1 AND book_source_url=$2", user, url).Scan(&count, &name); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url=$2", other, url).Scan(&otherName); err != nil {
				t.Fatal(err)
			}
			t.Logf("mode=%s inserted=%d skipped=%d updated=%d failed=%d tenant_rows=%d peer_untouched=%t",
				mode, result.Success, result.Skipped, result.Updated, result.Failed, count, otherName == "other")
			if count != 1 || result.Failed != 0 || result.Success != 0 || otherName != "other" {
				t.Error("the concurrent conflict must resolve within the correct tenant")
			}
			if mode == "skip" && (result.Skipped != 1 || len(result.Duplicates) != 1 || result.Duplicates[0].Name != "winner" || name != "winner") {
				t.Error("the skip mode must keep the persisted winner")
			}
			if mode == "update" && (result.Updated != 1 || len(result.IDs) != 1 || result.IDs[0] != winner.IDs[0] || name != "contender") {
				t.Error("overwrite must update and retain the winner's identity")
			}
		})
	}
}

type importCryptoFault struct{ pgx.Tx }

func (q importCryptoFault) QueryRow(context.Context, string, ...any) pgx.Row { return q }
func (importCryptoFault) Scan(...any) error {
	return fmt.Errorf("synthetic sensitive envelope detail: %w", crypto.ErrNoKey)
}

func TestWave12ImportPublicErrors(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		pool := testutil.TestPool(t)
		user := seedUserForServiceTest(t, pool)
		input := []json.RawMessage{json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/fault","bookSourceName":"invalid\u0000data"}`)}
		report, err := NewSourceService(pool).Import(t.Context(), user, input, repository.ImportOptions{})
		if err != nil || report.Failed != 1 || len(report.Failures) != 1 {
			t.Fatal("expected a reported item failure")
		}
		leaked := strings.Contains(report.Failures[0].Message, "22021")
		t.Logf("database failure count=%d raw_sqlstate_exposed=%t", report.Failed, leaked)
		if leaked || report.Failures[0].Message != "internal error" {
			t.Error("expected safe public database classification")
		}
	})
	t.Run("crypto", func(t *testing.T) {
		input := []json.RawMessage{json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/fault","bookSourceName":"source"}`)}
		report, err := repository.NewImportExportRepository().Import(t.Context(), importCryptoFault{}, uuid.New(), input, repository.ImportOptions{})
		if err != nil || report.Failed != 1 || len(report.Failures) != 1 {
			t.Fatal("expected a reported item failure")
		}
		leaked := strings.Contains(report.Failures[0].Message, "synthetic sensitive")
		t.Logf("crypto failure count=%d internal_detail_exposed=%t", report.Failed, leaked)
		if leaked || report.Failures[0].Message != "internal error" {
			t.Error("expected safe public crypto classification")
		}
	})
}
