package fetcher

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

const wave32URL = "https://books.fixture.invalid/"

type wave32Body struct {
	*strings.Reader
	bytesRead int
	closed    int
}

func (b *wave32Body) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.bytesRead += n
	return n, err
}

func (b *wave32Body) Close() error {
	b.closed++
	return nil
}

func wave32Fetcher(status int, header http.Header, body string, limit int64) (*Fetcher, *[]*wave32Body) {
	f := New(Config{MaxBodyBytes: limit, backoff: func(int) time.Duration { return 0 }})
	var attempts []*wave32Body
	f.client.Transport = challengeTransport(func(r *http.Request) (*http.Response, error) {
		b := &wave32Body{Reader: strings.NewReader(body)}
		attempts = append(attempts, b)
		return &http.Response{StatusCode: status, Header: header, Body: b, Request: r}, nil
	})
	return f, &attempts
}

func TestWave32Charset(t *testing.T) {
	const plain = "中文世界目次"
	const falseMeta = "<script charset=GBK>const text = '<meta charset=big5>';</script><!-- <meta charset=big5> --><div data-charset=gbk>"
	const actualMeta = falseMeta + "<MeTa ChArSeT = 'bIg5'>"
	const pragma = "<META CONTENT=\"text/html; CHARSET='GBK'\" HTTP-EQUIV='Content-Type' />"
	const quotedWindow = "<meta charset=big5>"
	outside := strings.Repeat(" ", 1024) + quotedWindow + plain
	for _, tc := range []struct {
		name, text, hint, contentType string
		wire                         encoding.Encoding
	}{
		{"uppercase-GBK", "掳与目录", "GBK", "text/html", simplifiedchinese.GBK},
		{"uppercase-GBK-distinguishes-UTF8-heuristic", "掳ABC", "GBK", "", simplifiedchinese.GBK},
		{"uppercase-UTF8", strings.Repeat(" ", 1024) + plain, "UTF-8", "", nil},
		{"utf8-alias", strings.Repeat(" ", 1024) + plain, "uTf8", "", nil},
		{"lowercase-utf8-hint", strings.Repeat(" ", 1024) + plain, "utf-8", "", nil},
		{"lowercase-gbk", "掳ABC", "gbk", "", simplifiedchinese.GBK},
		{"lowercase-gb2312", "掳ABC", "gb2312", "", simplifiedchinese.GBK},
		{"lowercase-gb18030", plain + "𠀀", "gb18030", "", simplifiedchinese.GB18030},
		{"existing-big5-header", plain, "", "text/html; charset=big5", traditionalchinese.Big5},
		{"normal-utf8", plain, "", "", nil},
		{"script-comment-and-attribute-are-not-meta", falseMeta + plain, "", "text/html", simplifiedchinese.GBK},
		{"genuine-meta-over-hint-and-script", actualMeta + plain, "gbk", "text/html", traditionalchinese.Big5},
		{"meta-pragma-over-hint", pragma + plain, "gb18030", "text/html", simplifiedchinese.GBK},
		{"http-header-over-meta-and-hint", actualMeta + plain, "big5", "text/html; charset=utf-8", nil},
		{"meta-outside-1024", outside, "gbk", "text/html", simplifiedchinese.GBK},
		{"meta-tag-ends-beyond-window", strings.Repeat(" ", 1024-len(quotedWindow)+1) + quotedWindow + plain, "gbk", "text/html", simplifiedchinese.GBK},
		{"meta-tag-ends-at-window", strings.Repeat(" ", 1024-len(quotedWindow)) + quotedWindow + plain, "gbk", "text/html", traditionalchinese.Big5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.text
			if tc.wire != nil {
				var err error
				body, err = tc.wire.NewEncoder().String(body)
				if err != nil {
					t.Fatal(err)
				}
			}
			f, attempts := wave32Fetcher(http.StatusOK, http.Header{"Content-Type": {tc.contentType}}, body, 0)
			res, err := f.Get(WithResponseCharset(t.Context(), tc.hint), wave32URL, nil)
			if err != nil || len(*attempts) != 1 {
				t.Fatalf("unexpected attempts=%d err=%v", len(*attempts), err)
			}
			b := (*attempts)[0]
			if b.closed != 1 || b.bytesRead != len(body) {
				t.Fatalf("read=%d want=%d closes=%d", b.bytesRead, len(body), b.closed)
			}
			got, want := strings.TrimLeft(string(res.Body), " "), strings.TrimLeft(tc.text, " ")
			t.Logf("wire_bytes=%d utf8_suffix=%q expected_suffix=%q attempts=1 closes=1", len(body), got, want)
			if string(res.Body) != tc.text {
				t.Fatalf("decoded %q, want %q", got, want)
			}
		})
	}

	t.Run("bom-precedes-http-and-hint", func(t *testing.T) {
		f, _ := wave32Fetcher(http.StatusOK, http.Header{"Content-Type": {"text/html; charset=big5"}}, "\xEF\xBB\xBF"+plain, 0)
		res, err := f.Get(WithResponseCharset(t.Context(), "gbk"), wave32URL, nil)
		if err != nil || res == nil || string(res.Body) != "\uFEFF"+plain {
			t.Fatalf("BOM precedence: response=%v err=%v", res, err)
		}
	})
	t.Run("existing-malformed-utf8-replacement", func(t *testing.T) {
		f, _ := wave32Fetcher(http.StatusOK, http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, "中\xff文", 0)
		res, err := f.Get(t.Context(), wave32URL, nil)
		if err != nil || res == nil || string(res.Body) != "中\ufffd文" {
			t.Fatalf("malformed bytes policy: response=%v err=%v", res, err)
		}
	})
	t.Run("decoded-budget-still-enforced", func(t *testing.T) {
		wire, err := simplifiedchinese.GBK.NewEncoder().String("中文")
		if err != nil {
			t.Fatal(err)
		}
		f, attempts := wave32Fetcher(http.StatusOK, http.Header{"Content-Type": {"text/plain; charset=gbk"}}, wire, 4)
		resp, err := f.Get(t.Context(), wave32URL, nil)
		if resp != nil || !errors.Is(err, ErrBodyTooLarge) || len(*attempts) != 1 || (*attempts)[0].closed != 1 {
			t.Fatalf("decoded limit: response=%v attempts=%d err=%v", resp, len(*attempts), err)
		}
		t.Logf("scaled decode limit=4 raw_bytes=%d attempts=1 closes=1 error=%v", (*attempts)[0].bytesRead, err)
	})
}

func TestWave32ChallengeWindow(t *testing.T) {
	const window = 64 << 10
	const marker = "cf-browser-verification"
	cfHTML := http.Header{"Server": {"Cloudflare"}, "Content-Type": {"text/html"}}
	padded := func(offset int) string { return strings.Repeat(" ", offset) + marker }
	for _, tc := range []struct {
		name                 string
		status               int
		header               http.Header
		body                 string
		limit                int64
		wantChallenge        bool
		wantCalls, wantReads int
	}{
		{"short", 503, cfHTML, marker, 0, true, 1, len(marker)},
		{"between-4k-and-64k", 503, cfHTML, padded(8192), 0, true, 1, 8192 + len(marker)},
		{"ends-at-64k", 503, cfHTML, padded(window - len(marker)), 0, true, 1, window},
		{"beyond-64k", 503, cfHTML, padded(window), 0, false, 3, window},
		{"ordinary-5xx", 503, cfHTML, "maintenance", 0, false, 3, len("maintenance")},
		{"ordinary-long-5xx", 502, nil, strings.Repeat("x", window+11), 0, false, 3, window},
		{"403-body", 403, cfHTML, marker, 0, true, 1, len(marker)},
		{"explicit-header-no-read", 503, http.Header{"Cf-Mitigated": {"challenge"}}, marker, 0, true, 1, 0},
		{"smaller-configured-response-budget", 503, cfHTML, padded(4096), 16, false, 3, 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, attempts := wave32Fetcher(tc.status, tc.header, tc.body, tc.limit)
			res, err := f.Get(t.Context(), wave32URL, nil)
			var status *HTTPStatusError
			isChallenge := errors.Is(err, ErrChallengeRequired)
			hasStatus := errors.As(err, &status)
			reads := make([]int, 0, len(*attempts))
			for _, b := range *attempts {
				reads = append(reads, b.bytesRead)
				if b.closed != 1 {
					t.Errorf("response close count=%d", b.closed)
				}
			}
			t.Logf("status=%d attempts=%d read_per_attempt=%v challenge=%t error=%v", tc.status, len(*attempts), reads, isChallenge, err)
			if res != nil || isChallenge != tc.wantChallenge || !errors.Is(err, ErrUpstreamError) || len(*attempts) != tc.wantCalls {
				t.Errorf("want challenge=%t attempts=%d", tc.wantChallenge, tc.wantCalls)
			}
			if !tc.wantChallenge && (!hasStatus || status.StatusCode != tc.status) {
				t.Errorf("missing HTTP status %d in error", tc.status)
			}
			for _, n := range reads {
				if n != tc.wantReads {
					t.Errorf("read bytes %d, want %d", n, tc.wantReads)
				}
			}
		})
	}
	t.Run("ordinary-success-unaffected", func(t *testing.T) {
		f, attempts := wave32Fetcher(http.StatusOK, http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, "中文正文", 0)
		res, err := f.Get(t.Context(), wave32URL, nil)
		if err != nil || res == nil || string(res.Body) != "中文正文" || len(*attempts) != 1 || (*attempts)[0].closed != 1 {
			t.Fatalf("success response=%v attempts=%d err=%v", res, len(*attempts), err)
		}
	})
	t.Run("cancel-during-read-closes-and-does-not-retry", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		body := &wave32CancelBody{ctx: ctx, cancel: cancel}
		calls := 0
		f := New(Config{backoff: func(int) time.Duration { return time.Second }})
		f.client.Transport = challengeTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: body, Request: r}, nil
		})
		res, err := f.Get(ctx, wave32URL, nil)
		t.Logf("attempts=%d reads=%d closes=%d error=%v", calls, body.reads, body.closed, err)
		if res != nil || !errors.Is(err, context.Canceled) || calls != 1 || body.reads != 1 || body.closed != 1 {
			t.Fatal("canceled prefix read did not stop and close")
		}
	})
}

type wave32CancelBody struct {
	ctx    context.Context
	cancel context.CancelFunc
	reads  int
	closed int
}

func (b *wave32CancelBody) Read([]byte) (int, error) {
	b.reads++
	b.cancel()
	return 0, b.ctx.Err()
}

func (b *wave32CancelBody) Close() error {
	b.closed++
	return nil
}

