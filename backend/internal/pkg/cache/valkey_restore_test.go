package cache

import (
	"strings"
	"testing"
)

func TestRealValkeyReportsServerModeWithoutRedisAlias(t *testing.T) {
	pin := strings.Repeat("b", 40)
	obs := []byte("# Server\r\nserver_mode:standalone\r\nrun_id:" + pin + "\r\n")
	if id, err := serverRunID(obs); err != nil || id != pin {
		t.Fatalf("Valkey standalone identity did not match: %v", err)
	}
	for _, mode := range []string{"cluster", "sentinel", ""} {
		if _, err := serverRunID([]byte("server_mode:" + mode + "\r\nrun_id:" + pin + "\r\n")); err == nil {
			t.Fatalf("matched ineligible mode %q", mode)
		}
	}
	if _, err := serverRunID(append(obs, []byte("redis_mode:standalone\r\n")...)); err == nil {
		t.Fatal("accepted duplicate mode")
	}
}
