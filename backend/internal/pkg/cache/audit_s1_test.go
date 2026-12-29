package cache

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAuditS1RedisRESPBounds(t *testing.T) {
	t.Run("oversized bulk length rejected before allocation", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("$9223372036854775806\r\n"))
		}()

		r := NewRedis(ln.Addr().String(), time.Second)
		if _, err := r.Get(context.Background(), "k"); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
			t.Fatalf("expected bulk limit error, got %v", err)
		}
	})

	t.Run("oversized RESP line rejected", func(t *testing.T) {
		br := bufio.NewReader(strings.NewReader("+" + strings.Repeat("x", maxRESPLineBytes+1024) + "\r\n"))
		if _, err := readLine(br); err == nil || !strings.Contains(err.Error(), "line exceeds") {
			t.Fatalf("expected line limit error, got %v", err)
		}
	})

	t.Run("oversized array length rejected", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("*9999999\r\n"))
		}()

		r := NewRedis(ln.Addr().String(), time.Second)
		if _, err := r.Keys(context.Background(), "*"); err == nil || !strings.Contains(err.Error(), "array length") {
			t.Fatalf("expected array limit error, got %v", err)
		}
	})
}
