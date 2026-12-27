package api

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"yreader/backend/internal/service"
)

// SearchBooks aggregates source results until the request is canceled.
func (s *Server) SearchBooks(w http.ResponseWriter, r *http.Request, params SearchBooksParams) {
	uid := userIDFrom(r.Context())

	var ids []uuid.UUID
	if params.SourceIds != nil {
		ids = *params.SourceIds
	}
	page, pageSize := 1, 20
	if params.Page != nil {
		page = *params.Page
	}
	if params.PageSize != nil {
		pageSize = *params.PageSize
	}

	var onGroup func(service.GroupResult)
	var onProbe func(int)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := acceptsNDJSON(r.Header.Values("Accept"))
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	writeEvent := func(event searchEvent) {
		if ctx.Err() != nil {
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("X-Accel-Buffering", "no")
		w.Header().Set("Cache-Control", "no-store")
		if err := encoder.Encode(event); err != nil {
			cancel()
			return
		}
		if err := controller.Flush(); err != nil {
			cancel()
		}
	}
	w.Header().Add("Vary", "Accept")
	if stream {
		onGroup = func(g service.GroupResult) {
			group := searchGroup(g)
			writeEvent(searchEvent{Type: "group", Group: &group})
		}
		if params.Scan != nil && *params.Scan {
			onProbe = func(searched int) { writeEvent(searchEvent{Type: "probe", Searched: searched}) }
		}
	}
	out, err := s.Search.SearchProgress(ctx, uid, params.Keyword, ids, page, pageSize, onGroup, onProbe)
	if err != nil {
		writeError(w, r, err)
		return
	}

	resp := SearchResponse{
		Keyword:  params.Keyword,
		Groups:   make([]SearchGroup, 0, len(out.Groups)),
		Failures: make([]SearchFailure, 0, len(out.Failures)),
	}
	for _, f := range out.Failures {
		code := searchFailureCode(f.Err)
		resp.Failures = append(resp.Failures, SearchFailure{
			SourceId: f.SourceID,
			Code:     code,
			Message:  sourceFailureMessage(f.Err, code),
		})
	}

	for _, g := range out.Groups {
		group := searchGroup(g)
		resp.Total += len(group.Items)
		resp.Groups = append(resp.Groups, group)
	}
	if stream {
		writeEvent(searchEvent{Type: "done", Result: &resp})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// Streaming is an explicit representation opt-in, never a wildcard default.
// Respect quality weights and the most specific JSON alternative.
func acceptsNDJSON(values []string) bool {
	nd, jsonQ, jsonSpecificity := -1.0, 0.0, -1
	for _, value := range values {
		start := 0
		quoted, escaped := false, false
		for i := 0; i <= len(value); i++ {
			if i < len(value) {
				c := value[i]
				if escaped {
					escaped = false
					continue
				}
				if quoted && c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					quoted = !quoted
					continue
				}
				if c != ',' || quoted {
					continue
				}
			}
			media, params, err := mime.ParseMediaType(strings.TrimSpace(value[start:i]))
			start = i + 1
			if err != nil {
				continue
			}
			q := 1.0
			if raw, ok := params["q"]; ok {
				q, err = strconv.ParseFloat(raw, 64)
				if err != nil || !(q >= 0 && q <= 1) {
					continue
				}
			}
			if strings.EqualFold(media, "application/x-ndjson") {
				nd = max(nd, q)
				continue
			}
			specificity := -1
			switch strings.ToLower(media) {
			case "application/json":
				specificity = 2
			case "application/*":
				specificity = 1
			case "*/*":
				specificity = 0
			}
			if specificity >= 0 && (specificity > jsonSpecificity || specificity == jsonSpecificity && q > jsonQ) {
				jsonQ, jsonSpecificity = q, specificity
			}
		}
	}
	return nd > 0 && nd >= jsonQ
}

func searchFailureCode(err error) string {
	switch {
	case errors.Is(err, service.ErrSourceNotFound):
		return string(ErrorCodeNotFound)
	case errors.Is(err, service.ErrSourceDisabled):
		return string(ErrorCodeSourceDisabled)
	case errors.Is(err, context.DeadlineExceeded):
		return "source_timeout"
	default:
		_, code := mapErrorToCode(err)
		return code
	}
}

type searchEvent struct {
	Type     string          `json:"type"`
	Group    *SearchGroup    `json:"group,omitempty"`
	Result   *SearchResponse `json:"result,omitempty"`
	Searched int             `json:"searched,omitempty"`
}

func searchGroup(g service.GroupResult) SearchGroup {
	group := SearchGroup{
		SourceId:   g.SourceID,
		SourceName: g.SourceName,
		SourceHost: sourceHostname(g.SourceURL),
		Items:      make([]SearchBook, 0, len(g.Items)),
		ElapsedMs:  &g.ElapsedMs,
	}
	for _, it := range g.Items {
		group.Items = append(group.Items, SearchBook{
			Name:          it.Name,
			Author:        optString(it.Author),
			BookUrl:       it.BookURL,
			TocUrl:        optString(it.TOCURL),
			CoverUrl:      optString(it.CoverURL),
			Intro:         optString(it.Intro),
			Kind:          optString(it.Kind),
			LatestChapter: optString(it.LatestChapter),
			WordCount:     it.WordCount,
			SourceId:      g.SourceID,
		})
	}
	return group
}

func sourceHostname(rawURL string) *string {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil
	}
	return optString(parsed.Hostname())
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
