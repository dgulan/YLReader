//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOpt06ShelfAddReturnsCommittedCoverVersion(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	user, username, password := seedUser(t, pool)
	token := login(t, base, username, password)
	s1 := seedSource(t, pool, user, "https://first.example", `{}`)
	s2 := seedSource(t, pool, user, "https://second.example", `{}`)
	type book struct {
		ID           uuid.UUID `json:"id"`
		Version      int       `json:"version"`
		UpdatedAt    time.Time `json:"updated_at"`
		CoverURL     string    `json:"cover_url"`
		ActiveSource uuid.UUID `json:"active_source_id"`
	}
	read := func(t *testing.T, status, want int, raw []byte) book {
		t.Helper()
		if status != want {
			t.Fatalf("status %d, want %d: %s", status, want, raw)
		}
		var b book
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	add := func(t *testing.T, name string, source uuid.UUID, target, cover string, want int) book {
		t.Helper()
		body := map[string]any{"name": name, "author": "Reviewer", "source_id": source, "book_url": target}
		if cover != "" {
			body["cover_url"] = cover
		}
		status, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, body))
		return read(t, status, want, raw)
	}
	const oneURL = "https://first.example/novel"
	const twoURL = "https://second.example/novel"
	const newCover = "https://second.example/new.jpg"
	for _, tc := range []struct{ name, initial, incoming, want string }{
		{"backfill", "", newCover, newCover},
		{"preserve_existing", "https://first.example/original.jpg", newCover, "https://first.example/original.jpg"},
		{"no_cover", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			title := "书架封面_" + tc.name
			initial := add(t, title, s1, oneURL, tc.initial, http.StatusCreated)
			got := add(t, title, s2, twoURL, tc.incoming, http.StatusOK)
			url := base + "/books/" + initial.ID.String()
			status, raw := doJSON(t, http.MethodGet, url, token, nil)
			saved := read(t, status, http.StatusOK, raw)
			if got.ID != initial.ID || got.ActiveSource != s1 || got.CoverURL != tc.want || saved.CoverURL != tc.want {
				t.Fatalf("returned=%+v stored=%+v want same book, first source and %q", got, saved, tc.want)
			}
			if tc.name == "backfill" && saved.Version != initial.Version+1 {
				t.Fatalf("unchanged version protection required: create=%d saved=%d", initial.Version, saved.Version)
			}
			if tc.name != "backfill" && saved.Version != initial.Version {
				t.Fatalf("control unexpectedly bumped version: create=%d saved=%d", initial.Version, saved.Version)
			}
			if got.Version != saved.Version || !got.UpdatedAt.Equal(saved.UpdatedAt) {
				t.Errorf("duplicate add returned stale snapshot: version=%d updated=%s; stored version=%d updated=%s", got.Version, got.UpdatedAt, saved.Version, saved.UpdatedAt)
			}
			patched, body := doJSON(t, http.MethodPatch, url, token, mustJSON(t, map[string]any{"version": got.Version, "status": "completed"}))
			if patched != http.StatusOK || !strings.Contains(string(body), `"status":"completed"`) {
				t.Errorf("immediate edit with returned version: status=%d body=%s", patched, body)
			}
		})
	}
}
