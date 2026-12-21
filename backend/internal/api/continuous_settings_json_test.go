//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/engine/fetcher"
)

func TestContinuousSettingsLosslessNumbers(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("settings must not fetch a source")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	user, username, password := seedUser(t, pool)
	token := login(t, base, username, password)
	const integer = "9007199254740993"
	const fraction = "0.1234567890123456789"
	check := func(t *testing.T, got []byte) {
		t.Helper()
		var decoded struct {
			Count json.Number       `json:"reader.counter"`
			Mixed []json.RawMessage `json:"reader.options"`
			Mode  string            `json:"reader.mode"`
		}
		if err := json.Unmarshal(got, &decoded); err != nil {
			t.Fatal(err)
		}
		if len(decoded.Mixed) != 3 || string(decoded.Mixed[1]) != "true" || string(decoded.Mixed[2]) != "\"纸色\"" || decoded.Mode != "warm" {
			t.Fatalf("ordinary settings changed: %s", got)
		}
		var nested struct {
			Ratio json.Number `json:"ratio"`
		}
		if err := json.Unmarshal(decoded.Mixed[0], &nested); err != nil {
			t.Fatal(err)
		}
		if decoded.Count.String() != integer || nested.Ratio.String() != fraction {
			t.Errorf("settings lost numeric precision: integer=%s fraction=%s", decoded.Count, nested.Ratio)
		}
	}
	status, data := doJSON(t, http.MethodPatch, base+"/settings", token, []byte(`{"reader.counter":`+integer+`,"reader.options":[{"ratio":`+fraction+`},true,"纸色"],"reader.mode":"warm"}`))
	if status != http.StatusOK {
		t.Fatalf("PATCH status %d: %s", status, data)
	}
	var savedInt, savedFraction string
	if err := pool.QueryRow(context.Background(), "SELECT a.value::text, b.value #>> '{0,ratio}' FROM app_settings a JOIN app_settings b ON a.user_id=b.user_id WHERE a.user_id=$1 AND a.key='reader.counter' AND b.key='reader.options'", user).Scan(&savedInt, &savedFraction); err != nil {
		t.Fatal(err)
	}
	if savedInt != integer || savedFraction != fraction {
		t.Fatalf("database did not preserve exact numeric values: %q, %q", savedInt, savedFraction)
	}
	t.Logf("separate pool read after PATCH commit: integer=%s fraction=%s", savedInt, savedFraction)
	t.Run("patch-response", func(t *testing.T) { check(t, data) })
	t.Run("get-response", func(t *testing.T) {
		status, data := doJSON(t, http.MethodGet, base+"/settings", token, nil)
		if status != http.StatusOK {
			t.Fatalf("GET status %d: %s", status, data)
		}
		check(t, data)
	})
}
