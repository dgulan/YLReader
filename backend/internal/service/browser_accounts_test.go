package service

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUpdateOwnCredentialsRejectsInvalidInputBeforeDatabase(t *testing.T) {
	a := &BrowserSessions{} // Invalid input must not reach the pool or Argon2.
	for _, tc := range []struct{ current, name, next string }{
		{"", "", "NewPass99"}, {strings.Repeat("x", 257), "NewName", ""}, {"OldPass99", "", ""},
		{"OldPass99", "bad name", "NewPass99"}, {"OldPass99", "NewName", "weak"},
		{"OldPass99", "NewName", "OldPass99"},
	} {
		if err := a.UpdateOwnCredentials(context.Background(), BrowserPrincipal{}, tc.current, tc.name, tc.next); !errors.Is(err, ErrAccountInput) {
			t.Fatal("invalid input not refused", err)
		}
	}
}
