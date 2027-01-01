package textnorm

import "testing"

// TestFrontendParityVectors locks exact Go NormalizeBook / NormalizeAuthor outputs
// mirrored by frontend/src/views/bookshelf/searchResults.ts (canonicalBookKey / canonicalAuthorKey).
func TestFrontendParityVectors(t *testing.T) {
	bookCases := []struct {
		in   string
		want string
	}{
		{"A\u2028B", "a\u2028b"},
		{"A\u2029B", "a\u2029b"},
		{"e \u0301", "e\u0301"},
		{"ΟΣ", "οσ"},
		{"\u0130", "i"},
		{"《从金刚功\u2060开始 肉身成圣》", "从金刚功开始肉身成圣"},
		{"Ａ 记", "a记"},
	}
	for _, tc := range bookCases {
		if got := NormalizeBook(tc.in); got != tc.want {
			t.Errorf("NormalizeBook(%q) = %q (%x), want %q (%x)", tc.in, got, []byte(got), tc.want, []byte(tc.want))
		}
	}

	authorCases := []struct {
		in   string
		want string
	}{
		{"A\u2028B", "ab"},
		{"A\u2029B", "ab"},
		{"e \u0301", "\u00e9"},
		{"ΟΣ", "οσ"},
		{"\u0130", "i"},
		{"作者：不偷\u200b半日闲（著）", "不偷半日闲"},
		{"不偷\u2060 半日闲", "不偷半日闲"},
		{"不偷\u00AD·半日闲", "不偷半日闲"},
		{"J. K. Rowling", "jkrowling"},
	}
	for _, tc := range authorCases {
		if got := NormalizeAuthor(tc.in); got != tc.want {
			t.Errorf("NormalizeAuthor(%q) = %q (%x), want %q (%x)", tc.in, got, []byte(got), tc.want, []byte(tc.want))
		}
	}
}
