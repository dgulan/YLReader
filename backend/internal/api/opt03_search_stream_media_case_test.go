//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/engine/fetcher"
)

func TestOPT03SearchStreamMediaTypeCase(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("search with no sources must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct {
		name, accept string
		stream       bool
	}{
		{"lowercase", "application/x-ndjson", true}, {"mixed case", "Application/X-NDJSON", true},
		{"ordinary json", "application/json", false}, {"rejected stream", "application/x-ndjson;q=0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/search?keyword=chapter", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", tc.accept)
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status=%d", resp.StatusCode)
			}
			if !strings.Contains(resp.Header.Get("Vary"), "Accept") {
				t.Fatalf("missing Accept variation: %v", resp.Header)
			}
			if tc.stream {
				if resp.Header.Get("Content-Type") != "application/x-ndjson" {
					t.Fatalf("unexpected stream media type: %q", resp.Header.Get("Content-Type"))
				}
				var event struct {
					Type   string
					Result *struct{ Total int }
				}
				d := json.NewDecoder(resp.Body)
				if err := d.Decode(&event); err != nil || event.Type != "done" || event.Result == nil || event.Result.Total != 0 {
					t.Fatalf("event=%+v err=%v", event, err)
				}
				if err := d.Decode(&event); err != io.EOF {
					t.Fatalf("late event or unexpected read %v", err)
				}
			} else if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected ordinary media type: %q", resp.Header.Get("Content-Type"))
			}
		})
	}
}
