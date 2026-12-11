package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"yreader/backend/internal/repository"
)

func TestOPT03JobResultPreservesNumbers(t *testing.T) {
	for _, test := range []struct {
		name, input, want string
	}{
		{"object-exact-nested-values", `{"chapter_id":9007199254740993,"nested":{"decimal":0.1234567890123456789,"count":17},"list":[9007199254740995,false,null]}`, `{"chapter_id":9007199254740993,"list":[9007199254740995,false,null],"nested":{"count":17,"decimal":0.1234567890123456789}}`},
		{"same-small-count", `{"ok":3}`, `{"ok":3}`},
		{"empty-object", `{}`, `{}`},
		{"nullable-result", `null`, `null`},
		{"non-object", `[1]`, "null"},
		{"invalid-or-trailing-json", `{}{}`, "null"},
		{"missing", "", "null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := json.RawMessage(test.input)
			job := &repository.Job{Type: "toc_refresh", Status: "succeeded", Result: &raw}
			recorder := httptest.NewRecorder()
			writeJSON(recorder, http.StatusOK, toAPIJob(job))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status %d", recorder.Code)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if got := string(body["result"]); got != test.want {
				t.Fatalf("result = %s; want %s", got, test.want)
			}
		})
	}
}
