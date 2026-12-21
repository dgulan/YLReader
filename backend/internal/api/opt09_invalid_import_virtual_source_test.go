//go:build integration

package api_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"testing"
)

func TestOPT09VolumeOnlyImportRejectsBeforeCreatingVirtualSource(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	for _, c := range []struct {
		name, file  string
		invalid     []byte
		preexisting bool
	}{
		{"fresh_txt_volume_only", "volume.txt", []byte("第一卷 河岸\n第二卷 山间\n"), false},
		{"fresh_epub_volume_only", "volume.epub", buildEPUB(t, "目录样本", "作者", []epubChapter{{Title: "卷一", Volume: true}}, nil), false},
		{"existing_reader_state_unchanged", "volume-existing.txt", []byte("第一卷 河岸\n第二卷 山间\n"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			count := func(query string) int {
				t.Helper()
				var n int
				if err := db.QueryRow(t.Context(), query, uid).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			sources := func() int { return count("select count(*) from book_sources where user_id=$1 and book_source_type=3") }
			books := func() int { return count("select count(*) from books where user_id=$1") }
			var existing uuid.UUID
			before := 0
			if c.preexisting {
				code, raw := importBook(t, base, token, "keep.txt", nil, nil, []byte("真实已保存的正文。"))
				if code != 201 {
					t.Fatalf("seed import %d %s", code, raw)
				}
				existing = decodeImport(t, raw).Book.ID
				before = 1
			}
			if sources() != before || books() != before {
				t.Fatalf("fixture original local state %d %d", sources(), books())
			}
			code, raw := importBook(t, base, token, c.file, nil, nil, c.invalid)
			var problem struct{ Error struct{ Code string } }
			if err := json.Unmarshal(raw, &problem); err != nil || code != http.StatusBadRequest || problem.Error.Code != "validation_error" {
				t.Fatalf("existing import failure contract %d %s %v", code, raw, err)
			}
			if ns, nb := sources(), books(); ns != before || nb != before {
				t.Errorf("OPT09_INVALID_IMPORT_CREATED_VIRTUAL_SOURCE: before %d, sources %d and books %d", before, ns, nb)
			}
			if c.preexisting {
				if s, v := getContent(t, base, token, existing.String(), "?chapter_index=0"); s != 200 || v.Content != "真实已保存的正文。" {
					t.Fatalf("existing reader state %d %q", s, v.Content)
				}
			} else {
				if s, raw := importBook(t, base, token, "valid-after.txt", nil, nil, []byte("后来成功的正文。")); s != 201 || sources() != 1 || books() != 1 {
					t.Fatalf("valid retry %d %s", s, raw)
				}
			}
		})
	}
}
