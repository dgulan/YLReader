package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

type searchRequest struct {
	url, method, body, charset string
	header                     http.Header
}

// findSearchOptionsStart recognizes only an options delimiter outside templates.
func findSearchOptionsStart(raw string) int {
	for i := 0; i < len(raw); i++ {
		if strings.HasPrefix(raw[i:], "{{") {
			end := strings.Index(raw[i+2:], "}}")
			if end < 0 {
				return -1
			}
			i += end + 3
			continue
		}
		if raw[i] != ',' {
			continue
		}
		j := i + 1
		for j < len(raw) && strings.ContainsRune(" \t\r\n\f", rune(raw[j])) {
			j++
		}
		if j < len(raw) && raw[j] == '{' && (j+1 == len(raw) || raw[j+1] != '{') {
			return i
		}
	}
	return -1
}

var searchJSStart = regexp.MustCompile(`(?i)<js>|@js:`)
var searchJSEnd = regexp.MustCompile(`(?i)</js>`)

func requestOptionError() error {
	return fmt.Errorf("%w: unsupported search request options", sandbox.ErrUnsupportedRule)
}

var errSearchKeywordEncoding = fmt.Errorf("%w: keyword cannot be represented in source charset", repository.ErrInvalidArgument)

// optionObject rejects duplicate keys and trailing JSON rather than accepting
// whichever security-relevant method/header appeared last.
func optionObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, requestOptionError()
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, requestOptionError()
		}
		if _, exists := out[key]; exists {
			return nil, requestOptionError()
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, requestOptionError()
		}
		out[key] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, requestOptionError()
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, requestOptionError()
	}
	return out, nil
}

// normalizeSearchOptions accepts single-quoted strings alongside JSON strings.
// The result still passes the strict object parser and option allowlist.
func normalizeSearchOptions(raw string) (string, error) {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quote == 0 {
			if c == '\'' || c == '"' {
				quote = c
				c = '"'
			}
			out.WriteByte(c)
			continue
		}
		if c == quote {
			quote = 0
			out.WriteByte('"')
			continue
		}
		if c == '\\' {
			i++
			if i == len(raw) {
				return "", requestOptionError()
			}
			if quote == '\'' && raw[i] == '\'' {
				out.WriteByte('\'')
				continue
			}
			out.WriteByte(c)
			out.WriteByte(raw[i])
			continue
		}
		if quote == '\'' && c == '"' {
			out.WriteByte('\\')
		}
		out.WriteByte(c)
	}
	if quote != 0 {
		return "", requestOptionError()
	}
	return out.String(), nil
}

func parseSearchRequest(raw, keyword string, page int) (searchRequest, error) {
	return parseSearchRequestMode(raw, keyword, page, true)
}

func parseSearchRequestMode(raw, keyword string, page int, appendDefaults bool) (searchRequest, error) {
	r := searchRequest{method: http.MethodGet}
	if len(raw) > 64<<10 || !utf8.ValidString(raw) {
		return r, requestOptionError()
	}
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "<js>") || strings.HasPrefix(lower, "@js:") {
		return r, requestOptionError()
	}
	target, options, err := searchRequestParts(raw)
	if err != nil {
		return r, err
	}
	return buildSearchRequestParts(target, options, keyword, page, appendDefaults)
}

// Only parse a serialized options object at the boundary where its origin is
// known. Callers must not concatenate author source and evaluated data.
func searchRequestParts(raw string) (string, map[string]json.RawMessage, error) {
	loc := findSearchOptionsStart(raw)
	if loc < 0 {
		return strings.TrimSpace(raw), nil, nil
	}
	options, err := decodeSearchOptions(raw[loc+1:])
	return strings.TrimSpace(raw[:loc]), options, err
}

func decodeSearchOptions(raw string) (map[string]json.RawMessage, error) {
	normalized, err := normalizeSearchOptions(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	return optionObject([]byte(normalized))
}

func buildSearchRequestParts(target string, options map[string]json.RawMessage, keyword string, page int, appendDefaults bool) (searchRequest, error) {
	r := searchRequest{method: http.MethodGet}
	if options != nil {
		for key, value := range options {
			if key == "headers" {
				headers, err := optionObject(value)
				if err != nil {
					return r, err
				}
				r.header = make(http.Header)
				seen := map[string]bool{}
				for name, encoded := range headers {
					canonical := http.CanonicalHeaderKey(name)
					if seen[canonical] {
						return r, requestOptionError()
					}
					seen[canonical] = true
					var text string
					if json.Unmarshal(encoded, &text) != nil || bytes.Equal(bytes.TrimSpace(encoded), []byte("null")) || len(text) > 4096 || strings.ContainsAny(text, "\r\n") {
						return r, requestOptionError()
					}
					if text == "" {
						continue
					}
					if canonical != "User-Agent" && canonical != "Accept" && canonical != "Content-Type" {
						return r, requestOptionError()
					}
					r.header.Set(canonical, text)
				}
				continue
			}
			var text string
			if json.Unmarshal(value, &text) != nil || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return r, requestOptionError()
			}
			switch key {
			case "method":
				r.method = strings.ToUpper(strings.TrimSpace(text))
			case "body":
				r.body = text
			case "charset":
				r.charset = normalizeSearchCharset(text)
				if r.charset == "" && strings.TrimSpace(text) != "" {
					return r, requestOptionError()
				}
			default:
				return r, requestOptionError()
			}
		}
	}
	targetLower := strings.ToLower(target)
	if strings.Contains(targetLower, "<js>") || strings.Contains(targetLower, "</js>") || strings.Contains(targetLower, "@js:") {
		return r, requestOptionError()
	}
	if target == "" || (r.method != http.MethodGet && r.method != http.MethodPost) || (r.method == http.MethodGet && r.body != "") {
		return r, requestOptionError()
	}
	if r.method == http.MethodPost {
		if r.header == nil {
			r.header = make(http.Header)
		}
		contentType := r.header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/x-www-form-urlencoded"
			if r.charset != "" && r.charset != "utf-8" {
				contentType += "; charset=" + r.charset
			}
		}
		media, params, err := mime.ParseMediaType(contentType)
		if err != nil || media != "application/x-www-form-urlencoded" {
			return r, requestOptionError()
		}
		for key, value := range params {
			want := r.charset
			if want == "" {
				want = "utf-8"
			}
			if key != "charset" || normalizeSearchCharset(value) != want {
				return r, requestOptionError()
			}
		}
		r.header.Set("Content-Type", contentType)
	}
	encodedKeyword := keyword
	switch r.charset {
	case "gbk", "gb2312", "gb18030":
		codec := simplifiedchinese.GBK
		if r.charset == "gb18030" {
			codec = simplifiedchinese.GB18030
		}
		encoded, err := codec.NewEncoder().String(keyword)
		if err != nil {
			// x/text encoders expose repertoire errors through Replacement.
			var repertoire interface{ Replacement() byte }
			if errors.As(err, &repertoire) {
				return r, errSearchKeywordEncoding
			}
			return r, requestOptionError()
		}
		encodedKeyword = encoded
	}
	encodedQuery := url.QueryEscape(encodedKeyword)
	pageValue := strconv.Itoa(page)
	if r.method == http.MethodGet {
		r.url = expandSearchTarget(target, encodedQuery, pageValue)
		if appendDefaults && !strings.Contains(target, "{{key}}") && !strings.Contains(target, "{{page}}") {
			r.url = expandSearchURL(target, encodedKeyword, page)
		}
	} else {
		r.url = expandSearchTarget(target, encodedQuery, pageValue)
		r.body = strings.NewReplacer("{{key}}", encodedQuery, "{{page}}", pageValue).Replace(r.body)
		if len(r.body) > 64<<10 {
			return r, requestOptionError()
		}
	}
	return r, nil
}

// Expand the fixed template before URL validation. Space in a URI path is
// %20; only a query or form interprets '+' as space. Keep existing escapes
// and the previous authority, query and fragment handling unchanged.
func expandSearchTarget(target, encodedQuery, page string) string {
	if !strings.Contains(target, "{{key}}") {
		return strings.ReplaceAll(target, "{{page}}", page)
	}
	query := strings.NewReplacer("{{key}}", encodedQuery, "{{page}}", page)
	start, end := 0, len(target)
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		end = i
	}
	lower := strings.ToLower(target[:end])
	authority := 0
	switch {
	case strings.HasPrefix(lower, "https://"):
		authority = len("https://")
	case strings.HasPrefix(lower, "http://"):
		authority = len("http://")
	case strings.HasPrefix(lower, "//"):
		authority = 2
	}
	if authority != 0 {
		start = end
		if i := strings.IndexByte(target[authority:end], '/'); i >= 0 {
			start = authority + i
		}
	}
	path := strings.NewReplacer("{{key}}", strings.ReplaceAll(encodedQuery, "+", "%20"), "{{page}}", page)
	return query.Replace(target[:start]) + path.Replace(target[start:end]) + query.Replace(target[end:])
}

func normalizeSearchCharset(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "utf8", "utf-8":
		return "utf-8"
	case "gbk":
		return "gbk"
	case "gb2312":
		return "gb2312"
	case "gb18030":
		return "gb18030"
	default:
		return ""
	}
}

// buildSearchRequest only evaluates the script supplied by the source rule.
// User input is passed as data, never interpolated into JavaScript source.
func (s *SearchService) buildSearchRequest(ctx context.Context, base, raw, keyword string, page int) (searchRequest, error) {
	if len(raw) > 64<<10 || !utf8.ValidString(raw) {
		return searchRequest{}, requestOptionError()
	}
	marker := searchJSStart.FindStringIndex(raw)
	options := findSearchOptionsStart(raw)
	if marker == nil || (options >= 0 && options < marker[0]) {
		return parseSearchRequest(raw, keyword, page)
	}
	prefix, script := raw[:marker[0]], raw[marker[1]:]
	var authorOptions map[string]json.RawMessage
	if strings.EqualFold(raw[marker[0]:marker[1]], "<js>") {
		end := searchJSEnd.FindStringIndex(script)
		if end == nil {
			return searchRequest{}, requestOptionError()
		}
		suffix := strings.TrimSpace(script[end[1]:])
		if suffix != "" {
			start := findSearchOptionsStart(suffix)
			if start != 0 {
				return searchRequest{}, requestOptionError()
			}
			var err error
			authorOptions, err = decodeSearchOptions(suffix[1:])
			if err != nil {
				return searchRequest{}, err
			}
		}
		script = script[:end[0]]
	}
	if s.sb == nil || strings.TrimSpace(script) == "" {
		return searchRequest{}, requestOptionError()
	}
	output, err := s.sb.Eval(ctx, script, map[string]any{"key": keyword, "page": page, "baseUrl": base, "result": strings.TrimSpace(prefix)})
	if err != nil {
		return searchRequest{}, err
	}
	return buildEvaluatedSearchRequest(output, authorOptions, keyword, page)
}

// dynamicPostBody is an opt-in in the fixed, out-of-script author suffix.
// Only POST and a body string may be returned as options in that mode. Method
// authority, encoding and headers never come from the evaluated result.
func buildEvaluatedSearchRequest(output string, author map[string]json.RawMessage, keyword string, page int) (searchRequest, error) {
	if len(output) > 64<<10 || !utf8.ValidString(output) {
		return searchRequest{}, requestOptionError()
	}
	target, returned, err := searchRequestParts(output)
	if err != nil {
		return searchRequest{}, err
	}
	optIn, opted := author["dynamicPostBody"]
	if !opted {
		if returned != nil {
			return searchRequest{}, fmt.Errorf("%w: dynamic search options require an author-declared dynamicPostBody suffix; use a fixed author suffix for fixed options", sandbox.ErrUnsupportedRule)
		}
		return buildSearchRequestParts(target, author, keyword, page, false)
	}

	if string(optIn) != "true" || author["method"] != nil || author["body"] != nil ||
		len(returned) != 2 || returned["method"] == nil || returned["body"] == nil {
		return searchRequest{}, requestOptionError()
	}
	var method string
	if json.Unmarshal(returned["method"], &method) != nil || !strings.EqualFold(strings.TrimSpace(method), http.MethodPost) {
		return searchRequest{}, requestOptionError()
	}
	options := make(map[string]json.RawMessage, len(author)+1)
	for k, v := range author {
		if k != "dynamicPostBody" {
			options[k] = v
		}
	}
	options["method"] = json.RawMessage(`"POST"`)
	options["body"] = returned["body"]
	return buildSearchRequestParts(target, options, keyword, page, false)
}
