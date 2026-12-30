package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

func TestRefreshIntroSkipsDisabledSource(t *testing.T) {
	db := wave08Store(t)
	db.src.Enabled = false
	db.src.Rules = json.RawMessage(`{"ruleBookInfo":{"intro":"#intro@text"}}`)
	calls := 0
	s := NewBookService(nil, nil, nil).WithFetcher(wave08Fetcher(func(context.Context, string) (*fetcher.Response, error) {
		calls++
		return nil, errors.New("unexpected detail fetch")
	}), nil)
	s.pool = db
	book, progress, err := s.RefreshIntro(t.Context(), db.user, db.book, 3)
	if err != nil || calls != 0 || db.begins != 0 {
		t.Fatalf("fetches=%d transactions=%d err=%v", calls, db.begins, err)
	}
	if book == nil || book.ID != db.book || book.Intro != nil || book.Version != 3 ||
		progress == nil || progress.BookID != db.book || progress.ChapterIndex != 2 || progress.CharOffset != 17 {
		t.Fatalf("unexpected book or progress: %+v %+v", book, progress)
	}
}

func TestBookMetadataRejectsInvalidInputBeforeDatabase(t *testing.T) {
	blank := " \t "
	invalid := repository.BookStatus("invalid")
	for _, patch := range []repository.BookPatch{{Name: &blank}, {Status: &invalid}} {
		_, err := NewBookService(nil, nil, nil).Update(context.Background(), uuid.New(), uuid.New(), patch, 1)
		if !errors.Is(err, repository.ErrInvalidArgument) {
			t.Fatalf("invalid metadata: %v", err)
		}
	}
}
