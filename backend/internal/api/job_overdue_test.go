package api

import (
	"testing"
	"time"
)

func TestOverdueJobPreservesClaimOutcomeSemantics(t *testing.T) {
	now := time.Unix(1797320000, 0)
	start := now.Add(-time.Hour - 2*time.Minute)
	current := Job{Type: "full_cache", Status: "running", StartedAt: &start, Progress: 27}
	out := current
	reportOverdueJob(&out, now.Add(-time.Nanosecond))
	if out.ErrorMessage != nil {
		t.Fatal("premature notice")
	}
	reportOverdueJob(&out, now)
	if out.ErrorMessage == nil || *out.ErrorMessage != overdueJobMessage || out.Status != current.Status || out.Progress != current.Progress || out.ErrorCode != nil || out.FinishedAt != nil {
		t.Fatalf("manual notice changed outcome fields: %#v", out)
	}
	for _, state := range []JobStatus{"queued", "succeeded", "failed", "canceled"} {
		out := current
		out.Status = state
		reportOverdueJob(&out, now)
		if out.ErrorMessage != nil {
			t.Fatalf("affected %s", state)
		}
	}
	out = Job{Type: "import_sources", Status: "running", StartedAt: &start}
	reportOverdueJob(&out, now)
	if out.ErrorMessage != nil {
		t.Fatal("inferred a budget for an unowned job type")
	}
	out = current
	previous := "existing evidence"
	out.ErrorMessage = &previous
	reportOverdueJob(&out, now)
	if out.ErrorMessage != &previous {
		t.Fatal("rewrote authoritative existing evidence")
	}
}
