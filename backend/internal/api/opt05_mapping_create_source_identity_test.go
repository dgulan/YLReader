//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func TestOPT05MappingCreateSourceIdentity(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, username, password := seedUser(t, pool)
	token := login(t, base, username, password)
	active := seedSource(t, pool, uid, "https://active.fixture.invalid", "{}")
	standby := seedSource(t, pool, uid, "https://source.fixture.invalid/root?setting=synthetic", "{}")
	const label = "备用阅读源"
	execWave14(t, pool, "UPDATE book_sources SET book_source_name=$1 WHERE id=$2", label, standby)
	status, book := createBook(t, base, token, "换源标识对照", active, "https://active.fixture.invalid/book")
	if status != http.StatusCreated {
		t.Fatalf("seed book: %d", status)
	}
	path := base + "/books/" + book.ID.String() + "/mappings"
	const candidate = "https://mirror.fixture.invalid/book"
	body := mustJSON(t, map[string]any{"source_id": standby, "book_url": candidate, "toc_url": candidate + "/toc"})
	status, raw := doJSON(t, http.MethodPost, path, token, body)
	var created api.BookSourceMapping
	if err := json.Unmarshal(raw, &created); err != nil || status != 201 || created.Id == uuid.Nil || created.SourceId != standby || created.BookUrl != candidate || created.TocUrl == nil || *created.TocUrl != candidate+"/toc" || string(created.SyncStatus) != "pending" {
		t.Fatalf("create mapping shape: HTTP=%d parse=%v body=%s", status, err, raw)
	}
	t.Run("response_matches_stored_source", func(t *testing.T) {
		status, listed := doJSON(t, http.MethodGet, path, token, nil)
		var items []api.BookSourceMapping
		if err := json.Unmarshal(listed, &items); err != nil || status != 200 || len(items) != 2 {
			t.Fatalf("list mappings HTTP=%d parse=%v body=%s", status, err, listed)
		}
		value := func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		}
		for _, item := range items {
			if item.Id != created.Id {
				continue
			}
			if value(item.SourceName) != label || value(item.SourceHost) != "source.fixture.invalid" {
				t.Fatalf("bad GET precondition: %s", listed)
			}
			if value(created.SourceName) != value(item.SourceName) || value(created.SourceHost) != value(item.SourceHost) || strings.Contains(string(raw), "setting=synthetic") {
				t.Fatalf("MAPPING_CREATE_IDENTITY: POST name=%q host=%q, GET name=%q host=%q", value(created.SourceName), value(created.SourceHost), value(item.SourceName), value(item.SourceHost))
			}
			return
		}
		t.Fatal("created mapping missing from list")
	})
	t.Run("duplicate_keeps_contract", func(t *testing.T) {
		if st, b := doJSON(t, http.MethodPost, path, token, body); st != http.StatusConflict {
			t.Fatalf("duplicate HTTP=%d body=%s", st, b)
		}
	})
	t.Run("active_source_unchanged", func(t *testing.T) {
		if got := dbString(t, pool, "SELECT active_source_id::text FROM books WHERE id=$1", book.ID); got != active.String() {
			t.Fatalf("active changed: %s", got)
		}
	})
}
