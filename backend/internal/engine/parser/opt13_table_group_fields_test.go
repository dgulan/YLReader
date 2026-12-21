package parser

import (
	"context"
	"testing"
)

func TestOPT13TableGroupKeepsChapterFields(t *testing.T) {
	const body = `<table><thead><tr><th><a href="/front">序言</a></th></tr></thead><tbody><tr><td><a href="/a">第一章</a></td></tr><tr><td><a href="/b">第二章</a></td></tr></tbody><tfoot><tr><td><a href="/last">尾声</a></td></tr></tfoot></table><div class="regular"><a href="/c">第三章</a></div>`
	for _, c := range []struct{ name, list, link, title, wantTitle, wantURL string }{
		{"header_group", "thead", "th a@href", "th a@text", "序言", "/front"},
		{"body_group", "tbody", "td a@href", "td a@text", "第一章", "/a"},
		{"footer_group", "tfoot", "td a@href", "td a@text", "尾声", "/last"},
		{"individual_row_control", "tbody tr.0", "td a@href", "td a@text", "第一章", "/a"},
		{"ordinary_div_control", ".regular", "a@href", "a@text", "第三章", "/c"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := New(nil)
			ctx := context.Background()
			list, err := e.EvalListNodes(ctx, c.list, body)
			if err != nil || len(list) != 1 {
				t.Fatalf("list identity: count=%d err=%v", len(list), err)
			}
			url, err := e.EvalField(ctx, list[0], c.link)
			if url != c.wantURL || err != nil {
				t.Errorf("OPT13_TABLE_GROUP_FIELDS link got %q want %q (%v)", url, c.wantURL, err)
			}
			title, err := e.EvalField(ctx, list[0], c.title)
			if title != c.wantTitle || err != nil {
				t.Errorf("OPT13_TABLE_GROUP_FIELDS title got %q want %q (%v)", title, c.wantTitle, err)
			}
		})
	}
}
