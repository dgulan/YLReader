package cache

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// Atomic and TTL-based: denied attempts do not extend or reserve the slot.
const domainAdmissionScript = v2AdmissionWitnessLua + `
local v2 = #KEYS > 1
if v2 and (not bound(KEYS[2],ARGV[2]) or not domain_valid(KEYS[1],KEYS[3],KEYS[2])) then return -1 end
local ttl = redis.call('PTTL', KEYS[1])
if ttl == -2 then
  if v2 then
    local clock = redis.call('TIME')
    local expiry = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000) + tonumber(ARGV[1])
    redis.call('SET', KEYS[3], '1', 'PXAT', expiry)
    redis.call('SET', KEYS[1], '1', 'PXAT', expiry)
  else
    redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
  end
  return 0
end
if ttl < 0 then return -1 end
return math.max(1, ttl)
`

var errAdmission = errors.New("redis: domain admission unavailable")

// Take shares the Redis endpoint/authentication/database used by the cache,
// but callers must fail closed instead of treating an error as a cache miss.
func (r *Redis) Take(ctx context.Context, key string, interval time.Duration) (time.Duration, error) {
	ms := interval.Milliseconds()
	if ms < 1 || ms > 60_000 {
		return 0, errAdmission
	}
	conn, err := r.dial(ctx)
	if err != nil {
		return 0, errAdmission
	}
	defer conn.Close()
	// A canceled caller must not stay blocked until the socket timeout.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := ctx.Err(); err != nil {
		return 0, errAdmission
	}
	args := []string{"EVAL", domainAdmissionScript, "1", key, strconv.FormatInt(ms, 10)}
	if r.admissionBinding != "" {
		args = []string{"EVAL", domainAdmissionScript, "3", key, v2AdmissionBindingKey, key + ":witness", strconv.FormatInt(ms, 10), r.admissionBinding}
	}
	if err := writeCommand(conn, args...); err != nil {
		return 0, errAdmission
	}
	line, err := readLine(bufReader(conn))
	if err != nil || len(line) < 2 || line[0] != ':' {
		return 0, errAdmission
	}
	n, err := strconv.ParseInt(line[1:], 10, 64)
	if err != nil || n < 0 || n > ms {
		return 0, errAdmission
	}
	return time.Duration(n) * time.Millisecond, nil
}
