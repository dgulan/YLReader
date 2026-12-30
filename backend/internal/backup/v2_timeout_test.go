package backup

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestV2StatementTimeoutFromContext(t *testing.T) {
	if got := v2StatementTimeoutSetting(context.Background()); got != "90s" {
		t.Fatalf("no deadline = %q, want 90s", got)
	}

	ctx2h, cancel2h := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel2h()
	got2h := v2StatementTimeoutSetting(ctx2h)
	if !strings.HasSuffix(got2h, "ms") {
		t.Fatalf("2h deadline = %q, want ms suffix", got2h)
	}
	ms, err := strconv.ParseInt(strings.TrimSuffix(got2h, "ms"), 10, 64)
	if err != nil || ms < 7_100_000 || ms > 7_200_000 {
		t.Fatalf("2h deadline ms = %d (err=%v), want ~7200000", ms, err)
	}

	ctxShort, cancelShort := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelShort()
	if got := v2StatementTimeoutSetting(ctxShort); got != "1000ms" {
		t.Fatalf("short deadline = %q, want 1000ms floor", got)
	}

	ctxHuge, cancelHuge := context.WithDeadline(context.Background(), time.Now().Add(40*24*time.Hour))
	defer cancelHuge()
	wantMax := strconv.FormatInt(math.MaxInt32, 10) + "ms"
	if got := v2StatementTimeoutSetting(ctxHuge); got != wantMax {
		t.Fatalf("huge deadline = %q, want %q", got, wantMax)
	}
}
