package service

import (
	"errors"
	"strings"
	"testing"
	"yreader/backend/internal/repository"
)

func TestAuditStorageP2_15ManualHeaderLimit(t *testing.T) {
	for _, n := range []int{65536, 65537} {
		h := `{"x":"` + strings.Repeat("a", n-8) + `"}`
		if len(h) != n {
			t.Fatal(len(h))
		}
		e := validateSourceWrite(&repository.BookSource{Header: []byte(h), Rules: []byte("{}")})
		if n == 65536 && e != nil || n == 65537 && !errors.Is(e, repository.ErrInvalidArgument) {
			t.Errorf("size %d err %v", n, e)
		}
	}
}
