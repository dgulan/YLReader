package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestOPT13QuotedJSONMembersKeepLiteralChapterKeys(t *testing.T) {
	const doc = `{"book.title":"星河","book":{"title":"其他书"},"plain":"普通","chapters":[{"chapter.title":"第一章","plain":"旧A"},{"chapter.title":"第二章","plain":"旧B"}]}`
	for _, c := range []struct {
		name, rule string
		want       []string
	}{
		{"root_literal_member", `$["book.title"]`, []string{"星河"}},
		{"indexed_literal_member", `$.chapters[1]["chapter.title"]`, []string{"第二章"}},
		{"array_literal_member", `$.chapters[*]["chapter.title"]`, []string{"第一章", "第二章"}},
		{"ordinary_nested_member_control", `$.book.title`, []string{"其他书"}},
		{"existing_index_control", `$.chapters[1].plain`, []string{"旧B"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := New(nil).EvalList(context.Background(), c.rule, doc)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("OPT13_QUOTED_JSON_MEMBER: got %q want %q err %v", got, c.want, err)
			}
		})
	}
}
