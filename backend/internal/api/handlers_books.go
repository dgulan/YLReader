package api

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

// ListBooks 处理 GET /books（单查询 v_bookshelf 分页 + needs_source 三段式过滤）。
func (s *Server) ListBooks(w http.ResponseWriter, r *http.Request, params ListBooksParams) {
	uid := userIDFrom(r.Context())
	page, pageSize := 1, 20
	if params.Page != nil && *params.Page > 0 {
		page = *params.Page
	}
	if params.PageSize != nil && *params.PageSize > 0 {
		pageSize = *params.PageSize
	}
	if pageSize > 100 {
		pageSize = 100
	}
	f := repository.BookshelfFilter{
		Limit:       pageSize,
		Offset:      paginationOffset(page, pageSize),
		NeedsSource: params.NeedsSource,
	}
	if params.Q != nil {
		f.Query = strings.TrimSpace(*params.Q)
	}
	if params.Status != nil {
		switch status := ListBooksParamsStatus(strings.TrimSpace(string(*params.Status))); status {
		case "":
		case Unknown, Serializing, Completed, Paused:
			f.Status = string(status)
		default:
			writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
			return
		}
	}

	entries, total, err := s.Books.ShelfList(r.Context(), uid, f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items := make([]Book, 0, len(entries))
	for _, e := range entries {
		items = append(items, toAPIBookFromShelf(e))
	}
	totalPages := 0
	if pageSize > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	tp := totalPages
	writeJSON(w, http.StatusOK, BookPage{
		Items:      items,
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: &tp,
	})
}

// paginationOffset keeps unrepresentable offsets beyond the final page.
// The list handlers pass a positive page and page size.
func paginationOffset(page, pageSize int) int {
	if page-1 > math.MaxInt/pageSize {
		return math.MaxInt
	}
	return (page - 1) * pageSize
}

// AddBook 处理 POST /books（201 新建 / 200 已存在并追加备用源）。
func (s *Server) AddBook(w http.ResponseWriter, r *http.Request, _ AddBookParams) {
	uid := userIDFrom(r.Context())
	var req BookCreate
	if err := decodeJSON(w, r, &req); err != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	author := ""
	if req.Author != nil {
		author = *req.Author
	}
	book, status, err := s.Books.Create(r.Context(), uid, service.CreateBookInput{
		Name:     name,
		Author:   author,
		SourceID: req.SourceId,
		BookURL:  req.BookUrl,
		CoverURL: req.CoverUrl,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, status, toAPIBook(book, nil))
}

// GetBook 处理 GET /books/{bookId}（附当前进度）。
func (s *Server) GetBook(w http.ResponseWriter, r *http.Request, bookId BookId) {
	uid := userIDFrom(r.Context())
	book, prog, err := s.Books.Get(r.Context(), uid, bookId)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIBook(book, prog))
}

// UpdateBook 处理 PATCH /books/{bookId}（version 乐观锁；无 SET version）。
func (s *Server) UpdateBook(w http.ResponseWriter, r *http.Request, bookId BookId) {
	uid := userIDFrom(r.Context())
	var req BookUpdate
	if err := decodeJSON(w, r, &req, "version"); err != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if req.Version <= 0 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	if req.RefreshIntro != nil && *req.RefreshIntro {
		if req.Name != nil || req.Author != nil || req.CustomCoverUrl != nil || req.Intro != nil || req.Status != nil {
			writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
			return
		}
		book, progress, err := s.Books.RefreshIntro(r.Context(), uid, bookId, int64(req.Version))
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, toAPIBook(book, progress))
		return
	}
	patch := repository.BookPatch{
		Name:           req.Name,
		Author:         req.Author,
		CustomCoverURL: req.CustomCoverUrl,
		Intro:          req.Intro,
	}
	if req.Status != nil {
		st := repository.BookStatus(string(*req.Status))
		patch.Status = &st
	}
	book, err := s.Books.Update(r.Context(), uid, bookId, patch, int64(req.Version))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIBook(book, nil))
}

// DeleteBook 处理 DELETE /books/{bookId}（成功 204，不存在 404）。
func (s *Server) DeleteBook(w http.ResponseWriter, r *http.Request, bookId BookId) {
	uid := userIDFrom(r.Context())
	if err := s.Books.Delete(r.Context(), uid, bookId); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// toAPIBook 把 repository.Book 映射为 OpenAPI Book。
func toAPIBook(b *repository.Book, p *repository.ReadingProgress) Book {
	needs := b.BookType == repository.BookTypeOnline && b.ActiveSourceID == nil
	out := Book{
		Id:                 b.ID,
		Name:               b.Name,
		Author:             b.Author,
		BookType:           BookBookType(b.BookType),
		Status:             BookStatus(b.Status),
		CoverUrl:           b.CoverURL,
		CustomCoverUrl:     b.CustomCoverURL,
		Intro:              b.Intro,
		Kind:               b.Kind,
		ActiveSourceId:     b.ActiveSourceID,
		ActiveBookUrl:      b.ActiveBookURL,
		TotalChapters:      int(b.TotalChapters),
		LatestChapterTitle: b.LatestChapterTitle,
		LatestChapterAt:    b.LatestChapterAt,
		LastReadAt:         b.LastReadAt,
		CreatedAt:          b.CreatedAt,
		UpdatedAt:          b.UpdatedAt,
		Version:            int(b.Version),
		FileHash:           b.FileHash,
		NeedsSource:        &needs,
	}
	if b.WordCount != nil {
		wc := int(*b.WordCount)
		out.WordCount = &wc
	}
	if p != nil {
		prog := toAPIProgress(p)
		out.Progress = &prog
	}
	return out
}

// toAPIBookFromShelf 把 v_bookshelf 行映射为 OpenAPI Book（含 needs_source / override_count / progress）。
func toAPIBookFromShelf(e *repository.BookshelfEntry) Book {
	needs := e.NeedsSource
	oc := int(e.OverrideCount)
	out := Book{
		Id:                 e.ID,
		Name:               e.Name,
		Author:             e.Author,
		BookType:           BookBookType(e.BookType),
		Status:             BookStatus(e.Status),
		CoverUrl:           e.CoverURL,
		ActiveSourceId:     e.ActiveSourceID,
		ActiveBookUrl:      e.ActiveBookURL,
		TotalChapters:      int(e.TotalChapters),
		LatestChapterTitle: e.LatestChapterTitle,
		LatestChapterAt:    e.LatestChapterAt,
		LastReadAt:         e.LastReadAt,
		CreatedAt:          e.CreatedAt,
		UpdatedAt:          e.UpdatedAt,
		Version:            int(e.Version),
		NeedsSource:        &needs,
		OverrideCount:      &oc,
	}
	if e.ProgressChapterIndex != nil {
		prog := Progress{
			BookId:          e.ID,
			ChapterIndex:    int(*e.ProgressChapterIndex),
			ChapterTitle:    e.ProgressChapterTitle,
			ProgressPercent: e.ProgressPercent,
			ServerUpdatedAt: e.ProgressUpdatedAt,
		}
		if e.ProgressCharOffset != nil {
			prog.CharOffset = int(*e.ProgressCharOffset)
		}
		if e.ProgressVersion != nil {
			prog.Version = int(*e.ProgressVersion)
		}
		if e.ProgressRatio != nil {
			prog.ChapterRatio = *e.ProgressRatio
		}
		out.Progress = &prog
	}
	return out
}

// BookCover 处理 GET /books/{bookId}/cover：同源代理第三方封面，规避图片防盗链。
// 已纳入 V2 OpenAPI 契约（getBookCover），由受保护浏览器会话路由挂载。
func (s *Server) BookCover(w http.ResponseWriter, r *http.Request) {
	bookID, err := uuid.Parse(chi.URLParam(r, "bookId"))
	if err != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	body, contentType, err := s.Books.FetchCover(r.Context(), userIDFrom(r.Context()), bookID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeCoverResponse(w, body, contentType)
}

// SearchCover 处理 GET /search/cover：为搜索结果提供受控同源封面预览代理，规避 HTTPS 混合内容拦截与防盗链。
// 要求登录态与用户所属的已启用 source_id；已纳入 V2 OpenAPI 契约（getSearchCover），由受保护浏览器会话路由挂载。
func (s *Server) SearchCover(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sourceID, err := uuid.Parse(strings.TrimSpace(q.Get("source_id")))
	if err != nil {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	rawURL := strings.TrimSpace(q.Get("url"))
	rawBookURL := strings.TrimSpace(q.Get("book_url"))
	if rawURL == "" || len(rawURL) > 2048 || len(rawBookURL) > 2048 {
		writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
		return
	}
	body, contentType, err := s.Books.FetchSearchCover(r.Context(), userIDFrom(r.Context()), sourceID, rawURL, rawBookURL)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeCoverResponse(w, body, contentType)
}

func writeCoverResponse(w http.ResponseWriter, body []byte, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// toAPIProgress 把 repository.ReadingProgress 映射为 OpenAPI Progress。
func toAPIProgress(p *repository.ReadingProgress) Progress {
	out := Progress{
		BookId:          p.BookID,
		ChapterIndex:    int(p.ChapterIndex),
		ChapterRatio:    p.ChapterRatio,
		CharOffset:      int(p.CharOffset),
		ClientUpdatedAt: &p.ClientUpdatedAt,
		DeviceId:        p.DeviceID,
		ProgressPercent: &p.ProgressPercent,
		ServerUpdatedAt: &p.ServerUpdatedAt,
		Version:         int(p.Version),
	}
	if p.ChapterTitle != "" {
		t := p.ChapterTitle
		out.ChapterTitle = &t
	}
	if p.NormalizedTitle != "" {
		t := p.NormalizedTitle
		out.NormalizedTitle = &t
	}
	return out
}
