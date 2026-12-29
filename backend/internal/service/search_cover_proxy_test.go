package service

import (
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/repository"
)

func TestResolveSearchCoverTarget(t *testing.T) {
	enabled := &repository.BookSource{
		ID:            uuid.New(),
		BookSourceURL: "https://books.example",
		Enabled:       true,
	}
	disabled := &repository.BookSource{
		ID:            uuid.New(),
		BookSourceURL: "https://books.example",
		Enabled:       false,
	}

	t.Run("relative-cover-uses-valid-book-url", func(t *testing.T) {
		target, origin, base, ok := resolveSearchCoverTarget(enabled, "../img/cover.jpg", "https://books.example/detail/42")
		if !ok || target != "https://books.example/img/cover.jpg" || origin != "https://books.example" || base != "https://books.example/detail/42" {
			t.Fatalf("got ok=%v target=%q origin=%q base=%q", ok, target, origin, base)
		}
	})

	t.Run("http-cover-allowed-for-server-proxy", func(t *testing.T) {
		target, _, _, ok := resolveSearchCoverTarget(enabled, "http://img.books.example/1.jpg", "")
		if !ok || target != "http://img.books.example/1.jpg" {
			t.Fatalf("expected http cover accepted for proxy, got ok=%v target=%q", ok, target)
		}
	})

	t.Run("protocol-relative-inherits-base-scheme", func(t *testing.T) {
		target, _, _, ok := resolveSearchCoverTarget(enabled, "//cdn.books.example/c.webp", "https://books.example/b/1")
		if !ok || target != "https://cdn.books.example/c.webp" {
			t.Fatalf("got ok=%v target=%q", ok, target)
		}
	})

	t.Run("disabled-or-nil-source-rejected", func(t *testing.T) {
		if _, _, _, ok := resolveSearchCoverTarget(disabled, "https://img.example/1.jpg", ""); ok {
			t.Fatal("disabled source should be rejected")
		}
		if _, _, _, ok := resolveSearchCoverTarget(nil, "https://img.example/1.jpg", ""); ok {
			t.Fatal("nil source should be rejected")
		}
	})

	t.Run("ssrf-and-invalid-urls-rejected", func(t *testing.T) {
		for _, bad := range []string{
			"",
			"   ",
			"javascript:alert(1)",
			"data:image/png;base64,abc",
			"http://127.0.0.1/a.jpg",
			"http://10.0.0.5/a.jpg",
			"http://192.168.1.1/a.jpg",
			"http://169.254.169.254/latest/meta-data/",
			"https://books.example/nocover.jpg",
		} {
			if target, _, _, ok := resolveSearchCoverTarget(enabled, bad, ""); ok {
				t.Fatalf("expected %q rejected, got %q", bad, target)
			}
		}
	})

	t.Run("private-book-url-ignored-as-base", func(t *testing.T) {
		target, _, base, ok := resolveSearchCoverTarget(enabled, "/cover.jpg", "http://127.0.0.1/book/1")
		if !ok || base != "https://books.example" || target != "https://books.example/cover.jpg" {
			t.Fatalf("private book_url must not become base: ok=%v base=%q target=%q", ok, base, target)
		}
	})
}

func TestCoverProxyHeadersStripSecretsAndSetReferer(t *testing.T) {
	h := coverProxyHeaders("https://books.example/search", "https://books.example/book/1", "http://img.books.example/a.jpg")
	if h.Get("Referer") != "https://books.example/" {
		t.Fatalf("unexpected referer: %q", h.Get("Referer"))
	}
	if h.Get("Accept") != "image/*" || h.Get("User-Agent") == "" {
		t.Fatalf("unexpected headers: %v", h)
	}
	if h.Get("Cookie") != "" || h.Get("Authorization") != "" {
		t.Fatalf("sensitive headers must not be present: %v", h)
	}
}
