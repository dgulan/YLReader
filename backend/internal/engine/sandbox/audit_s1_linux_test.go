//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditS1RemotePlainStringRejectsExpiredDeadline(t *testing.T) {
	dir, err := os.MkdirTemp("", "ylr-s1-sb-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = writeWorkerFrame(conn, wireHello, 0, workerHello{Profile: "cgroup-v2-v1", MemoryMax: 64 << 20})
		_, _ = readWorkerFrame(conn, func(k byte, s uint32) bool { return k == wireEval && s == 0 })
		// Hold past the script deadline before sending a valid plain-string result.
		time.Sleep(120 * time.Millisecond)
		_ = writeWorkerFrame(conn, wireResult, 1, workerResult{OK: true, Value: json.RawMessage(`"late-ok"`)})
	}()

	cfg := Config{
		ScriptTimeout: 50 * time.Millisecond,
		QueueTimeout:  50 * time.Millisecond,
	}
	sb, err := NewRemote(cfg, nil, []string{sock})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}

	got, err := sb.Eval(context.Background(), `"ok"`, nil)
	<-done
	if !errors.Is(err, ErrSandboxTimeout) {
		t.Fatalf("expected ErrSandboxTimeout, got val=%q err=%v", got, err)
	}
}
