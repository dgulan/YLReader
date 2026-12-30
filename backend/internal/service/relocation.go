package service

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

func relocationIndex(oldIndex, oldTotal, total int) int32 {
	if total <= 0 {
		return 0
	}
	n := int(math.Round(float64(oldIndex) / float64(max(oldTotal, 1)) * float64(total)))
	return int32(max(0, min(n, total-1)))
}
func relocationOffset(ratio float64, count int) int32 {
	if math.IsNaN(ratio) || count <= 0 {
		return 0
	}
	return int32(math.Floor(math.Max(0, math.Min(1, ratio)) * float64(count)))
}

type relocationMemo struct {
	targetTotal   *int
	oldTotal      *int
	oldPreloaded  bool
	oldChapters   map[int32]*repository.Chapter
	targetByIndex map[int32]*repository.Chapter
}

func newRelocationMemo() *relocationMemo {
	return &relocationMemo{
		oldChapters:   make(map[int32]*repository.Chapter),
		targetByIndex: make(map[int32]*repository.Chapter),
	}
}

func (m *relocationMemo) preloadOld(ctx context.Context, tx pgx.Tx, chapters *repository.ChapterRepository, uid, bookID, sourceID uuid.UUID, indices []int32) error {
	if m == nil || len(indices) == 0 {
		return nil
	}
	loaded, err := chapters.GetByIndices(ctx, tx, uid, bookID, sourceID, indices)
	if err != nil {
		return err
	}
	for _, idx := range indices {
		m.oldChapters[idx] = loaded[idx] // nil caches ErrNotFound
	}
	m.oldPreloaded = true
	return nil
}

func relocateChapter(ctx context.Context, tx pgx.Tx, uid uuid.UUID, book *repository.Book, source uuid.UUID, p *repository.ReadingProgress) (*repository.Chapter, string, float64, int, error) {
	return relocateChapterWithMemo(ctx, tx, uid, book, source, p, nil)
}

func relocateChapterWithMemo(ctx context.Context, tx pgx.Tx, uid uuid.UUID, book *repository.Book, source uuid.UUID, p *repository.ReadingProgress, memo *relocationMemo) (*repository.Chapter, string, float64, int, error) {
	chapters := repository.NewChapterRepository()
	var total int
	if memo != nil && memo.targetTotal != nil {
		total = *memo.targetTotal
	} else {
		var err error
		total, err = chapters.CountReadable(ctx, tx, uid, book.ID, source)
		if err != nil {
			return nil, "", 0, 0, err
		}
		if memo != nil {
			memo.targetTotal = &total
		}
	}
	if total == 0 {
		return nil, "", 0, 0, ErrRelocationFailed
	}
	oldTotal := int(book.TotalChapters)
	key, title := p.NormalizedTitle, p.ChapterTitle
	var old *repository.Chapter
	var err error
	if book.ActiveSourceID != nil {
		var n int
		if memo != nil && memo.oldTotal != nil {
			n = *memo.oldTotal
		} else {
			var e error
			n, e = chapters.CountReadable(ctx, tx, uid, book.ID, *book.ActiveSourceID)
			if e != nil {
				return nil, "", 0, 0, e
			}
			if memo != nil {
				memo.oldTotal = &n
			}
		}
		if n > 0 {
			oldTotal = n
		}
		if key == "" || (strings.HasPrefix(key, "n:") && strings.TrimSpace(title) == "") {
			var e error
			if memo != nil {
				if cached, ok := memo.oldChapters[p.ChapterIndex]; ok {
					old = cached
					if old == nil {
						e = repository.ErrNotFound
					}
				} else {
					old, e = chapters.GetByIndex(ctx, tx, uid, book.ID, *book.ActiveSourceID, p.ChapterIndex)
					if e == nil {
						memo.oldChapters[p.ChapterIndex] = old
					} else if errors.Is(e, repository.ErrNotFound) {
						memo.oldChapters[p.ChapterIndex] = nil
					}
				}
			} else {
				old, e = chapters.GetByIndex(ctx, tx, uid, book.ID, *book.ActiveSourceID, p.ChapterIndex)
			}
			if e == nil {
				if key == "" {
					// 补取目录键前，独立核对两个原始标题的章节号。
					if progressNumber, ok := relocationKeyNumber(textnorm.NormalizeChapter(title)); ok {
						directoryNumber, reliable := relocationKeyNumber(textnorm.NormalizeChapter(old.Title))
						if reliable && progressNumber != directoryNumber {
							return nil, "", 0, 0, ErrRelocationFailed
						}
					}
					key = old.NormalizedTitle
				}
				title = old.Title
			} else if !errors.Is(e, repository.ErrNotFound) {
				return nil, "", 0, 0, e
			}
		}
	}
	// Bookmarks retain only the title when the previous catalogue is gone.
	if key == "" && strings.TrimSpace(title) != "" {
		key = textnorm.NormalizeChapter(title)
	}
	storedNumber, numbered := relocationKeyNumber(key)
	var currentKey string
	if numbered {
		currentKey = textnorm.NormalizeChapter(title)
		currentNumber, reliable := relocationKeyNumber(currentKey)
		if !reliable {
			return nil, "", 0, 0, ErrRelocationFailed
		}
		if storedNumber != currentNumber {
			if old == nil && book.ActiveSourceID != nil {
				old, err = chapters.GetByIndex(ctx, tx, uid, book.ID, *book.ActiveSourceID, p.ChapterIndex)
				if err != nil && !errors.Is(err, repository.ErrNotFound) {
					return nil, "", 0, 0, err
				}
			}
			if old != nil {
				sourceNumber, ok := relocationKeyNumber(textnorm.NormalizeChapter(old.Title))
				if !ok || sourceNumber != currentNumber {
					return nil, "", 0, 0, ErrRelocationFailed
				}
			}
			ch, err := findLegacyChapter(ctx, tx, chapters, uid, book.ID, source, p.ChapterIndex, key, currentKey)
			if err != nil {
				return nil, "", 0, 0, err
			}
			return ch, "exact", 1, total, nil
		}
	}
	idx := relocationIndex(int(p.ChapterIndex), oldTotal, total)
	strategy, confidence := "ratio", 0.3
	if key != "" {
		// Widen before adding the radius, then cap at the largest stored chapter index.
		var hit int32
		err = tx.QueryRow(ctx, `SELECT chapter_index FROM chapters WHERE book_id=$1 AND source_id=$2 AND NOT is_volume AND normalized_title=$3 AND chapter_index BETWEEN greatest(0,$4::int-20) AND least(2147483647, $4::int::bigint+20)::int ORDER BY abs(chapter_index-$4::int), (title=$5) DESC,chapter_index LIMIT 1`, book.ID, source, key, p.ChapterIndex, title).Scan(&hit)
		if err == nil {
			idx = hit
			strategy = "exact"
			confidence = 1
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, "", 0, 0, err
		} else {
			// Transaction-local threshold prevents a pool/session GUC from dropping valid candidates.
			if _, err = tx.Exec(ctx, `SET LOCAL pg_trgm.similarity_threshold=0.3`); err != nil {
				return nil, "", 0, 0, err
			}
			err = tx.QueryRow(ctx, `SELECT chapter_index,similarity(normalized_title,$3)::float8 FROM chapters WHERE book_id=$1 AND source_id=$2 AND NOT is_volume AND chapter_index BETWEEN greatest(0,$4::int-100) AND least(2147483647, $4::int::bigint+100)::int AND normalized_title % $3 AND similarity(normalized_title,$3)>=0.6 ORDER BY similarity(normalized_title,$3) DESC,abs(chapter_index-$4::int),chapter_index LIMIT 1`, book.ID, source, key, p.ChapterIndex).Scan(&hit, &confidence)
			if err == nil {
				idx = hit
				strategy = "fuzzy"
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return nil, "", 0, 0, err
			} else {
				err = nil // No fuzzy match: keep the proportional index.
				confidence = 0.3
			}
		}
	}
	var ch *repository.Chapter
	if memo != nil {
		if cached, ok := memo.targetByIndex[idx]; ok {
			ch = cached
			if ch == nil {
				err = repository.ErrNotFound
			} else {
				err = nil
			}
		} else {
			ch, err = chapters.GetByIndex(ctx, tx, uid, book.ID, source, idx)
			if err == nil {
				memo.targetByIndex[idx] = ch
			} else if errors.Is(err, repository.ErrNotFound) {
				memo.targetByIndex[idx] = nil
			}
		}
	} else {
		ch, err = chapters.GetByIndex(ctx, tx, uid, book.ID, source, idx)
	}
	if errors.Is(err, repository.ErrNotFound) {
		err = ErrRelocationFailed
	}
	if err == nil && strategy == "exact" && numbered {
		targetNumber, reliable := relocationKeyNumber(textnorm.NormalizeChapter(ch.Title))
		if !reliable || targetNumber != storedNumber {
			ch, err = findLegacyChapter(ctx, tx, chapters, uid, book.ID, source, p.ChapterIndex, key, currentKey)
			if err != nil {
				return nil, "", 0, 0, err
			}
		}
	}
	return ch, strategy, confidence, total, err
}

func relocationKeyNumber(key string) (uint64, bool) {
	rest, ok := strings.CutPrefix(key, "n:")
	if !ok {
		return 0, false
	}
	number, _, _ := strings.Cut(rest, ":")
	value, err := strconv.ParseUint(number, 10, 32)
	return value, err == nil
}

// findLegacyChapter 只在原精确匹配窗口内核对原始标题。已确认旧键的编号不可靠，
// 无法找到唯一可信目标时直接失败，避免模糊或比例回退再次选中冲突章节。
func findLegacyChapter(ctx context.Context, tx pgx.Tx, chapters *repository.ChapterRepository, uid, bookID, source uuid.UUID, index int32, oldKey, currentKey string) (*repository.Chapter, error) {
	from, to := int(max(0, int64(index)-20)), int(min(math.MaxInt32, int64(index)+20))
	candidates, err := chapters.ListByBookSourceRange(ctx, tx, uid, bookID, source, &from, &to)
	if err != nil {
		return nil, err
	}
	var match *repository.Chapter
	for _, candidate := range candidates {
		if candidate.IsVolume {
			continue
		}
		if strings.TrimSpace(candidate.Title) == "" && (candidate.NormalizedTitle == oldKey || candidate.NormalizedTitle == currentKey) {
			return nil, ErrRelocationFailed
		}
		if textnorm.NormalizeChapter(candidate.Title) != currentKey {
			continue
		}
		if match != nil {
			return nil, ErrRelocationFailed
		}
		match = candidate
	}
	if match == nil {
		return nil, ErrRelocationFailed
	}
	// Switch 保存经过核对的进度键，目录行仍由正常目录刷新维护。
	verified := *match
	verified.NormalizedTitle = currentKey
	return &verified, nil
}
