//go:build integration

package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

func TestR2BE08CreateSourcePrecision(t *testing.T) {
	p := testutil.TestPool(t)
	u, _ := auditAPIUser(t, p, "fixture")
	s := NewServer(Deps{Sources: service.NewSourceService(p)})
	req := httptest.NewRequest("POST", "/api/v1/sources", strings.NewReader(`{"book_source_url":"https://r2fixture.invalid","book_source_name":"fixture","header":{"x":9007199254740993},"rules":{"extension":{"value":9007199254740993}}}`))
	req = req.WithContext(context.WithValue(req.Context(), ctxUserID, u))
	w := httptest.NewRecorder()
	s.CreateSource(w, req, CreateSourceParams{})
	var h, r string
	err := p.QueryRow(t.Context(), `SELECT header::text,rules::text FROM book_sources WHERE user_id=$1`, u).Scan(&h, &r)
	if w.Code != 201 || err != nil || !strings.Contains(h, "9007199254740993") || !strings.Contains(r, "9007199254740993") || strings.Count(w.Body.String(), "9007199254740993") != 2 {
		t.Errorf("create precision status=%d header=%s rules=%s err=%v body=%s", w.Code, h, r, err, w.Body)
	}
}
