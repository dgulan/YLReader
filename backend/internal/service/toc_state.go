package service

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

// A negative entry records ambiguity without storing every matching row.
type tocIndex map[string]int32

func (idx tocIndex) add(key string, at int32) {
	if key == "" {
		return
	}
	if _, exists := idx[key]; exists {
		at = -1
	}
	idx[key] = at
}

type tocPositions struct {
	old     map[int32]*repository.Chapter
	next    map[int32]repository.Chapter
	urls    tocIndex
	titles  tocIndex
	changed bool
	total   int
}

func planTOCPositions(old []*repository.Chapter, next []repository.Chapter) (tocPositions, error) {
	p := tocPositions{
		old:    make(map[int32]*repository.Chapter, len(old)),
		next:   make(map[int32]repository.Chapter, len(next)),
		urls:   make(tocIndex, len(next)),
		titles: make(tocIndex, len(next)),
	}
	for _, ch := range old {
		if !ch.IsVolume && ch.ChapterIndex != nil {
			// Before 兩 was recognized, 第兩百章 was stored as n:100.
			// Use the corrected key for both uniqueness and fallback, keeping
			// the original row intact for progress and bookmark relabeling.
			if strings.ContainsRune(ch.Title, '兩') {
				corrected := *ch
				corrected.NormalizedTitle = textnorm.NormalizeChapter(ch.Title)
				ch = &corrected
			}
			p.old[*ch.ChapterIndex] = ch
		}
	}
	for _, ch := range next {
		if ch.IsVolume {
			continue
		}
		// Fallback positions require a dense, zero-based readable catalogue.
		if ch.ChapterIndex == nil || *ch.ChapterIndex != int32(p.total) || ch.URL == "" {
			return p, ErrRelocationFailed
		}
		i := *ch.ChapterIndex
		p.next[i] = ch
		p.urls.add(ch.URL, i)
		p.titles.add(ch.NormalizedTitle, i)
		p.total++
	}
	if p.total == 0 {
		return p, ErrRelocationFailed
	}
	// Never let a deleted chapter take another chapter's surviving URL.
	// A title is safe only when unique in both catalogues.
	seenTitles := make(map[string]bool, len(p.old))
	for i, before := range p.old {
		if matched, ok := p.urls[before.URL]; ok && matched >= 0 {
			delete(p.titles, p.next[matched].NormalizedTitle)
		}
		if seenTitles[before.NormalizedTitle] {
			delete(p.titles, before.NormalizedTitle)
		}
		seenTitles[before.NormalizedTitle] = true
		if ch, ok := p.next[i]; !ok || ch.URL != before.URL {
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
				ID:         b.ID,
				From:       b.ChapterIndex,
				To:         b.ChapterIndex,
				FromOffset: b.CharOffset,
				Offset:     b.CharOffset,
				NewTitle:   &title,
			})
		}
	}
	return moves
}

func (p tocPositions) target(index int32) (repository.Chapter, error) {
	before := p.old[index]
	if before == nil {
		return repository.Chapter{}, ErrRelocationFailed
	}
	if ch, ok := p.next[index]; ok && ch.URL == before.URL {
		return ch, nil
	}
	hit, ok := p.urls[before.URL]
	if !ok {
		hit, ok = p.titles[before.NormalizedTitle]
	}
	if ok && hit >= 0 {
		return p.next[hit], nil
	}
	return repository.Chapter{}, ErrRelocationFailed
}

func (p tocPositions) clamped(index int32) int32 {
	return max(0, min(index, int32(p.total-1)))
}

// An override that stays put (including stale audit rows) blocks its index.
// Propagate that conflict backwards, but allow chains and swaps whose destinations
// are vacated together. The repository stages these moves before applying them.
func (p tocPositions) relocateOverrides(overrides []*repository.ChapterSourceOverride) []repository.OverrideTOCMove {
	moves := make([]repository.OverrideTOCMove, len(overrides))
	incoming := make(map[int32]int)
	var occupied []int32
	for i, o := range overrides {
		m := &moves[i]
		m.ID, m.From, m.To = o.ID, o.ChapterIndex, o.ChapterIndex
		if o.Status == repository.OverrideStatusStale {
			occupied = append(occupied, m.From)
			continue
		}
		ch, err := p.target(m.From)
		if err != nil || *ch.ChapterIndex == m.From {
			m.Stale = err != nil
			occupied = append(occupied, m.From)
			continue
		}
		m.To = *ch.ChapterIndex
		if _, ok := incoming[m.To]; ok {
			m.To, m.Stale = m.From, true
			occupied = append(occupied, m.From)
			continue
		}
		incoming[m.To] = i
	}
	for len(occupied) > 0 {
		index := occupied[0]
		occupied = occupied[1:]
		if i, ok := incoming[index]; ok {
			delete(incoming, index)
			m := &moves[i]
			m.To, m.Stale = m.From, true
			occupied = append(occupied, m.From)
		}
	}
	return moves
}

func (p tocPositions) relocateBookmarks(bookmarks []*repository.Bookmark) ([]repository.BookmarkTOCMove, error) {
	moves := make([]repository.BookmarkTOCMove, len(bookmarks))
	// Reserve best matches first. A deleted chapter must never displace a
	// bookmark whose URL still exists, regardless of the locked row order.
	type position struct{ index, offset int32 }
	type claim struct{ row, priority int }
	reserved := make(map[position]claim, len(bookmarks))
	var displaced []int
	for i, b := range bookmarks {
		m := &moves[i]
		m.ID, m.From, m.To = b.ID, b.ChapterIndex, p.clamped(b.ChapterIndex)
		m.FromOffset, m.Offset = b.CharOffset, b.CharOffset
		priority := 0
		if ch, err := p.target(b.ChapterIndex); err == nil {
			m.To = *ch.ChapterIndex
			before := p.old[b.ChapterIndex]
			priority = 1
			if ch.URL == before.URL {
				priority = 2
			}
			if b.ChapterTitle == before.Title && ch.Title != before.Title {
				m.NewTitle = &ch.Title
			}
		}
		key := position{m.To, m.Offset}
		if prior, ok := reserved[key]; ok {
			if prior.priority >= priority {
				displaced = append(displaced, i)
				continue
			}
			displaced = append(displaced, prior.row)
		}
		reserved[key] = claim{i, priority}
	}

	// Scan each chapter once even when many deleted chapters collapse onto
	// its last position. Wrap at PostgreSQL's integer limit without overflow.
	slices.SortStableFunc(displaced, func(i, j int) int {
		if moves[i].To != moves[j].To {
			return cmp.Compare(moves[i].To, moves[j].To)
		}
		return cmp.Compare(moves[i].Offset, moves[j].Offset)
	})
	const offsets = int64(math.MaxInt32) + 1
	var next int64
	var chapter int32 = -1
	for _, i := range displaced {
		m := &moves[i]
		if chapter != m.To {
			chapter, next = m.To, 0
		}
		next = max(next, int64(m.Offset)+1)
		for {
			if next >= int64(m.Offset)+offsets {
				return nil, ErrRelocationFailed // No representable offset is free.
			}
			key := position{m.To, int32(next % offsets)}
			if _, used := reserved[key]; !used {
				m.Offset = key.offset
				reserved[key] = claim{row: i}
				break
			}
			next++
		}
	}
	return moves, nil
}

func (p tocPositions) relocate(refs repository.TOCReferences) (*repository.ReadingProgress, []repository.BookmarkTOCMove, error) {
	if p.total == 0 {
		return nil, nil, ErrRelocationFailed
	}
	moves, err := p.relocateBookmarks(refs.Bookmarks)
	if err != nil {
		return nil, nil, err
	}
	var progress repository.ReadingProgress
	ch := p.next[0]
	if refs.Progress != nil {
		progress = *refs.Progress
		ch, err = p.target(progress.ChapterIndex)
		if err != nil {
			// Offsets and ratios have no meaning in a replacement chapter.
			ch = p.next[p.clamped(progress.ChapterIndex)]
			progress.CharOffset, progress.ChapterRatio = 0, 0
		}
	}
	progress.ChapterIndex = *ch.ChapterIndex
	progress.ChapterTitle = ch.Title
	progress.NormalizedTitle = ch.NormalizedTitle
	progress.ProgressPercent = math.Min(100, math.Max(0, (float64(progress.ChapterIndex)+progress.ChapterRatio)/float64(p.total)*100))
	return &progress, moves, nil
}
