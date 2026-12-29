package api

import (
	"errors"
	"net/http"

	"yreader/backend/internal/service"
)

// SwitchSource 处理 POST /books/{bookId}/switch-source（dry_run 时整体回滚）。
func (s *Server) SwitchSource(w http.ResponseWriter, r *http.Request, bookId BookId) {
	uid := userIDFrom(r.Context())
	var req SwitchSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	var expectedVersion []int64
	if req.ExpectedProgressVersion != nil {
		if *req.ExpectedProgressVersion < 1 {
			writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
			return
		}
		expectedVersion = []int64{int64(*req.ExpectedProgressVersion)}
	}
	dryRun := req.DryRun != nil && *req.DryRun
	res, err := s.Mapping.Switch(r.Context(), uid, bookId, req.SourceId, req.BookUrl, dryRun, expectedVersion...)
	if err != nil {
		var conflict *service.ProgressConflictError
		if errors.As(err, &conflict) {
			details := map[string]any{}
			if conflict.Current != nil {
				details["current"] = toAPIProgress(conflict.Current)
			}
			resp := ErrorResponse{Error: Error{
				Code:    ErrorCodeProgressConflict,
				Message: messageForCode(string(ErrorCodeProgressConflict)),
				Details: &details,
			}}
			if id := requestIDFrom(r.Context()); id != "" {
				resp.Error.RequestId = &id
			}
			writeJSON(w, http.StatusConflict, resp)
			return
		}
		writeError(w, r, err)
		return
	}
	offset, total, title := int(res.CharOffset), res.TotalChapters, res.ChapterTitle
	out := SwitchSourceResult{
		CharOffset: &offset, TotalChapters: &total, ChapterTitle: &title,
		BookId:       res.BookID,
		SourceId:     res.SourceID,
		Strategy:     SwitchSourceResultStrategy(res.Strategy),
		Confidence:   res.Confidence,
		ChapterIndex: int(res.ChapterIndex),
		ChapterRatio: res.ChapterRatio,
		DryRun:       res.DryRun,
	}
	writeJSON(w, http.StatusOK, out)
}
