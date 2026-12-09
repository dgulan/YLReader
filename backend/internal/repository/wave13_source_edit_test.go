//go:build integration

package repository

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"yreader/backend/internal/repository/testutil"
)

func TestWave13V1EditPreservesTelemetry(t *testing.T) {
	installTestKeyring(t, "wave13")
	for _, name := range []string{"Update", "UpdateVersioned"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			pool := testutil.TestPool(t)
			tx := testutil.BeginTx(t, pool)
			user, other := mustSeedUser(t, tx), mustSeedUser(t, tx)
			repo, health := NewSourceRepository(), NewSourceHealthRepository()
			src := &BookSource{UserID: user, BookSourceURL: "https://fixture.invalid/edit", BookSourceName: "old", Header: json.RawMessage(`{"X-Fixture":"initial"}`)}
			if err := repo.Create(ctx, tx, src); err != nil {
				t.Fatal(err)
			}
			read := func() *BookSource {
				t.Helper()
				got, err := repo.Get(ctx, tx, user, src.ID)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if err := health.RecordSuccess(ctx, tx, user, src.ID, 1); err != nil {
				t.Fatal(err)
			}
			// Use a fixed earlier pair so database clock precision is irrelevant.
			if _, err := tx.Exec(ctx, "UPDATE book_sources SET last_checked_at = '2000-01-01', last_success_at = '2000-01-01' WHERE id=$1", src.ID); err != nil {
				t.Fatal(err)
			}
			editor := read()
			if err := health.RecordSuccess(ctx, tx, user, src.ID, 135); err != nil {
				t.Fatal(err)
			}
			if err := health.RecordFailure(ctx, tx, user, src.ID, "network", "source_request_failed", "fixture", time.Minute); err != nil {
				t.Fatal(err)
			}
			fresh := read()
			if fresh.Version != editor.Version+2 || fresh.RespondTime != 34 || fresh.FailureCount != 1 ||
				!fresh.LastCheckedAt.After(*editor.LastCheckedAt) || !fresh.LastSuccessAt.After(*editor.LastSuccessAt) {
				t.Fatal("v1 health updates must advance the version and all four telemetry fields")
			}

			edit := repo.Update
			if name == "UpdateVersioned" {
				edit = repo.UpdateVersioned
			}
			stale := *editor
			stale.BookSourceName = "rejected stale edit"
			if err := edit(ctx, tx, &stale, editor.Version); !errors.Is(err, ErrVersionConflict) {
				t.Fatalf("stale v1 version: %v", err)
			}
			peer := *fresh
			peer.UserID = other
			if err := edit(ctx, tx, &peer, fresh.Version); !errors.Is(err, ErrVersionConflict) {
				t.Fatalf("unrelated tenant: %v", err)
			}
			ordinary := *fresh
			ordinary.BookSourceName = "ordinary configuration change"
			if err := edit(ctx, tx, &ordinary, fresh.Version); err != nil {
				t.Fatal(err)
			}
			current := read()
			if current.Version != fresh.Version+1 || current.BookSourceName != ordinary.BookSourceName {
				t.Fatalf("ordinary configuration update persisted name=%q version=%d", current.BookSourceName, current.Version)
			}
			loser := *fresh
			if err := edit(ctx, tx, &loser, fresh.Version); !errors.Is(err, ErrVersionConflict) {
				t.Fatalf("competing configuration change: %v", err)
			}

			// The current expected version intentionally reaches the SQL write
			// with stale telemetry, independently of the optimistic lock.
			seen, updated := editor.Version, editor.UpdatedAt
			editor.BookSourceName = "new"
			editor.Header = json.RawMessage(`{"X-Fixture":"edited"}`)
			if err := edit(ctx, tx, editor, current.Version); err != nil {
				t.Fatal(err)
			}
			after := read()
			equalTelemetry := func(got *BookSource) bool {
				return got.RespondTime == 34 && got.FailureCount == 1 &&
					got.LastCheckedAt != nil && fresh.LastCheckedAt.Equal(*got.LastCheckedAt) &&
					got.LastSuccessAt != nil && fresh.LastSuccessAt.Equal(*got.LastSuccessAt)
			}
			t.Logf("%s stored respond=%d failure=%d checked_equal=%t success_equal=%t versions=%d/%d/%d/%d",
				name, after.RespondTime, after.FailureCount, fresh.LastCheckedAt.Equal(*after.LastCheckedAt),
				fresh.LastSuccessAt.Equal(*after.LastSuccessAt), seen, fresh.Version, current.Version, after.Version)
			if !equalTelemetry(after) || after.Version != current.Version+1 || after.BookSourceName != "new" {
				t.Error("persisted config edit overwrote current telemetry or lost the configuration change")
			}
			var header map[string]string
			_, encrypted, _ := rawHeader(t, tx, src.ID)
			if !encrypted || json.Unmarshal(after.Header, &header) != nil || header["X-Fixture"] != "edited" {
				t.Error("header must still be encrypted at rest and readable through the repository")
			}
			if name == "Update" {
				if editor.Version != seen || !editor.UpdatedAt.Equal(updated) || editor.RespondTime != 1 || editor.FailureCount != 0 {
					t.Error("Update mutated the input model")
				}
			} else if !equalTelemetry(editor) || editor.Version != after.Version || !editor.UpdatedAt.Equal(after.UpdatedAt) {
				t.Error("UpdateVersioned must return persisted version, timestamp and current telemetry")
			}
		})
	}
}
