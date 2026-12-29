package crypto

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestAuditS1LoadKeyringRejectsCaseInsensitiveDuplicateKID(t *testing.T) {
	k1 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", KeySize)))
	k2 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", KeySize)))
	t.Setenv("YREADER_HEADER_KEY_K1", k1)
	t.Setenv("YREADER_HEADER_KEY_k1", k2)
	t.Setenv("YREADER_HEADER_KEY_KID", "k1")

	_, err := LoadKeyringFromEnv()
	if err == nil || !strings.Contains(err.Error(), "duplicate key id") {
		t.Fatalf("expected duplicate key id error, got %v", err)
	}
}
