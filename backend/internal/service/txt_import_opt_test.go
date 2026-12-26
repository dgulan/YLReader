package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exact pre-optimization normalization retained as an independent test oracle.
func legacyNormalizeImportedText(s string, collapse bool) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n\n").Replace(s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if collapse && strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimRight(line, " \t\u3000")
	}
	s = strings.Join(lines, "\n")
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}
func TestHotpathNormalizeEquivalence(t *testing.T) {
	cases := []string{"", " \t\u3000\r\n\u2029", "\r\nA\rB\u2028C\u2029D", " A \t\u3000\n\v\u00a0\u2003\nB \u3000 ", "甲🙂乙\r\n\u3000\n\n\n  中文  ", "a\r\r\n\u2028\u2029b", "a\n" + strings.Repeat("\n", 10) + "b", "a\n\t\u3000\n b", "a\n\u00a0\n b", "\xff\xe2\x80x\n \x80"}
	parts := []string{"a", "甲", "🙂", "\r", "\n", "\r\n", "\u2028", "\u2029", " ", "\t", "\u3000", "\u00a0", "\u2003", "\v", "\f", "\x00", "\xff"}
	rng := rand.New(rand.NewSource(4711))
	for i := 0; i < 2000; i++ {
		var b strings.Builder
		for j := rng.Intn(60); j > 0; j-- {
			b.WriteString(parts[rng.Intn(len(parts))])
		}
		cases = append(cases, b.String())
	}
	for _, collapse := range []bool{false, true} {
		for i, input := range cases {
			got, want := normalizeImportedText(input, collapse), legacyNormalizeImportedText(input, collapse)
			if got != want {
				t.Fatalf("case=%d mode=%t input=%q got=%q want=%q", i, collapse, input, got, want)
			}
		}
	}
	t.Logf("byte-exact %d cases x 2 modes", len(cases))
}

func hotpathFixture(dense bool) string {
	unit := "无标题正文🙂"
	if dense {
		unit = "甲🙂 \t\u3000\r\n\u2028\u2029\n乙\t\n"
	}
	return strings.Repeat(unit, ((8<<20)+len(unit)-1)/len(unit))
}

func TestHotpathTXTParseWitness(t *testing.T) {
	text := strings.Repeat("甲🙂", txtSingleChapterMaxRunes/2) + "乙"
	cases := []struct{ name, title, body string }{
		{"single", " fixture ", "\r\n正文🙂\u2028末尾"},
		{"empty-title", "", "\t正文\r"},
		{"exact-boundary", "fixture", strings.Repeat("甲", txtSingleChapterMaxRunes)},
		{"multi-chunk", "fixture", text + text + "终"},
		{"preface-and-headings", "fixture", "书名：甲\r\n作者:甲\n序章\n" + text + "\r\n第一章 标题\n" + text + "\u2028第二章 空章\r第三章 结尾\n正文"},
		{"volume-and-empty", "fixture", "卷一\n卷二\n\n正文🙂\r\n卷三\n"},
		{"tie", "fixture", "Chapter 1\nEnglish body\n第一章\n正文\nChapter 2\nEnglish body\n第二章\n正文"},
		{"heading-over-limit", "fixture", strings.Repeat("第一章 题\n正文\n", txtMaxChapters+1)},
		{"invalid-no-heading", "fixture", "A\xff\x80\nB"},
		{"invalid-long", "fixture", strings.Repeat("甲", txtSingleChapterMaxRunes) + "\xff\x80"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, w, err := parseTXTRaw(t.Context(), tc.body, tc.title)
			errText := ""
			if err != nil {
				errText = err.Error()
			}
			data, e := json.Marshal(struct {
				Book     *parsedBook
				Warnings []string
				Error    string
			}{p, w, errText})
			if e != nil {
				t.Fatal(e)
			}
			t.Logf("WITNESS %s %x", tc.name, sha256.Sum256(data))
		})
	}
}

func BenchmarkHotpathNormalizeTXT(b *testing.B) {
	for _, dense := range []bool{true, false} {
		name := "long"
		if dense {
			name = "dense"
		}
		input := hotpathFixture(dense)
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out := normalizeImportedText(input, false)
				runtime.KeepAlive(out)
			}
		})
	}
}
func BenchmarkHotpathParseTXT(b *testing.B) {
	for _, dense := range []bool{true, false} {
		name := "long"
		if dense {
			name = "dense"
		}
		input := hotpathFixture(dense)
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				book, w, err := parseTXTRaw(b.Context(), input, "synthetic")
				if err != nil {
					b.Fatal(err)
				}
				runtime.KeepAlive(book)
				runtime.KeepAlive(w)
			}
		})
	}
}

// Observed live HeapAlloc peak with 1ms sampling plus end-of-operation reading;
// this is a measurement, not a deterministic runtime assertion.
func TestHotpathTXTObservedPeak(t *testing.T) {
	if os.Getenv("YLREADER_HOTPATH_MEASURE") != "1" {
		t.Skip("opt-in measured performance witness")
	}
	for _, dense := range []bool{true, false} {
		name := "long"
		if dense {
			name = "dense"
		}
		input := hotpathFixture(dense)
		t.Run(name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			done := make(chan struct{})
			peakCh := make(chan uint64, 1)
			ready := make(chan struct{})
			go func() {
				peak := before.HeapAlloc
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				close(ready)
				for {
					select {
					case <-done:
						peakCh <- peak
						return
					case <-ticker.C:
						var ms runtime.MemStats
						runtime.ReadMemStats(&ms)
						if ms.HeapAlloc > peak {
							peak = ms.HeapAlloc
						}
					}
				}
			}()
			<-ready
			book, w, err := parseTXTRaw(t.Context(), input, "synthetic")
			runtime.ReadMemStats(&after)
			close(done)
			peak := <-peakCh
			if err != nil {
				t.Fatal(err)
			}
			if after.HeapAlloc > peak {
				peak = after.HeapAlloc
			}
			t.Logf("MEMPEAK %s input_bytes=%d sampled_heap_peak_delta=%d total_alloc_delta=%d chapters=%d", name, len(input), peak-before.HeapAlloc, after.TotalAlloc-before.TotalAlloc, len(book.Chapters))
			runtime.KeepAlive(book)
			runtime.KeepAlive(w)
		})
	}
}

func TestHotpathTXTChunkExpected(t *testing.T) {
	runes := []rune(strings.Repeat("甲🙂", txtSingleChapterMaxRunes/2) + "乙🙂")
	book, w, err := parseTXTRaw(t.Context(), string(runes), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ch := range book.Chapters {
		got = append(got, ch.Content)
	}
	want := []string{string(runes[:txtSingleChapterMaxRunes]), string(runes[txtSingleChapterMaxRunes:])}
	if !reflect.DeepEqual(got, want) || len(w) != 1 || book.Chapters[1].Title != "第 2 部分" {
		t.Fatal(fmt.Sprintf("chunk mismatch: %v", w))
	}
}
