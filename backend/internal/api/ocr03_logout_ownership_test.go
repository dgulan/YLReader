//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOCR03LogoutAccountInvariant(t *testing.T) {
	ts, pool := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	owner, name, password := seedUser(t, pool)
	other, otherName, otherPassword := seedUser(t, pool)
	own := wave19Pair(t, base, name, password)
	wave19Pair(t, base, otherName, otherPassword)
	snapshot := func(user uuid.UUID) string {
		return dbString(t, pool, "SELECT COALESCE(jsonb_agg(jsonb_build_array(id, revoked_at, expires_at) ORDER BY id)::text,'[]') FROM auth_sessions WHERE user_id=$1", user)
	}
	active := func(user uuid.UUID) int {
		return dbInt(t, pool, "SELECT count(*) FROM auth_sessions WHERE user_id=$1 AND revoked_at IS NULL", user)
	}
	ownerBefore, otherBefore := snapshot(owner), snapshot(other)
	if active(owner) != 1 || active(other) != 1 {
		t.Fatal("expected isolated active sessions")
	}
	request := func(value string) (int, []byte) {
		return doJSON(t, http.MethodPost, base+"/auth/logout", own.AccessToken, mustJSON(t, map[string]string{"refresh_token": value}))
	}
	st, out := request("synthetic-no-session-match")
	if st != 204 || len(out) != 0 || snapshot(owner) != ownerBefore || snapshot(other) != otherBefore {
		t.Fatalf("unknown target response or side effects: %d", st)
	}
	st, out = request(own.RefreshToken)
	after := snapshot(owner)
	if st != 204 || len(out) != 0 || active(owner) != 0 || after == ownerBefore || snapshot(other) != otherBefore {
		t.Fatalf("owner revoke failed or another scope changed: %d", st)
	}
	st, out = request(own.RefreshToken)
	if st != 204 || len(out) != 0 || snapshot(owner) != after || snapshot(other) != otherBefore {
		t.Fatalf("repeat revoke changed state or exposed existence: %d", st)
	}
	t.Log("unknown=204 without writes; own=204 and revoked; repeat=204 without writes; independent account unchanged")
}
