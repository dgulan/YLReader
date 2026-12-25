package fetcher

import (
	"context"
	"errors"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"net/http"
	"testing"
)

func TestBatch6YLB040RateLimitTrace(t *testing.T) {
	e := errors.Join(ErrUpstreamError, ErrRateLimit, context.DeadlineExceeded)
	if got := SearchOutcomeCode(0, e); got != "domain_limited" {
		t.Fatal(got)
	}
	if got := SearchOutcomeCode(0, errors.Join(e, context.Canceled)); got != "canceled" {
		t.Fatal(got)
	}
}
func TestBatch6YLB040ExplicitCharset(t *testing.T) {
	for _, c := range []struct {
		hint, text string
		wire       encoding.Encoding
	}{
		{"big5", "繁體中文閱讀", traditionalchinese.Big5}, {" GBK ", "掳ABC", simplifiedchinese.GBK}, {" shift_jis ", "日本語の物語", japanese.ShiftJIS},
	} {
		t.Run(c.hint, func(t *testing.T) {
			raw, e := c.wire.NewEncoder().String(c.text)
			if e != nil {
				t.Fatal(e)
			}
			f, _ := wave32Fetcher(200, http.Header{"Content-Type": {"text/html"}}, raw, 0)
			got, e := f.Get(WithResponseCharset(t.Context(), c.hint), wave32URL, nil)
			if e != nil || string(got.Body) != c.text {
				t.Fatalf("decoded %q want %q err=%v", got.Body, c.text, e)
			}
		})
	}
}
