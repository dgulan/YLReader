package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const maxJSONBody = 1 << 20 // 1 MiB，JSON 请求体上限

// decodeJSON 解析请求体 JSON，限制大小。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, required ...string) error {
	return decodeBody(http.MaxBytesReader(w, r.Body, maxJSONBody), v, required...)
}

func decodeBody(body io.Reader, v any, required ...string) error {
	decoder := json.NewDecoder(body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("invalid trailing JSON")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("expected JSON object")
	}
	for _, key := range required {
		value, ok := fields[key]
		if !ok || string(value) == "null" {
			return errors.New("missing required field")
		}
	}
	return json.Unmarshal(raw, v)
}
