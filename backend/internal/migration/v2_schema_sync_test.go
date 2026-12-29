package migration

import (
	"os"
	"strings"
	"testing"
)

func TestV2BaselineMatchesAuthoritativeSchema(t *testing.T) {
	data, err := os.ReadFile("../../../docs/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(string(data), "\r\n", "\n")
	want := strings.ReplaceAll(v2Baseline, "\r\n", "\n")
	if got != want {
		t.Fatal("docs/schema.sql drifted from backend/internal/migration/v2_001_initial.sql")
	}
}

func TestV2PrefixRejectsUnknownOrAlteredLedger(t *testing.T) {
	steps := v2Steps()
	if len(steps) == 0 {
		t.Fatal("expected at least one v2 migration step")
	}
	e := steps[0].entry(0)
	if err := v2Prefix([]Entry{e}, steps); err != nil {
		t.Fatalf("expected valid baseline entry to pass: %v", err)
	}
	badChecksum := e
	badChecksum.Checksum = "bad"
	if err := v2Prefix([]Entry{badChecksum}, steps); err == nil {
		t.Fatal("accepted checksum drift")
	}
	badVersion := e
	badVersion.Version = 2
	if err := v2Prefix([]Entry{badVersion}, steps); err == nil {
		t.Fatal("accepted version mismatch")
	}
	if err := v2Prefix([]Entry{e, e}, steps); err == nil {
		t.Fatal("accepted duplicate or oversized ledger")
	}
}
