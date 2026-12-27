package repository

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
)

func TestAuditStorageP2_15ImportHeaderLimit(t *testing.T) {
	for _, size := range []int{65536, 65537} {
		h := `{"x":"` + strings.Repeat("a", size-8) + `"}`
		if len(h) != size {
			t.Fatal(len(h))
		}
		for _, encoded := range []bool{false, true} {
			raw := h
			if encoded {
				b, _ := json.Marshal(h)
				raw = string(b)
			}
			_, e := parseSource(json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid","header":`+raw+`}`), uuid.New())
			if size == 65536 && e != nil || size == 65537 && !errors.Is(e, ErrInvalidArgument) {
				t.Errorf("header size=%d encoded=%v err=%v", size, encoded, e)
			}
		}
	}
}
