//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
)

func opt08EPUBWithoutLastNCXEntry(t *testing.T, src []byte) []byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	var dst bytes.Buffer
	w := zip.NewWriter(&dst)
	changed := 0
	for _, f := range z.File {
		if f.Name != "OEBPS/toc.ncx" {
			if err := w.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		const last = `<navPoint id="np4"><navLabel><text>Last spine only</text></navLabel><content src="ch4.xhtml"/></navPoint>`
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		closeErr := r.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("read NCX %v/%v", err, closeErr)
		}
		if strings.Count(string(data), last) != 1 {
			t.Fatal("fixture expected one final NCX item")
		}
		k, err := w.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(k, strings.Replace(string(data), last, "", 1)); err != nil {
			t.Fatal(err)
		}
		changed++
	}
	if changed != 1 {
		t.Fatal("fixture wanted exactly one NCX rewrite")
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return dst.Bytes()
}

func TestOPT08EPUBFallbackNumberIgnoresVolume(t *testing.T) {
	for _, tc := range []struct {
		name          string
		volume, spine bool
		labels        []string
	}{
		{"ncx_blank_after_volume", true, false, []string{"上卷", "第 1 节", "中间章节", "Last spine only"}},
		{"spine_only_after_volume", true, true, []string{"上卷", "第 1 节", "中间章节", "第 3 节"}},
		{"no_volume_control", false, false, []string{"第 1 节", "中间章节", "Last spine only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chapters []epubChapter
			if tc.volume {
				chapters = append(chapters, epubChapter{Title: "上卷", Volume: true})
			}
			chapters = append(chapters, []epubChapter{{Title: "", Content: "开头正文。"}, {Title: "中间章节", Content: "中间正文。"}, {Title: "Last spine only", Content: "最后正文。"}}...)
			data := buildEPUB(t, tc.name, "合成作者", chapters, nil)
			if tc.spine {
				data = opt08EPUBWithoutLastNCXEntry(t, data)
			}
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			code, raw := importBook(t, base, token, tc.name+".epub", nil, nil, data)
			if code != http.StatusCreated {
				t.Fatalf("EPUB import %d %s", code, raw)
			}
			doc := decodeImport(t, raw)
			code, raw = doJSON(t, http.MethodGet, base+"/books/"+doc.Book.ID.String()+"/chapters", token, nil)
			var got api.ChapterList
			if err := json.Unmarshal(raw, &got); code != 200 || err != nil || doc.ChapterCount != 3 || len(got.Items) != len(tc.labels) {
				t.Fatalf("directory shape %d %v: %s", code, err, raw)
			}
			j := 0
			for i, ch := range got.Items {
				if i == 0 && tc.volume {
					if !ch.IsVolume || ch.ChapterIndex != nil {
						t.Fatal("volume became readable")
					}
				} else {
					if ch.IsVolume || ch.ChapterIndex == nil || *ch.ChapterIndex != j {
						t.Fatalf("incorrect readable index: %+v", ch)
					}
					want := []string{"开头正文。", "中间正文。", "最后正文。"}[j]
					code, b := getContent(t, base, token, doc.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", j))
					if code != 200 || !strings.HasSuffix(b.Content, want) {
						t.Fatalf("body ordering %d %q", code, b.Content)
					}
					j++
				}
				if ch.Title != tc.labels[i] {
					t.Errorf("OPT08_VOLUME_SHIFTED_FALLBACK_LABEL: row %d got=%q want=%q", i, ch.Title, tc.labels[i])
				}
			}
		})
	}
}
