package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"yreader/backend/internal/engine/fetcher"
)

const maxSourceHeaderValueBytes = 8192

// parseSourceHeaders parses BookSource.Header JSON into a sanitized http.Header.
// Only safe outbound headers are permitted; control characters and hop-by-hop/host
// headers are dropped to prevent header injection or request smuggling.
func parseSourceHeaders(raw json.RawMessage) http.Header {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return nil
	}
	out := make(http.Header)
	for k, v := range obj {
		str, ok := v.(string)
		if !ok {
			continue
		}
		if !isSafeHeaderName(k) || !isSafeHeaderValue(str) {
			continue
		}
		canonical := http.CanonicalHeaderKey(strings.TrimSpace(k))
		if !isAllowedSourceHeader(canonical) {
			continue
		}
		out.Set(canonical, str)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mergeHeaders merges base source headers with per-request override headers.
// Override headers take precedence over base headers with the same canonical name.
func mergeHeaders(base, override http.Header) http.Header {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(http.Header, len(base)+len(override))
	for k, vs := range base {
		out[k] = append([]string(nil), vs...)
	}
	for k, vs := range override {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

func isSafeHeaderName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 128 {
		return false
	}
	return !strings.ContainsAny(trimmed, "\r\n\x00: \t")
}

func isSafeHeaderValue(val string) bool {
	if len(val) > maxSourceHeaderValueBytes {
		return false
	}
	return !strings.ContainsAny(val, "\r\n\x00")
}

func isAllowedSourceHeader(canonical string) bool {
	switch canonical {
	case "User-Agent", "Accept", "Accept-Language", "Referer", "Origin", "Cookie", "Authorization":
		return true
	}
	return strings.HasPrefix(canonical, "X-")
}

// scopeHeadersForTarget limits source metadata to its configured origin.
// The redirect path applies the same restriction to subsequent requests.
func scopeHeadersForTarget(originURL, targetURL string, headers http.Header) http.Header {
	if len(headers) == 0 {
		return nil
	}
	if fetcher.SameMetadataOrigin(originURL, targetURL) {
		return headers
	}
	out := headers.Clone()
	fetcher.RemoveUnscopedMetadata(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

type scriptHeadersKey struct{}

type scriptHeaders struct {
	origin string
	header http.Header
}

// withScriptHeaders carries the configured source headers to java.ajax/get/post.
// They stay in the parent process and are never exposed to the script itself.
func withScriptHeaders(ctx context.Context, origin string, header http.Header) context.Context {
	return context.WithValue(ctx, scriptHeadersKey{}, scriptHeaders{origin: origin, header: header})
}

// ScriptRequestHeaders returns the headers for one request issued by a source
// script. Credentials remain limited to the source origin, exactly as they are
// for requests the engine issues itself, and a body gets a default Content-Type.
func ScriptRequestHeaders(ctx context.Context, targetURL string, body []byte) http.Header {
	source, _ := ctx.Value(scriptHeadersKey{}).(scriptHeaders)
	header := scopeHeadersForTarget(source.origin, targetURL, source.header)
	if len(body) == 0 {
		return header
	}
	contentType := "application/x-www-form-urlencoded"
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed) {
		contentType = "application/json; charset=utf-8"
	}
	return mergeHeaders(header, http.Header{"Content-Type": {contentType}})
}
