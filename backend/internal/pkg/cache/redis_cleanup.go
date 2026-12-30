package cache

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const (
	legacyContentKeyPrefix = "yreader:cache:content:"
	legacyScanBatchSize    = 256
	legacyDeleteBatchSize  = 128
	legacyMaxScanSteps     = 100_000
)

// SameEndpoint reports whether two Redis clients target the same server
// address (ignoring database index, since Valkey maxmemory is instance-wide).
func (r *Redis) SameEndpoint(other *Redis) bool {
	if r == nil || other == nil {
		return false
	}
	return r.addr == other.addr
}

// PurgeLegacyContentKeys incrementally removes historical chapter body cache
// keys (yreader:cache:content:*) from an admission Valkey instance after
// migrating to the dual-Valkey layout. It strictly preserves all admission
// identity and rate-limit keys.
func (r *Redis) PurgeLegacyContentKeys(ctx context.Context) (int64, error) {
	cursor := "0"
	var deleted int64
	for step := 0; step < legacyMaxScanSteps; step++ {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		nextCursor, keys, err := r.scanLegacyContentKeys(ctx, cursor)
		if err != nil {
			return deleted, err
		}
		safe := make([]string, 0, len(keys))
		for _, k := range keys {
			if strings.HasPrefix(k, legacyContentKeyPrefix) {
				safe = append(safe, k)
			}
		}
		for i := 0; i < len(safe); i += legacyDeleteBatchSize {
			batch := safe[i:min(i+legacyDeleteBatchSize, len(safe))]
			n, err := r.unlinkOrDelete(ctx, batch...)
			deleted += n
			if err != nil {
				return deleted, err
			}
		}
		cursor = nextCursor
		if cursor == "0" {
			return deleted, nil
		}
	}
	return deleted, fmt.Errorf("redis: legacy content purge exceeded scan limit")
}

func (r *Redis) scanLegacyContentKeys(ctx context.Context, cursor string) (string, []string, error) {
	conn, err := r.dial(ctx)
	if err != nil {
		return "", nil, err
	}
	defer conn.Close()

	if err := writeCommand(conn, "SCAN", cursor, "MATCH", legacyContentKeyPrefix+"*", "COUNT", strconv.Itoa(legacyScanBatchSize)); err != nil {
		return "", nil, err
	}
	br := bufReader(conn)
	line, err := readLine(br)
	if err != nil {
		return "", nil, err
	}
	if len(line) == 0 {
		return "", nil, fmt.Errorf("redis: empty SCAN reply")
	}
	if line[0] == '-' {
		return "", nil, fmt.Errorf("redis: %s", line[1:])
	}
	if line != "*2" {
		return "", nil, fmt.Errorf("redis: unexpected SCAN reply %q", line)
	}
	nextCursor, err := readBulk(br)
	if err != nil {
		return "", nil, err
	}
	arrLine, err := readLine(br)
	if err != nil {
		return "", nil, err
	}
	if len(arrLine) == 0 || arrLine[0] != '*' {
		return "", nil, fmt.Errorf("redis: unexpected SCAN keys reply %q", arrLine)
	}
	n, err := strconv.Atoi(arrLine[1:])
	if err != nil || n < 0 || n > maxRESPArrayItems {
		return "", nil, fmt.Errorf("redis: invalid SCAN key count %q", arrLine)
	}
	keys := make([]string, 0, n)
	for i := 0; i < n; i++ {
		k, err := readBulk(br)
		if err != nil {
			return "", nil, err
		}
		keys = append(keys, k)
	}
	return nextCursor, keys, nil
}

func (r *Redis) unlinkOrDelete(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	conn, err := r.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()

	if err := writeCommand(conn, append([]string{"UNLINK"}, keys...)...); err != nil {
		return 0, err
	}
	line, err := readLine(bufReader(conn))
	if err != nil {
		return 0, err
	}
	if len(line) > 0 && line[0] == '-' {
		if strings.Contains(strings.ToLower(line), "unknown command") {
			return r.Delete(ctx, keys...)
		}
		return 0, fmt.Errorf("redis: %s", line[1:])
	}
	if len(line) == 0 || line[0] != ':' {
		return 0, fmt.Errorf("redis: unexpected UNLINK reply %q", line)
	}
	return strconv.ParseInt(line[1:], 10, 64)
}
