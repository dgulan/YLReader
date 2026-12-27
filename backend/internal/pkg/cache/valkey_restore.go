package cache

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/google/uuid"
)

// ValidateV2RestoreOptions is side-effect-free, allowing the restore owner
// to reject deterministic mistakes before making its pending marker durable.
func (r *Redis) ValidateV2RestoreOptions(id, runID string) error {
	uid, e := uuid.Parse(id)
	pin, d := hex.DecodeString(runID)
	if r == nil || e != nil || uid == uuid.Nil || uid.String() != id || d != nil || len(pin) != 20 || hex.EncodeToString(pin) != runID || r.database != 0 || r.password == "" {
		return errors.New("Valkey restore: connection options")
	}
	return nil
}

// BindV2Restored is used only by the v2 restore owner while PostgreSQL is
// durably pending. Pin and write on the same authenticated connection;
// neither runtime readiness nor a missing marker authorizes this operation.
func (r *Redis) BindV2Restored(ctx context.Context, id, runID string) error {
	if e := r.ValidateV2RestoreOptions(id, runID); e != nil {
		return e
	}
	c, e := r.dial(ctx)
	if e != nil {
		return errors.New("Valkey restore: connect")
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	br := bufReader(c)
	info := func(section string) ([]byte, error) {
		if writeCommand(c, "INFO", section) != nil {
			return nil, ErrIdentityObservation
		}
		return identityBulk(br, 64<<10)
	}
	data, e := info("server")
	if e != nil {
		return errors.New("Valkey restore: server metadata")
	}
	seen, e := serverRunID(data)
	if e != nil || seen != runID {
		return errors.New("Valkey restore: server pin")
	}
	data, e = info("replication")
	if e != nil || !standaloneMaster(data) {
		return errors.New("Valkey restore: topology")
	}
	data, e = info("keyspace")
	if e != nil {
		return errors.New("Valkey restore: keyspace read")
	}
	for _, line := range strings.Split(string(data), "\r\n") {
		if strings.HasPrefix(line, "db") {
			return errors.New("Valkey restore: keyspace not empty")
		}
	}
	for name, want := range map[string]string{"appendonly": "yes", "appendfsync": "always", "no-appendfsync-on-rewrite": "no", "aof-load-truncated": "no", "maxmemory-policy": "noeviction"} {
		if writeCommand(c, "CONFIG", "GET", name) != nil {
			return errors.New("Valkey restore: configuration send")
		}
		n, e := readLine(br)
		if e != nil || n != "*2" {
			return errors.New("Valkey restore: configuration array")
		}
		a, e := identityBulk(br, 64)
		if e != nil || string(a) != name {
			return errors.New("Valkey restore: configuration name")
		}
		b, e := identityBulk(br, 64)
		if e != nil || string(b) != want {
			return errors.New("Valkey restore: configuration value: " + name + "")
		}
	}
	// No rebinding, even when the existing marker happens to have this ID.
	// The test for zero and create execute as one serial server operation.
	const initialize = "if redis.call('DBSIZE') ~= 0 or redis.call('EXISTS',KEYS[1]) ~= 0 then return -1 end; redis.call('SET',KEYS[1],ARGV[1]); return 0"
	if writeCommand(c, "EVAL", initialize, "1", v2AdmissionBindingKey, id) != nil {
		return errors.New("Valkey restore: bind send")
	}
	line, e := readLine(br)
	if e != nil || line != ":0" || ctx.Err() != nil {
		return errors.New("Valkey restore: bind result")
	}
	return nil
}
