package service

import (
	"fmt"
	"testing"

	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

func TestAudit205TraditionalTOC(t *testing.T) {
	chapter := func(idx int32, title, url string) repository.Chapter {
		return repository.Chapter{Title: title, URL: url, ChapterIndex: &idx, NormalizedTitle: textnorm.NormalizeChapter(title)}
	}
	// A previous partial catalogue is replaced by a complete one. All URLs change.
	next := make([]repository.Chapter, 200)
	for i := range next {
		next[i] = chapter(int32(i), fmt.Sprintf("第%d章", i+1), fmt.Sprintf("https://books.invalid/new/%d", i+1))
	}
	next[99] = chapter(99, "第一百章", "https://books.invalid/new/100")
	next[199] = chapter(199, "第二百章", "https://books.invalid/new/200")
	move := func(title, stored string) (int32, int32, int32) {
		t.Helper()
		prior := chapter(0, "第199章", "https://books.invalid/old/199")
		old := chapter(1, title, "https://books.invalid/old/200")
		if stored != "" {
			old.NormalizedTitle = stored
		}
		p, err := planTOCPositions([]*repository.Chapter{&prior, &old}, next)
		if err != nil || !p.changed {
			t.Fatalf("plan: %v", err)
		}
		saved, moves, err := p.relocate(repository.TOCReferences{
			Progress:  &repository.ReadingProgress{ChapterIndex: 1, ChapterTitle: title, CharOffset: 17, NormalizedTitle: old.NormalizedTitle},
			Bookmarks: []*repository.Bookmark{{ChapterIndex: 1, ChapterTitle: title, CharOffset: 17}},
		})
		if err != nil || len(moves) != 1 {
			t.Fatalf("relocate: %v", err)
		}
		return saved.ChapterIndex, moves[0].To, saved.CharOffset
	}
	for _, tc := range []struct{ title, stored string }{
		{"第两百章", ""}, {"第兩百章", ""}, {"第兩百章", "n:100"},
	} {
		if key := textnorm.NormalizeChapter(tc.title); key != "n:200" {
			t.Fatalf("%s normalized to %s", tc.title, key)
		}
		i, b, o := move(tc.title, tc.stored)
		if i != 199 || b != 199 || o != 17 {
			t.Errorf("%s (stored %q): progress=%d bookmark=%d offset=%d, want 199, 199, 17", tc.title, tc.stored, i, b, o)
		}
	}
	// A historical key and a new key for the same number must remain ambiguous.
	a := chapter(0, "第兩百章", "old-a")
	a.NormalizedTitle = "n:100"
	b := chapter(1, "第二百章", "old-b")
	plan, err := planTOCPositions([]*repository.Chapter{&a, &b}, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.target(0); err == nil {
		t.Fatal("ambiguous chapter matched by title")
	}
	if a.NormalizedTitle != "n:100" {
		t.Fatal("mutated historical row")
	}
}
