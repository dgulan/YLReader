package api

import (
	"math"
	"net/http"
	"strings"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

// SetChapterOverride 处理 POST /books/{bookId}/chapters/{chapterIndex}/override。
func (s *Server) SetChapterOverride(w http.ResponseWriter, r *http.Request, bookId BookId, chapterIndex int) {
	uid := userIDFrom(r.Context())
	if chapterIndex < 0 || chapterIndex > math.MaxInt32 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	var req ChapterOverrideCreate
	if err := decodeJSON(w, r, &req); err != nil || (req.ActiveChapterUrl != nil && strings.IndexByte(*req.ActiveChapterUrl, 0) >= 0) {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	var expectedIdentity service.ExpectedChapterIdentity
	if req.ActiveSourceId != nil {
		sid := *req.ActiveSourceId
		expectedIdentity.SourceID = &sid
	}
	if req.ActiveChapterUrl != nil {
		expectedIdentity.ChapterURL = *req.ActiveChapterUrl
	}
	ov, src, preview, err := s.Overrides.SetWithPreviewAndIdentity(r.Context(), uid, bookId, int32(chapterIndex), req.ChapterUrl, req.SourceId, expectedIdentity)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIOverride(ov, src, preview))
}

// DeleteChapterOverride 处理 DELETE .../override（幂等：无论是否存在都返回 204）。
func (s *Server) DeleteChapterOverride(w http.ResponseWriter, r *http.Request, bookId BookId, chapterIndex int) {
	uid := userIDFrom(r.Context())
	if chapterIndex < 0 || chapterIndex > math.MaxInt32 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	var revision string
	if values := r.Header.Values("X-YLReader-Override-Revision"); len(values) > 0 {
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" || len(values[0]) > 128 || strings.Contains(values[0], ",") {
			writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
			return
		}
		revision = values[0]
	}
	if err := s.Overrides.DeleteWithRevision(r.Context(), uid, bookId, int32(chapterIndex), revision); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// toAPIOverride 映射单章覆盖响应（含试抓正文前 512 Unicode 字符预览）。
func toAPIOverride(o *repository.ChapterSourceOverride, src *repository.BookSource, preview string) ChapterOverride {
	out := ChapterOverride{
		BookId:         o.BookID,
		ChapterIndex:   int(o.ChapterIndex),
		ChapterTitle:   o.ChapterTitle,
		ChapterUrl:     o.ChapterURL,
		ContentPreview: preview,
		CreatedAt:      o.CreatedAt,
		SourceId:       o.SourceID,
		SourceName:     src.BookSourceName,
		Status:         OverrideStatus(string(o.Status)),
		UpdatedAt:      o.UpdatedAt,
	}
	return out
}
