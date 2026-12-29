package service

import (
	"fmt"
	"math"

	"yreader/backend/internal/repository"
)

type tocPositions struct {
	old       map[int32]string
	oldTitles map[int32]string
	next      map[int32]repository.Chapter
	urls      map[string][]int32
	changed   bool
	total     int
}

func planTOCPositions(old []*repository.Chapter, next []repository.Chapter) (tocPositions, error) {
	p := tocPositions{old: map[int32]string{}, oldTitles: map[int32]string{}, next: map[int32]repository.Chapter{}, urls: map[string][]int32{}}
	for _, ch := range old {
		if !ch.IsVolume && ch.ChapterIndex != nil {
			p.old[*ch.ChapterIndex] = ch.URL
			p.oldTitles[*ch.ChapterIndex] = ch.Title
		}
	}
	for _, ch := range next {
		if ch.IsVolume || ch.ChapterIndex == nil {
			continue
		}
		i := *ch.ChapterIndex
		if _, ok := p.next[i]; ok {
			return p, ErrRelocationFailed
		}
		p.next[i] = ch
		p.urls[ch.URL] = append(p.urls[ch.URL], i)
		p.total++
	}
	for i, url := range p.old {
		if ch, ok := p.next[i]; !ok || ch.URL != url {
			p.changed = true
		}
	}
	return p, nil
}

// labelChange identifies a renamed chapter at the same index and URL.
func (p tocPositions) labelChange(before *repository.Chapter) (repository.Chapter, bool) {
	if before.IsVolume || before.ChapterIndex == nil {
		return repository.Chapter{}, false
	}
	next, exists := p.next[*before.ChapterIndex]
	return next, exists && before.URL != "" && before.URL == next.URL &&
		(before.Title != next.Title || before.NormalizedTitle != next.NormalizedTitle)
}

func (p tocPositions) hasLabelChanges(old []*repository.Chapter) bool {
	for _, before := range old {
		if _, changed := p.labelChange(before); changed {
			return true
		}
	}
	return false
}

func (p tocPositions) relabelProgress(old []*repository.Chapter, saved *repository.ReadingProgress) *repository.ReadingProgress {
	if saved == nil {
		return nil
	}
	for _, before := range old {
		if before.ChapterIndex == nil || *before.ChapterIndex != saved.ChapterIndex ||
			before.Title != saved.ChapterTitle || before.NormalizedTitle != saved.NormalizedTitle {
			continue
		}
		if next, changed := p.labelChange(before); changed {
			updated := *saved
			updated.ChapterTitle, updated.NormalizedTitle = next.Title, next.NormalizedTitle
			return &updated
		}
	}
	return nil
}

func (p tocPositions) relabelBookmarks(old []*repository.Chapter, bookmarks []*repository.Bookmark) []repository.BookmarkTOCMove {
	if len(bookmarks) == 0 {
		return nil
	}
	renamed := map[int32]struct {
		oldTitle string
		newTitle string
	}{}
	for _, before := range old {
		if next, changed := p.labelChange(before); changed && before.Title != next.Title {
			renamed[*before.ChapterIndex] = struct {
				oldTitle string
				newTitle string
			}{oldTitle: before.Title, newTitle: next.Title}
		}
	}
	if len(renamed) == 0 {
		return nil
	}
	var moves []repository.BookmarkTOCMove
	for _, b := range bookmarks {
		if r, ok := renamed[b.ChapterIndex]; ok && b.ChapterTitle == r.oldTitle {
			title := r.newTitle
			moves = append(moves, repository.BookmarkTOCMove{
				ID:       b.ID,
				From:     b.ChapterIndex,
				To:       b.ChapterIndex,
				Offset:   b.CharOffset,
				NewTitle: &title,
			})
		}
	}
	return moves
}

func (p tocPositions) target(index int32) (repository.Chapter, error) {
	url, ok := p.old[index]
	if !ok || url == "" {
		return repository.Chapter{}, ErrRelocationFailed
	}
	if ch, ok := p.next[index]; ok && ch.URL == url {
		return ch, nil
	}
	if hits := p.urls[url]; len(hits) == 1 {
		return p.next[hits[0]], nil
	}
	return repository.Chapter{}, ErrRelocationFailed
}
func (p tocPositions) relocate(refs repository.TOCReferences) (*repository.ReadingProgress, []repository.BookmarkTOCMove, error) {
	for _, o := range refs.Overrides {
		if o == nil || o.Status == repository.OverrideStatusStale {
			continue
		} // Non-active stale overrides are retained per contract and do not block TOC relocation.
		if o.ChapterIndex >= int32(p.total) {
			continue
		} // Existing out-of-range stale policy.
		ch, err := p.target(o.ChapterIndex)
		if err != nil || *ch.ChapterIndex != o.ChapterIndex {
			return nil, nil, ErrRelocationFailed
		}
	}
	moves := make([]repository.BookmarkTOCMove, 0, len(refs.Bookmarks))
	keys := map[[2]int32]bool{}
	for _, b := range refs.Bookmarks {
		ch, err := p.target(b.ChapterIndex)
		if err != nil {
			return nil, nil, err
		}
		key := [2]int32{*ch.ChapterIndex, b.CharOffset}
		if keys[key] {
			return nil, nil, ErrRelocationFailed
		}
		keys[key] = true
		move := repository.BookmarkTOCMove{ID: b.ID, From: b.ChapterIndex, To: *ch.ChapterIndex, Offset: b.CharOffset}
		if oldTitle, ok := p.oldTitles[b.ChapterIndex]; ok && b.ChapterTitle == oldTitle && ch.Title != oldTitle {
			title := ch.Title
			move.NewTitle = &title
		}
		moves = append(moves, move)
	}
	var progress repository.ReadingProgress
	var ch repository.Chapter
	var err error
	if refs.Progress != nil {
		progress = *refs.Progress
		ch, err = p.target(progress.ChapterIndex)
	} else {
		var ok bool
		ch, ok = p.next[0]
		if !ok {
			err = ErrRelocationFailed
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: protected chapter URL missing or ambiguous", ErrRelocationFailed)
	}
	progress.ChapterIndex = *ch.ChapterIndex
	progress.ChapterTitle = ch.Title
	progress.NormalizedTitle = ch.NormalizedTitle
	progress.ProgressPercent = math.Min(100, math.Max(0, (float64(progress.ChapterIndex)+progress.ChapterRatio)/float64(max(p.total, 1))*100))
	return &progress, moves, nil
}
