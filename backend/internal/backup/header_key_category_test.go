package backup

import (
	"errors"
	"testing"
)

func TestYLB021HeaderKeyCategory(t *testing.T) {
	if e := appStageErr(ErrHeaderKey); !errors.Is(e, ErrHeaderKey) {
		t.Fatalf("incorrect category: %v", e)
	}
}
