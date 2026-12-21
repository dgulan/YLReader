package fetcher

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestWave32R1ResponseBudget(t *testing.T) {
	long := strings.Repeat("x", (64<<10)+1)
	for _, tc := range []struct {
		name, body              string
		header                  http.Header
		configured, image       int64
		wantBytes, wantAttempts int
		challenge               bool
	}{
		{name: "image-8k", body: long, image: 8192, wantBytes: 8192, wantAttempts: 3},
		{name: "image-16", body: long, image: 16, wantBytes: 16, wantAttempts: 3},
		{name: "configured-cap-smaller", body: long, configured: 32, image: 8192, wantBytes: 32, wantAttempts: 3},
		{name: "plain-get", body: long, wantBytes: 64 << 10, wantAttempts: 3},
		{name: "short-body", body: "short", image: 8192, wantBytes: 5, wantAttempts: 3},
		{name: "header-no-body", body: long, image: 16, header: http.Header{"Cf-Mitigated": {"challenge"}}, wantAttempts: 1, challenge: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, attempts := wave32Fetcher(http.StatusServiceUnavailable, tc.header, tc.body, tc.configured)
			var res *Response
			var err error
			if tc.image > 0 {
				res, err = f.GetImage(t.Context(), wave32URL, nil, tc.image)
			} else {
				res, err = f.Get(t.Context(), wave32URL, nil)
			}
			var status *HTTPStatusError
			t.Logf("attempts=%d error=%v", len(*attempts), err)
			if res != nil || len(*attempts) != tc.wantAttempts || !errors.Is(err, ErrUpstreamError) || errors.Is(err, ErrChallengeRequired) != tc.challenge {
				t.Fatalf("unexpected response=%v attempts=%d error=%v", res, len(*attempts), err)
			}
			if !tc.challenge && (!errors.As(err, &status) || status.StatusCode != http.StatusServiceUnavailable) {
				t.Fatalf("ordinary upstream status lost: %v", err)
			}
			for _, b := range *attempts {
				t.Logf("read_bytes=%d closes=%d", b.bytesRead, b.closed)
				if b.bytesRead != tc.wantBytes || b.closed != 1 {
					t.Errorf("read=%d want=%d closes=%d want=1", b.bytesRead, tc.wantBytes, b.closed)
				}
			}
		})
	}

	const binary = "\x89PNG\x00\xff"
	t.Run("binary-at-limit", func(t *testing.T) {
		f, attempts := wave32Fetcher(http.StatusOK, nil, binary, 0)
		res, err := f.GetImage(WithResponseCharset(t.Context(), "gbk"), wave32URL, nil, int64(len(binary)))
		if err != nil || res == nil || string(res.Body) != binary || len(*attempts) != 1 {
			t.Fatalf("response=%v error=%v attempts=%d", res, err, len(*attempts))
		}
		b := (*attempts)[0]
		if b.bytesRead != len(binary) || b.closed != 1 {
			t.Fatalf("read=%d closes=%d", b.bytesRead, b.closed)
		}
	})
	t.Run("binary-over-limit", func(t *testing.T) {
		f, attempts := wave32Fetcher(http.StatusOK, nil, binary+"overflow", 0)
		res, err := f.GetImage(t.Context(), wave32URL, nil, int64(len(binary)))
		if res != nil || !errors.Is(err, ErrBodyTooLarge) || len(*attempts) != 1 {
			t.Fatalf("response=%v error=%v attempts=%d", res, err, len(*attempts))
		}
		b := (*attempts)[0]
		if b.bytesRead != len(binary)+1 || b.closed != 1 {
			t.Fatalf("read=%d closes=%d", b.bytesRead, b.closed)
		}
	})
	t.Run("nonpositive-rejected", func(t *testing.T) {
		f, attempts := wave32Fetcher(http.StatusOK, nil, binary, 0)
		for _, limit := range []int64{0, -1} {
			res, err := f.GetImage(t.Context(), wave32URL, nil, limit)
			if res != nil || !errors.Is(err, ErrBodyTooLarge) || len(*attempts) != 0 {
				t.Fatalf("limit=%d response=%v error=%v attempts=%d", limit, res, err, len(*attempts))
			}
		}
	})
}

