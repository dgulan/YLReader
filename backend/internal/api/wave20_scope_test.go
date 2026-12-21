//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/encoding/simplifiedchinese"

	"yreader/backend/internal/api"
)

const wave20Container = `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`

func wave20Zip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func wave20Library(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID) string {
	t.Helper()
	return dbString(t, pool, `SELECT jsonb_build_array(
	  (SELECT jsonb_agg(to_jsonb(b) ORDER BY b.id) FROM books b WHERE b.user_id=$1),
	  (SELECT jsonb_agg(to_jsonb(s) ORDER BY s.id) FROM book_sources s WHERE s.user_id=$1),
	  (SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM book_source_mappings m JOIN books b ON b.id=m.book_id WHERE b.user_id=$1),
	  (SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM chapters c JOIN books b ON b.id=c.book_id WHERE b.user_id=$1),
	  (SELECT jsonb_agg(to_jsonb(p) ORDER BY p.id) FROM reading_progress p WHERE p.user_id=$1)
	)::text`, uid)
}

func TestWave20CF0050MalformedEPUB(t *testing.T) {
	bad := []struct {
		name string
		data []byte
	}{
		{"truncated_zip", []byte{'P', 'K', 3, 4, 0, 0}},
		{"missing_container", wave20Zip(t, map[string]string{"stub": "data"})},
		{"malformed_container", wave20Zip(t, map[string]string{"META-INF/container.xml": "<container>"})},
		{"empty_rootfiles", wave20Zip(t, map[string]string{"META-INF/container.xml": "<container/>"})},
		{"missing_opf", wave20Zip(t, map[string]string{"META-INF/container.xml": wave20Container})},
		{"malformed_opf", wave20Zip(t, map[string]string{"META-INF/container.xml": wave20Container, "OEBPS/content.opf": "<package>"})},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			wave20RejectImport(t, "bad.epub", tc.data)
		})
	}
}

func wave20RejectImport(t *testing.T, name string, data []byte) {
	t.Helper()
	var root string
	ts, pool := newTestServerOpt(t, nil, func(d *api.Deps) {
		root = d.Storage.(interface{ Root() string }).Root()
	})
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, pool)
	token := login(t, base, user, pw)
	other, otherName, otherPW := seedUser(t, pool)
	otherToken := login(t, base, otherName, otherPW)
	if status, _ := importBook(t, base, otherToken, "existing.txt", nil, nil, []byte("Existing unrelated chapter.")); status != 201 {
		t.Fatalf("unrelated fixture HTTP=%d", status)
	}
	otherBefore := wave20Library(t, pool, other)
	before := wave20Library(t, pool, uid)
	filesBefore := wave20Files(t, root)
	status, body := importBook(t, base, token, name, nil, nil, data)
	after := wave20Library(t, pool, uid)
	storageUnchanged := reflect.DeepEqual(filesBefore, wave20Files(t, root))
	otherUnchanged := otherBefore == wave20Library(t, pool, other)
	var result api.ErrorResponse
	_ = json.Unmarshal(body, &result)
	t.Logf("HTTP=%d code=%s SQL_unchanged=%t storage_unchanged=%t unrelated_tenant_unchanged=%t", status, result.Error.Code, after == before, storageUnchanged, otherUnchanged)
	if status != http.StatusBadRequest || result.Error.Code != "validation_error" || after != before || !storageUnchanged || !otherUnchanged {
		t.Errorf("expected validation_error with zero writes; SQL before=%s after=%s", before, after)
	}
}

func wave20Files(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

type wave20Chapter struct{ title, index, body string }

func wave20ReadImported(t *testing.T, pool *pgxpool.Pool, base, token, filename string, uid uuid.UUID, data []byte, want []wave20Chapter) {
	t.Helper()
	status, raw := importBook(t, base, token, filename, nil, nil, data)
	if status != 201 {
		t.Fatalf("HTTP=%d body=%s", status, raw)
	}
	res := decodeImport(t, raw)
	id := res.Book.ID
	source := localSourceIDOf(t, pool, uid)
	book := dbString(t, pool, `SELECT concat_ws('|',id,user_id,active_source_id,book_type,status,total_chapters,file_hash) FROM books WHERE id=$1`, id)
	count := 0
	for _, ch := range want {
		if ch.index != "volume" {
			count++
		}
	}
	wantBook := fmt.Sprintf("%s|%s|%s|local|unknown|%d|%s", id, uid, source, count, res.FileHash)
	rows, err := pool.Query(t.Context(), `SELECT title,COALESCE(chapter_index::text,'volume'),source_id,sort_order
		FROM chapters WHERE book_id=$1 ORDER BY sort_order`, id)
	if err != nil {
		t.Fatal(err)
	}
	var got []wave20Chapter
	for rows.Next() {
		var ch wave20Chapter
		var sid uuid.UUID
		var ordinal int
		if err := rows.Scan(&ch.title, &ch.index, &sid, &ordinal); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if sid != source || ordinal != len(got) {
			t.Errorf("chapter ownership/order source=%s order=%d", sid, ordinal)
		}
		got = append(got, ch)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	mapping := dbString(t, pool, `SELECT concat_ws('|',book_id,source_id) FROM book_source_mappings WHERE book_id=$1`, id)
	progress := dbInt(t, pool, `SELECT count(*) FROM reading_progress WHERE book_id=$1`, id)
	t.Logf("HTTP=%d book=%s mapping=%s progress_rows=%d chapter_rows=%v", status, book, mapping, progress, got)
	if id == uuid.Nil || book != wantBook || res.ChapterCount != count || mapping != fmt.Sprintf("%s|%s", id, source) || progress != 0 || len(got) != len(want) {
		t.Fatalf("wrong persisted import shape; expected book=%s, readable=%d, rows=%v", wantBook, count, want)
	}
	for i, ch := range want {
		if got[i].title != ch.title || got[i].index != ch.index {
			t.Errorf("row %d got %v, want title=%q index=%s", i, got[i], ch.title, ch.index)
		}
		if ch.index == "volume" {
			continue
		}
		code, body := doJSON(t, http.MethodGet, base+"/books/"+id.String()+"/content?chapter_index="+ch.index, token, nil)
		var content struct {
			Content string `json:"content"`
		}
		if code != 200 || json.Unmarshal(body, &content) != nil || content.Content != ch.body {
			t.Errorf("content index %s HTTP=%d got=%q want=%q body=%s", ch.index, code, content.Content, ch.body, body)
		}
	}
}

func TestWave20CF0051EPUBTOC(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, pool)
	token := login(t, base, user, pw)
	for _, variant := range []string{"epub3_nav", "epub2_spine", "epub2_media"} {
		t.Run(variant, func(t *testing.T) {
			manifest := `<item id="chapter" href="Text/ch.xhtml" media-type="application/xhtml+xml"/><item id="other" href="Text/other.xhtml" media-type="application/xhtml+xml"/>`
			var tocAttr, tocPath, tocDoc string
			if variant == "epub3_nav" {
				tocPath = "OEBPS/Nav/nav.xhtml"
				manifest += `<item id="nav" href="Nav/nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>`
				tocDoc = `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><span>Volume title</span><ol><li><a href="../Text/ch.xhtml#part">Novel title</a></li><li><a href="/OEBPS/Text/other.xhtml">Root title</a></li></ol></li></ol></nav></body></html>`
			} else {
				tocPath = "OEBPS/Nav/toc.ncx"
				manifest += `<item id="actual" href="Nav/toc.ncx" media-type="application/x-dtbncx+xml"/>`
				if variant == "epub2_spine" {
					tocAttr = ` toc="actual"`
					manifest = `<item id="decoy" href="else.ncx" media-type="application/x-dtbncx+xml"/>` + manifest
				}
				tocDoc = `<ncx><navMap><navPoint><navLabel><text>Volume title</text></navLabel><navPoint><navLabel><text>Novel title</text></navLabel><content src="../Text/ch.xhtml#part"/></navPoint><navPoint><navLabel><text>Root title</text></navLabel><content src="/OEBPS/Text/other.xhtml"/></navPoint></navPoint></navMap></ncx>`
			}
			data := wave20Zip(t, map[string]string{
				"META-INF/container.xml": wave20Container,
				"OEBPS/content.opf":      `<package><metadata><title>` + variant + `</title></metadata><manifest>` + manifest + `</manifest><spine` + tocAttr + `><itemref idref="chapter"/><itemref idref="other"/></spine></package>`,
				tocPath:                  tocDoc,
				"OEBPS/Text/ch.xhtml":    `<html><body><p>Contents one</p></body></html>`,
				"OEBPS/Text/other.xhtml": `<html><body><p>Contents two</p></body></html>`,
			})
			want := []wave20Chapter{{"Novel title", "0", "Contents one"}, {"Root title", "1", "Contents two"}}
			if variant != "epub3_nav" {
				want = append([]wave20Chapter{{"Volume title", "volume", ""}}, want...)
			}
			wave20ReadImported(t, pool, base, token, variant+".epub", uid, data, want)
		})
	}
}

func TestWave20CF0078TXTEncoding(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"invalid_utf8_bom", []byte{0xef, 0xbb, 0xbf, 0xff, 'X'}},
		{"odd_utf16_bom", []byte{0xff, 0xfe, 'X'}},
		{"unpaired_utf16_surrogate", []byte{0xfe, 0xff, 0xd8, 0x00, 0, 0x41}},
		{"binary_control_bytes", []byte{0x01, 0x02, 0x03, 0x04}},
	} {
		t.Run(tc.name, func(t *testing.T) { wave20RejectImport(t, "encoding.txt", tc.data) })
	}

	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, pool)
	token := login(t, base, user, pw)
	text := "第一章 开始\n正文一\n第二章 继续\n正文二"
	padding := strings.Repeat("导", 190)
	nul := []byte("第一章 开始\n" + padding + "\n第二章 继\x00续\n正文二")
	want := []wave20Chapter{{"第一章 开始", "0", "正文一"}, {"第二章 继续", "1", "正文二"}}
	t.Run("nul_after_sniff", func(t *testing.T) {
		wave20ReadImported(t, pool, base, token, "nul.txt", uid, nul, []wave20Chapter{{"第一章 开始", "0", padding}, {"第二章 继续", "1", "正文二"}})
	})
	for _, be := range []bool{false, true} {
		name := "utf16le"
		var order binary.AppendByteOrder = binary.LittleEndian
		data := []byte{0xff, 0xfe}
		if be {
			name = "utf16be"
			order = binary.BigEndian
			data = []byte{0xfe, 0xff}
		}
		for _, unit := range utf16.Encode([]rune(text)) {
			data = order.AppendUint16(data, unit)
		}
		t.Run(name, func(t *testing.T) { wave20ReadImported(t, pool, base, token, name+".txt", uid, data, want) })
	}
	gb, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("gb18030", func(t *testing.T) { wave20ReadImported(t, pool, base, token, "gb.txt", uid, gb, want) })
}

func TestWave20CF0079TXTPreface(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, pool)
	token := login(t, base, user, pw)
	t.Run("preserved_preface", func(t *testing.T) {
		preface := strings.Repeat("这是序言。", 100)
		data := []byte("书名：示例\n作者: 作者甲\n简介：简介甲\n\n" + preface + "\n\n第一章 开始\n正文甲\n第二章 航行\n正文乙")
		wave20ReadImported(t, pool, base, token, "preface.txt", uid, data, []wave20Chapter{
			{"序章", "0", preface}, {"第一章 开始", "1", "正文甲"}, {"第二章 航行", "2", "正文乙"},
		})
	})
	t.Run("metadata_only", func(t *testing.T) {
		wave20ReadImported(t, pool, base, token, "metadata.txt", uid, []byte("书名：示例\n\n第一章 开始\n甲\n第二章 航行\n乙"), []wave20Chapter{
			{"第一章 开始", "0", "甲"}, {"第二章 航行", "1", "乙"},
		})
	})
	t.Run("no_chapter_headers", func(t *testing.T) {
		wave20ReadImported(t, pool, base, token, "plain.txt", uid, []byte("没有分章\n纯文本。"), []wave20Chapter{
			{"plain", "0", "没有分章\n纯文本。"},
		})
	})
}

func TestWave20CF0392Logout(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, pool)
	pair := wave19Pair(t, base, user, pw)
	other, otherUser, otherPW := seedUser(t, pool)
	wave19Pair(t, base, otherUser, otherPW)
	sessions := func(id uuid.UUID) string {
		return dbString(t, pool, `SELECT jsonb_agg(to_jsonb(s) ORDER BY id)::text FROM auth_sessions s WHERE user_id=$1`, id)
	}
	otherBefore := sessions(other)
	before := sessions(uid)
	for _, tc := range []struct {
		name  string
		token string
		body  []byte
		want  int
		code  string
	}{
		{"empty", pair.AccessToken, nil, 204, ""},
		{"empty_object", pair.AccessToken, []byte("{}"), 204, ""},
		{"null", pair.AccessToken, []byte("null"), 400, "validation_error"},
		{"missing_field", pair.AccessToken, []byte(`{"unused":true}`), 204, ""},
		{"malformed_json", pair.AccessToken, []byte("{"), 400, "validation_error"},
		{"unauthenticated", "", nil, 401, "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doJSON(t, http.MethodPost, base+"/auth/logout", tc.token, tc.body)
			unchanged := sessions(uid) == before && sessions(other) == otherBefore
			var result api.ErrorResponse
			_ = json.Unmarshal(body, &result)
			t.Logf("HTTP=%d code=%s both_session_sets_unchanged=%t", status, result.Error.Code, unchanged)
			if status != tc.want || string(result.Error.Code) != tc.code || !unchanged {
				t.Error("unexpected logout response or session mutation")
			}
		})
	}
	t.Run("normal_rotation_and_logout", func(t *testing.T) {
		status, body := doJSON(t, http.MethodPost, base+"/auth/refresh", "", mustJSON(t, map[string]string{"refresh_token": pair.RefreshToken}))
		var next api.TokensResponse
		if status != 200 || json.Unmarshal(body, &next) != nil || next.User.Id != uid || next.RefreshToken == "" || next.AccessToken == "" {
			t.Fatalf("rotation HTTP=%d", status)
		}
		row := dbString(t, pool, `SELECT id::text FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NULL`, uid)
		previous := dbString(t, pool, `SELECT id::text FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NOT NULL`, uid)
		if row == previous {
			t.Fatal("rotation did not create a distinct session")
		}
		invariants := func() string {
			return dbString(t, pool, `SELECT jsonb_agg(to_jsonb(s)-'revoked_at' ORDER BY id)::text FROM auth_sessions s WHERE user_id=$1`, uid)
		}
		oldRevoked := dbString(t, pool, `SELECT revoked_at::text FROM auth_sessions WHERE id=$1::uuid`, previous)
		prior := invariants()
		status, _ = doJSON(t, http.MethodPost, base+"/auth/logout", next.AccessToken, mustJSON(t, map[string]string{"refresh_token": next.RefreshToken}))
		revoked := dbInt(t, pool, `SELECT count(*) FROM auth_sessions WHERE id=$1::uuid AND user_id=$2 AND revoked_at IS NOT NULL`, row, uid)
		untouched := sessions(other) == otherBefore && invariants() == prior && dbString(t, pool, `SELECT revoked_at::text FROM auth_sessions WHERE id=$1::uuid`, previous) == oldRevoked
		t.Logf("rotation HTTP=200 prior_session_id=%s logout HTTP=%d replacement_session_id=%s exact_revoked=%d other_state_unchanged=%t", previous, status, row, revoked, untouched)
		if status != 204 || revoked != 1 || !untouched {
			t.Error("logout must revoke exactly the submitted live refresh session")
		}
	})
}
