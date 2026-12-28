//go:build linux

package main

import (
	"golang.org/x/sys/unix"
	"os"
	"strings"
	"testing"
	"time"
)

func TestR2BE13ImportFIFO(t *testing.T) {
	p := t.TempDir() + "/fifo"
	if e := unix.Mkfifo(p, 0600); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := readLegadoImportFile(p); done <- e }()
	select {
	case e := <-done:
		if e == nil || !strings.Contains(e.Error(), "regular file") {
			t.Errorf("FIFO not explicitly rejected: %v", e)
		}
	case <-time.After(100 * time.Millisecond):
		// Release the blocked baseline reader with a harmless synthetic payload.
		fd, e := unix.Open(p, unix.O_WRONLY|unix.O_NONBLOCK, 0)
		if e != nil {
			t.Fatal(e)
		}
		f := os.NewFile(uintptr(fd), p)
		_, _ = f.WriteString("[]")
		_ = f.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("FIFO reader failed to exit")
		}
		t.Error("FIFO import blocked in open before guard")
	}
}
