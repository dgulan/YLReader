package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

// GetProgress 处理 GET /books/{bookId}/progress（无记录返回 0 值 + version=1）。
func (s *Server) GetProgress(w http.ResponseWriter, r *http.Request, bookId BookId) {
	uid := userIDFrom(r.Context())
	p, err := s.Progress.Get(r.Context(), uid, bookId)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIProgress(p))
}

// UpdateProgress 处理 PUT /books/{bookId}/progress：If-Match 必需（428），
// 版本冲突返回 409 ProgressConflict（含 current/incoming）。
func (s *Server) UpdateProgress(w http.ResponseWriter, r *http.Request, bookId BookId, params UpdateProgressParams) {
	uid := userIDFrom(r.Context())
	var req ProgressUpdate
	if err := decodeJSON(w, r, &req, "chapter_index"); err != nil || req.ChapterIndex < 0 || req.ChapterIndex > math.MaxInt32 || (req.CharOffset != nil && (*req.CharOffset < 0 || *req.CharOffset > math.MaxInt32)) || (req.ChapterRatio != nil && (*req.ChapterRatio < 0 || *req.ChapterRatio > 1)) ||
		(req.ChapterTitle != nil && strings.IndexByte(*req.ChapterTitle, 0) >= 0) ||
		(req.NormalizedTitle != nil && strings.IndexByte(*req.NormalizedTitle, 0) >= 0) ||
		(req.ChapterUrl != nil && strings.IndexByte(*req.ChapterUrl, 0) >= 0) ||
		(req.DeviceId != nil && strings.IndexByte(*req.DeviceId, 0) >= 0) {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	raw := strings.TrimSpace(params.IfMatch)
	if raw == "" {
		writeErrorCode(w, r, http.StatusPreconditionRequired, "precondition_required")
		return
	}
	expected, perr := parseIfMatch(raw)
	if perr != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}

	entity := &repository.ReadingProgress{
		UserID:          uid,
		BookID:          bookId,
		ChapterIndex:    int32(req.ChapterIndex),
		CharOffset:      int32(intOrZero(req.CharOffset)),
		ClientUpdatedAt: time.Now().UTC(),
		DeviceID:        req.DeviceId,
	}
	if req.ChapterTitle != nil {
		entity.ChapterTitle = *req.ChapterTitle
	}
	if req.NormalizedTitle != nil {
		entity.NormalizedTitle = *req.NormalizedTitle
	}
	if req.ChapterRatio != nil {
		entity.ChapterRatio = *req.ChapterRatio
		entity.ProgressPercent = *req.ChapterRatio * 100
	}
	if req.ClientUpdatedAt != nil {
		entity.ClientUpdatedAt = *req.ClientUpdatedAt
	}

	var expectedIdentity service.ExpectedChapterIdentity
	if req.SourceId != nil {
		sid := *req.SourceId
		expectedIdentity.SourceID = &sid
	}
	if req.ChapterUrl != nil {
		expectedIdentity.ChapterURL = *req.ChapterUrl
	}

	updated, err := s.Progress.UpdateWithIdentity(r.Context(), uid, entity, expected, expectedIdentity)
	if err != nil {
		if errors.Is(err, repository.ErrVersionConflict) {
			cur, cerr := s.Progress.Get(r.Context(), uid, bookId)
			if cerr != nil {
				writeError(w, r, cerr)
				return
			}
			writeProgressConflict(w, r, cur, req)
			return
		}
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIProgress(updated))
}

// parseIfMatch follows the frozen quoted positive decimal version syntax.
func parseIfMatch(raw string) (int64, error) {
	if len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0, repository.ErrInvalidArgument
	}
	for _, c := range raw[1 : len(raw)-1] {
		if c < '0' || c > '9' {
			return 0, repository.ErrInvalidArgument
		}
	}
	value, err := strconv.ParseInt(raw[1:len(raw)-1], 10, 64)
	if err != nil || value < 1 {
		return 0, repository.ErrInvalidArgument
	}
	return value, nil
}

func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// writeProgressConflict 输出 409 ProgressConflict（含 current/incoming 双方进度）。
func writeProgressConflict(w http.ResponseWriter, r *http.Request, cur *repository.ReadingProgress, incoming ProgressUpdate) {
	var resp ProgressConflict
	resp.Error.Code = ProgressConflictErrorCode("progress_conflict")
	resp.Error.Message = messageForCode("progress_conflict")
	if id := requestIDFrom(r.Context()); id != "" {
		resp.Error.RequestId = &id
	}
	resp.Error.Details = &struct {
		Current  Progress       `json:"current"`
		Incoming ProgressUpdate `json:"incoming"`
	}{Current: toAPIProgress(cur), Incoming: incoming}
	writeJSON(w, http.StatusConflict, resp)
}
