package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"testing"

	"yreader/backend/internal/repository"
)

func tocStateRows(urls ...string) []repository.Chapter {
	rows := make([]repository.Chapter, len(urls))
	for i, url := range urls {
		index := int32(i)
		target := "https://example.com/" + url
		rows[i] = repository.Chapter{ChapterIndex: &index, SortOrder: index, URL: target, URLHash: fmt.Sprintf("%x", sha256.Sum256([]byte(target))), Title: url, NormalizedTitle: url}
	}
	return rows
}
func tocStatePointers(rows []repository.Chapter) []*repository.Chapter {
	out := make([]*repository.Chapter, len(rows))
	for i := range rows {
		out[i] = &rows[i]
	}
	return out
}
func TestTOCStateExactURLProtection(t *testing.T) {
	old := tocStatePointers(tocStateRows("a", "b", "c"))
	for _, tc := range []struct {
		name  string
		next  []repository.Chapter
		index int32
		want  int32
		fail  bool
	}{
		{"swap", tocStateRows("b", "a", "c"), 0, 1, false},
		{"missing", tocStateRows("b", "c"), 0, 0, true},
		{"ambiguous", tocStateRows("b", "a", "a"), 0, 0, true},
		{"same position wins", tocStateRows("a", "a", "c"), 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := planTOCPositions(old, tc.next)
			if err != nil {
				t.Fatal(err)
			}
			ch, err := p.target(tc.index)
			if tc.fail {
				if !errors.Is(err, ErrRelocationFailed) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || *ch.ChapterIndex != tc.want {
				t.Fatal(ch, err)
			}
		})
	}
	p, _ := planTOCPositions(old, tocStateRows("a", "b", "c", "d"))
	if p.changed {
		t.Fatal("append changed existing positions")
	}
}
func TestTOCStateRejectsBrokenCatalogue(t *testing.T) {
	for _, next := range [][]repository.Chapter{nil, {{IsVolume: true}}, {{URL: "missing index"}}, append(tocStateRows("a"), tocStateRows("b")...), tocStateRows("a", "b")[1:]} {
		if _, err := planTOCPositions(nil, next); !errors.Is(err, ErrRelocationFailed) {
			t.Fatalf("accepted malformed catalogue %+v", next)
		}
	}
}

func TestTOCStateTitleFallbackAndProgressClamp(t *testing.T) {
	old := tocStatePointers(tocStateRows("a", "b", "c"))
	next := tocStateRows("renamed", "rewritten")
	next[0].NormalizedTitle, next[1].NormalizedTitle = "c", "c"
	p, err := planTOCPositions(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.target(2); !errors.Is(err, ErrRelocationFailed) {
		t.Fatal("ambiguous title accepted", err)
	}
	progress, _, err := p.relocate(repository.TOCReferences{Progress: &repository.ReadingProgress{ChapterIndex: 2, CharOffset: 12, ChapterRatio: .3}})
	if err != nil || progress.ChapterIndex != 1 || progress.ChapterTitle != "rewritten" || progress.CharOffset != 0 || progress.ChapterRatio != 0 {
		t.Fatal(progress, err)
	}
	next[1].NormalizedTitle = "b"
	p, err = planTOCPositions(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if ch, err := p.target(2); err != nil || *ch.ChapterIndex != 0 {
		t.Fatal(ch, err)
	}
	next[1].URL = old[2].URL
	p, err = planTOCPositions(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if ch, err := p.target(2); err != nil || *ch.ChapterIndex != 1 {
		t.Fatal("URL must win", ch, err)
	}
}

func TestTOCStateTitleCannotStealSurvivingChapter(t *testing.T) {
	old := tocStatePointers(tocStateRows("a", "b"))
	next := tocStateRows("b")
	next[0].NormalizedTitle = "a"
	for _, url := range []string{old[1].URL, "https://new.example/a"} {
		next[0].URL = url
		if url != old[1].URL {
			old[1].NormalizedTitle = "a"
		}
		p, err := planTOCPositions(old, next)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.target(0); !errors.Is(err, ErrRelocationFailed) {
			t.Fatal("unsafe title match", url, err)
		}
		moves := p.relocateOverrides([]*repository.ChapterSourceOverride{{ChapterIndex: 0}})
		if !moves[0].Stale {
			t.Fatal("override attached to unrelated chapter")
		}
	}
}

func TestTOCStateOverrideAndBookmarkCollision(t *testing.T) {
	p, err := planTOCPositions(tocStatePointers(tocStateRows("a", "b", "c")), tocStateRows("x", "a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	moves := p.relocateOverrides([]*repository.ChapterSourceOverride{
		{ChapterIndex: 0}, {ChapterIndex: 1}, {ChapterIndex: 2, Status: repository.OverrideStatusStale},
	})
	if len(moves) != 3 || !moves[0].Stale || !moves[1].Stale || moves[2].Stale || moves[2].To != 2 {
		t.Fatal("stale row must block the chain", moves)
	}
	p, err = planTOCPositions(tocStatePointers(tocStateRows("a", "b", "c")), tocStateRows("b"))
	if err != nil {
		t.Fatal(err)
	}
	_, marks, err := p.relocate(repository.TOCReferences{Bookmarks: []*repository.Bookmark{
		{ChapterIndex: 0, CharOffset: math.MaxInt32}, {ChapterIndex: 1, CharOffset: math.MaxInt32}, {ChapterIndex: 2, CharOffset: 0},
	}})
	if err != nil || len(marks) != 3 || marks[0].Offset != 1 || marks[1].Offset != math.MaxInt32 || marks[2].Offset != 0 {
		t.Fatal(marks, err)
	}
}
