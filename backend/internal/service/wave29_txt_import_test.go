package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wave29TextHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func wave29SizedBody(head, mid, tail string, totalRunes int) string {
	hRunes := []rune(head)
	mRunes := []rune(mid)
	tRunes := []rune(tail)
	rem := totalRunes - len(hRunes) - len(mRunes) - len(tRunes)
	if rem < 0 {
		panic("totalRunes too small for markers")
	}
	left := rem / 2
	right := rem - left
	return head + strings.Repeat("文", left) + mid + strings.Repeat("字", right) + tail
}

func TestWave29CF0066ParseTXTVolumeOnly(t *testing.T) {
	ctx := context.Background()

	t.Run("short_volumes", func(t *testing.T) {
		v1 := "HEAD-V1\n这里是首卷中段正文内容。\nTAIL-V1"
		v2 := "HEAD-V2\n这里是次卷中段正文内容。\nTAIL-V2"
		v3 := "HEAD-V3\n这里是末卷中段正文内容。\nTAIL-V3"
		raw := "第一卷 启程\n" + v1 + "\n\n第二卷 征途\n" + v2 + "\n\n卷三 归途\n" + v3 + "\n"

		pb, _, err := parseTXTRaw(ctx, raw, "短卷样书")
		if err != nil {
			t.Fatalf("parseTXTRaw failed: %v", err)
		}
		want := []struct {
			title string
			body  string
		}{
			{"第一卷 启程", normalizeText(v1)},
			{"第二卷 征途", normalizeText(v2)},
			{"卷三 归途", normalizeText(v3)},
		}
		if len(pb.Chapters) != len(want) {
			t.Fatalf("chapters len=%d, want %d", len(pb.Chapters), len(want))
		}
		for i, w := range want {
			got := pb.Chapters[i]
			t.Logf("vol[%d] title=%q is_volume=%t runes=%d sha256=%s", i, got.Title, got.IsVolume, len([]rune(got.Content)), wave29TextHash(got.Content))
			if got.IsVolume {
				t.Errorf("vol[%d] %q marked IsVolume=true; non-empty volume prose would be dropped", i, got.Title)
			}
			if got.Title != w.title || got.Content != w.body {
				t.Errorf("vol[%d] mismatch: title=%q(want %q) content_sha=%s(want %s)", i, got.Title, w.title, wave29TextHash(got.Content), wave29TextHash(w.body))
			}
		}
	})

	t.Run("exact_boundary_50000", func(t *testing.T) {
		v1 := wave29SizedBody("HEAD-50K:", ":MID-50K:", ":TAIL-50K", txtSingleChapterMaxRunes)
		v2 := "HEAD-V2-SHORT\n尾部短卷正文\nTAIL-V2-SHORT"
		raw := "第一卷 满边界\n" + v1 + "\n第二卷 短尾\n" + v2

		// Also verify through file-based parseTXT entry.
		path := filepath.Join(t.TempDir(), "exact50k.txt")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		svc := &ImportService{}
		pb, _, err := svc.parseTXT(ctx, f, info.Size(), "满边界样书")
		if err != nil {
			t.Fatalf("parseTXT failed: %v", err)
		}
		if len(pb.Chapters) != 2 {
			t.Fatalf("chapters len=%d, want 2", len(pb.Chapters))
		}
		if pb.Chapters[0].IsVolume || pb.Chapters[1].IsVolume {
			t.Errorf("exact-boundary volumes marked IsVolume: [0]=%t [1]=%t", pb.Chapters[0].IsVolume, pb.Chapters[1].IsVolume)
		}
		if len([]rune(pb.Chapters[0].Content)) != txtSingleChapterMaxRunes || pb.Chapters[0].Content != v1 {
			t.Errorf("vol[0] runes=%d sha=%s want_sha=%s", len([]rune(pb.Chapters[0].Content)), wave29TextHash(pb.Chapters[0].Content), wave29TextHash(v1))
		}
		if pb.Chapters[1].Content != v2 {
			t.Errorf("vol[1] content mismatch")
		}
	})

	t.Run("over_boundary_split_preserves_first_chunk", func(t *testing.T) {
		v1 := wave29SizedBody("HEAD-OVER1:", ":MID-OVER1:", ":TAIL-OVER1", txtSingleChapterMaxRunes+120)
		v2 := wave29SizedBody("HEAD-OVER2:", ":MID-OVER2:", ":TAIL-OVER2", txtSingleChapterMaxRunes+1)
		raw := "第一卷 越界长卷\n" + v1 + "\n第二卷 临界长卷\n" + v2

		pb, warnings, err := parseTXTRaw(ctx, raw, "长卷样书")
		if err != nil {
			t.Fatalf("parseTXTRaw failed: %v", err)
		}
		t.Logf("chapters=%d warnings=%v", len(pb.Chapters), warnings)
		if len(pb.Chapters) != 4 {
			t.Fatalf("chapters len=%d, want 4", len(pb.Chapters))
		}
		wantTitles := []string{"第一卷 越界长卷", "第一卷 越界长卷 (2)", "第二卷 临界长卷", "第二卷 临界长卷 (2)"}
		for i, wt := range wantTitles {
			ch := pb.Chapters[i]
			t.Logf("chunk[%d] title=%q is_volume=%t runes=%d", i, ch.Title, ch.IsVolume, len([]rune(ch.Content)))
			if ch.IsVolume {
				t.Errorf("chunk[%d] %q marked IsVolume=true (drops first %d runes)", i, ch.Title, txtSingleChapterMaxRunes)
			}
			if ch.Title != wt {
				t.Errorf("chunk[%d] title=%q want %q", i, ch.Title, wt)
			}
		}
		gotV1 := pb.Chapters[0].Content + pb.Chapters[1].Content
		gotV2 := pb.Chapters[2].Content + pb.Chapters[3].Content
		if gotV1 != v1 {
			t.Errorf("spliced v1 mismatch: got_runes=%d sha=%s want_runes=%d sha=%s", len([]rune(gotV1)), wave29TextHash(gotV1), len([]rune(v1)), wave29TextHash(v1))
		}
		if gotV2 != v2 {
			t.Errorf("spliced v2 mismatch: got_runes=%d sha=%s want_runes=%d sha=%s", len([]rune(gotV2)), wave29TextHash(gotV2), len([]rune(v2)), wave29TextHash(v2))
		}
	})

	t.Run("empty_volume_heading_stays_volume_marker", func(t *testing.T) {
		raw := "第一卷 纯卷标题\n\n第二卷 有正文\n正文首标记\n正文尾标记\n\n第三卷 尾空卷\n"
		pb, _, err := parseTXTRaw(ctx, raw, "含空卷样书")
		if err != nil {
			t.Fatalf("parseTXTRaw failed: %v", err)
		}
		if len(pb.Chapters) != 3 {
			t.Fatalf("chapters len=%d, want 3", len(pb.Chapters))
		}
		if !pb.Chapters[0].IsVolume || pb.Chapters[0].Content != "" {
			t.Errorf("ch[0] empty volume must remain IsVolume=true with empty content, got isVol=%t content=%q", pb.Chapters[0].IsVolume, pb.Chapters[0].Content)
		}
		if pb.Chapters[1].IsVolume || pb.Chapters[1].Content != "正文首标记\n正文尾标记" {
			t.Errorf("ch[1] non-empty volume must be readable chapter, got isVol=%t content=%q", pb.Chapters[1].IsVolume, pb.Chapters[1].Content)
		}
		if !pb.Chapters[2].IsVolume || pb.Chapters[2].Content != "" {
			t.Errorf("ch[2] trailing empty volume must remain IsVolume=true with empty content, got isVol=%t content=%q", pb.Chapters[2].IsVolume, pb.Chapters[2].Content)
		}
	})

	t.Run("mixed_chapters_and_preface_unchanged", func(t *testing.T) {
		raw := "书名：混合样书\n\n序言正文。\n\n第一卷 引言\n第一章 初见\n章一正文\n第二章 重逢\n章二正文"
		pb, _, err := parseTXTRaw(ctx, raw, "混合样书")
		if err != nil {
			t.Fatalf("parseTXTRaw failed: %v", err)
		}
		if len(pb.Chapters) != 3 {
			t.Fatalf("chapters len=%d, want 3", len(pb.Chapters))
		}
		if pb.Chapters[0].Title != "序章" || pb.Chapters[0].IsVolume || pb.Chapters[0].Content != "序言正文。\n\n第一卷 引言" {
			t.Errorf("preface changed: %+v", pb.Chapters[0])
		}
		if pb.Chapters[1].Title != "第一章 初见" || pb.Chapters[1].IsVolume || pb.Chapters[1].Content != "章一正文" {
			t.Errorf("ch1 changed: %+v", pb.Chapters[1])
		}
		if pb.Chapters[2].Title != "第二章 重逢" || pb.Chapters[2].IsVolume || pb.Chapters[2].Content != "章二正文" {
			t.Errorf("ch2 changed: %+v", pb.Chapters[2])
		}
	})
}
