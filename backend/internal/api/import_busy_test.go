package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yreader/backend/internal/service"
)

func TestBusyImportIsNotReportedAsUnconfirmed(t *testing.T) {
	s := NewServer(Deps{BoundImportStaging: true, Import: importFunc(func(context.Context) (*service.ImportBookResult, error) {
		t.Error("busy import reached the importer")
		return nil, nil
	})})
	s.importStage <- struct{}{}
	w := httptest.NewRecorder()
	s.ImportLocalBook(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("第一章 测试\n正文")), ImportLocalBookParams{Filename: "test.txt"})
	var body ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusServiceUnavailable || body.Error.Code != ErrorCodeImportBusy || w.Header().Get("Retry-After") != "10" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if len(s.importStage) != 1 {
		t.Fatal("rejected import released another upload's slot")
	}
}
