package service

import (
	"context"
	"testing"
	"time"
)

func TestBatch2DetachedControlDeadline(t *testing.T) {
	parent, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	stop := time.Now().Add(time.Second)
	c, end := jobControlContext(parent, 2*time.Second, stop, true)
	defer end()
	d, ok := c.Deadline()
	if !ok || c.Err() != nil || d != stop {
		t.Fatalf("detached cleanup inherited expired deadline: %v %v", d, c.Err())
	}
	attached, done := jobControlContext(parent, time.Second, time.Time{}, false)
	defer done()
	if attached.Err() == nil {
		t.Fatal("attached control relaxed parent deadline")
	}
	expired, finish := jobControlContext(parent, time.Second, time.Now().Add(-time.Second), true)
	defer finish()
	if expired.Err() == nil {
		t.Fatal("detached cleanup ignored shutdown bound")
	}
}
