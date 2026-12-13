//go:build integration

package api_test

import "testing"

func TestOPT09TXTStandalonePrologueTitleIsNotDuplicated(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	const rest = "\n\n第一章 启程\n渡口仍有风。\n第二章 海湾\n夜海开始退潮。"
	for _, c := range []struct{ name, prefix, want string }{
		{"exact_prologue", "序章\n江面初亮。", "江面初亮。"},
		{"metadata_then_exact_prologue", "书名：山水记\n作者：合成作者\n\n序章\n\n波光满江。", "波光满江。"},
		{"preface_sentence_control", "序章是旅程的开端。\n登上码头。", "序章是旅程的开端。\n登上码头。"},
		{"named_prologue_control", "序章 雨幕\n小舟起行。", "序章 雨幕\n小舟起行。"},
		{"title_only_preamble_unchanged", "序章", "序章"},
		{"later_mention_kept", "真实引言。\n序章\n随后还有文字。", "真实引言。\n序章\n随后还有文字。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(c.prefix+rest))
			if code != 201 {
				t.Fatalf("import %d %s", code, raw)
			}
			book := decodeImport(t, raw)
			id := book.Book.ID.String()
			if code, toc := getChapters(t, base, token, id, ""); code != 200 || toc.Total != 3 || len(toc.Items) != 3 || toc.Items[0].Title != "序章" || toc.Items[1].Title != "第一章 启程" || toc.Items[2].Title != "第二章 海湾" {
				t.Fatalf("directory identity %d %+v", code, toc)
			}
			if s, body := getContent(t, base, token, id, "?chapter_index=0"); s != 200 || body.Content != c.want {
				t.Fatalf("OPT09_TXT_PROLOGUE_DUPLICATE_HEADING: got %d %q want %q", s, body.Content, c.want)
			}
			if s, body := getContent(t, base, token, id, "?chapter_index=1"); s != 200 || body.Content != "渡口仍有风。" {
				t.Fatalf("first numbered body %d %q", s, body.Content)
			}
		})
	}
}
