//go:build integration

package repository

import (
	"encoding/json"
	"testing"

	"yreader/backend/internal/repository/testutil"
)

// This characterizes the current import contract; changing it requires a
// separate decision from the configuration edit fix.
func TestWave13LegadoOverwriteRespondTime(t *testing.T) {
	for _, tc := range []struct {
		name, fragment string
		want           int32
	}{
		{"absent", "", 0},
		{"explicit zero", `,"respondTime":0`, 0},
		{"null", `,"respondTime":null`, 0},
		{"invalid value", `,"respondTime":"invalid"`, 0},
		{"positive", `,"respondTime":47`, 47},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool := testutil.TestPool(t)
			tx := testutil.BeginTx(t, pool)
			user := mustSeedUser(t, tx)
			repo := NewSourceRepository()
			src := &BookSource{UserID: user, BookSourceURL: "https://fixture.invalid/import", BookSourceName: "initial", RespondTime: 34}
			if err := repo.Create(ctx, tx, src); err != nil {
				t.Fatal(err)
			}
			raw := json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/import","bookSourceName":"imported"` + tc.fragment + `}`)
			parsed, err := parseSource(raw, user)
			if err != nil {
				t.Fatal(err)
			}
			report, err := NewImportExportRepository().Import(ctx, tx, user, []json.RawMessage{raw}, ImportOptions{Overwrite: "update"})
			if err != nil || report.Updated != 1 || len(report.IDs) != 1 || report.IDs[0] != src.ID {
				t.Fatalf("overwrite import: %+v err=%v", report, err)
			}
			got, err := repo.Get(ctx, tx, user, src.ID)
			if err != nil || got.RespondTime != tc.want || parsed.RespondTime != tc.want || got.BookSourceName != "imported" {
				t.Fatalf("parsed=%d stored=%+v want respond=%d err=%v", parsed.RespondTime, got, tc.want, err)
			}
			t.Logf("seeded=34 parsed=%d stored=%d same_id=true", parsed.RespondTime, got.RespondTime)
		})
	}
}
