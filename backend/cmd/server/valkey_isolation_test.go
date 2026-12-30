package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestControlConfigRequiresProductionClient(t *testing.T) {
	for _, s := range []string{"", " \t\n"} {
		if _, _, err := configureValkey(t.Context(), "production", s, ""); err == nil {
			t.Fatal("missing control client accepted")
		}
	}
	if a, b, e := configureValkey(t.Context(), "development", " ", ""); e != nil || a != nil || b != nil {
		t.Fatal("development fallback changed")
	}
}

func fixtureValkeyInfo(t *testing.T, id string) string {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		for range 5 {
			if _, err := br.ReadString('\n'); err != nil {
				return
			}
		}
		v := "redis_mode:standalone\r\nrun_id:" + id + "\r\n"
		fmt.Fprintf(c, "$%d\r\n%s\r\n", len(v), v)
	}()
	return "redis://" + l.Addr().String()
}

func TestValkeyStartupRequiresDifferentRunIDs(t *testing.T) {
	one := strings.Repeat("1", 40)
	for _, tt := range []struct {
		id    string
		valid bool
	}{{one, false}, {"malformed", false}, {strings.Repeat("2", 40), true}} {
		_, _, err := configureValkey(t.Context(), "production", fixtureValkeyInfo(t, one), fixtureValkeyInfo(t, tt.id))
		if (err == nil) != tt.valid {
			t.Fatalf("valid=%v error=%v", tt.valid, err)
		}
	}
}
