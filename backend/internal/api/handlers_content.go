package api

import (
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"yreader/backend/internal/api/browsercontract"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

// GetChapterContent 处理 GET /books/{bookId}/content（operationId getChapterContent）。
//
// M2c 边界：
//   - chapter_index / chapter_id 严格二选一；
//   - source_id 由 active/override 自动决定，显式传入一律 400；
//   - prefetch=true 返回 400，预热走独立的 cache 接口。
func (s *Server) GetChapterContent(w http.ResponseWriter, r *http.Request, bookId BookId, params GetChapterContentParams) {
	if params.SourceId != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if params.Prefetch != nil && *params.Prefetch {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if (params.ChapterIndex == nil) == (params.ChapterId == nil) {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if params.ChapterIndex != nil && *params.ChapterIndex < 0 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if params.ChapterId != nil && *params.ChapterId < 1 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}

	refresh := params.Refresh != nil && *params.Refresh
	view, err := s.Content.GetWithRefresh(r.Context(), userIDFrom(r.Context()), uuid.UUID(bookId), params.ChapterIndex, params.ChapterId, refresh)
	if err != nil {
		writeError(w, r, err)
		return
	}

	applied := make([]openapi_types.UUID, 0, len(view.AppliedReplaceRuleIDs))
	for _, id := range view.AppliedReplaceRuleIDs {
		applied = append(applied, openapi_types.UUID(id))
	}
	sourceID := openapi_types.UUID(view.SourceID)
	// trace_id 仅在经过抓取管线时存在；本地书必须显式输出 null。
	var traceID *string
	if view.TraceID != "" {
		t := view.TraceID
		traceID = &t
	}
	overridden := view.IsOverridden

	var prev, next *int
	if view.PrevChapterIndex != nil {
		v := int(*view.PrevChapterIndex)
		prev = &v
	}
	if view.NextChapterIndex != nil {
		v := int(*view.NextChapterIndex)
		next = &v
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, browsercontract.ChapterContent{
		SourceVersion:         positiveVersion(view.SourceVersion),
		Chapter:               contentChapter(view),
		Content:               view.Content,
		Cached:                view.Cached,
		WordCount:             view.WordCount,
		AppliedReplaceRuleIds: &applied,
		TraceId:               traceID,
		SourceId:              &sourceID,
		IsOverridden:          &overridden,
		PrevChapterIndex:      prev,
		NextChapterIndex:      next,
	})
}

// Keep the logical chapter URL and navigation on the active catalogue.
// Only an effective override shares the response's source version.
func contentChapter(v *service.ChapterContentView) browsercontract.Chapter {
	row := repository.TOCChapter{Chapter: *v.Chapter, IsOverridden: v.IsOverridden}
	if o := v.Override; o != nil {
		status := string(o.Status)
		row.OverrideStatus = &status
		row.OverrideID, row.OverrideUpdatedAt = &o.ID, &o.UpdatedAt
		row.OverrideURL = &o.ChapterURL
		row.OverrideSourceID = &o.SourceID
		if v.IsOverridden {
			row.OverrideSourceVersion = positiveVersion(v.SourceVersion)
		}
	}
	return toAPIChapter(&row)
}
