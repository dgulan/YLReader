package cache

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

const v2AdmissionBindingKey = "ylreader:v2:admission-identity"

// Both the live admission key(s) and their independent witness must agree.
// Persistently close admission on detectable loss until an operator drains
// requests and follows an identity-bound recovery. The binding is not reset
// by readiness or app restart.
const v2AdmissionWitnessLua = `
local function fault(binding)
  redis.call('SET', binding, 'quarantined', 'KEEPTTL')
  return false
end
local function bound(binding, identity)
  return redis.call('GET', binding) == identity and redis.call('PTTL', binding) == -1
end
local function domain_valid(domain, witness, binding)
  local live = redis.call('PEXPIRETIME', domain)
  local proof = redis.call('PEXPIRETIME', witness)
  if live == -2 and proof == -2 then return true end
  if live < 0 or live ~= proof or redis.call('TYPE',domain).ok ~= 'string' or redis.call('TYPE',witness).ok ~= 'string' or redis.call('GET',domain) ~= '1' or redis.call('GET',witness) ~= '1' then
    return fault(binding)
  end
  return true
end
local function source_stamp(meta, leases)
  local expiry = redis.call('PEXPIRETIME',meta)
  if expiry == -2 and redis.call('EXISTS',leases) == 0 then return nil end
  if expiry < 0 or redis.call('TYPE',meta).ok ~= 'hash' then return false end
  local lt = redis.call('TYPE',leases).ok
  if lt ~= 'none' and (lt ~= 'zset' or redis.call('PEXPIRETIME',leases) ~= expiry or redis.call('ZCARD',leases) > 256) then
    return false
  end
  local fields = redis.call('HMGET',meta,'p','t','u')
  if not fields[1] or not fields[2] or not fields[3] then return false end
  local parts = { tostring(expiry), fields[1], fields[2], fields[3] }
  for _, v in ipairs(redis.call('ZRANGE',leases,0,-1,'WITHSCORES')) do
    parts[#parts+1] = v
  end
  return redis.sha1hex(cjson.encode(parts)),expiry
end
local function source_valid(meta, leases, witness, binding)
  local stamp, expiry = source_stamp(meta,leases)
  local proofExpiry = redis.call('PEXPIRETIME',witness)
  if stamp == nil and proofExpiry == -2 then return true end
  if not stamp or expiry ~= proofExpiry or redis.call('TYPE',witness).ok ~= 'string' or redis.call('GET',witness) ~= stamp then
    return fault(binding)
  end
  return true
end
local function save_source(meta,leases,witness)
  local stamp, expiry = source_stamp(meta,leases)
  if stamp == nil then redis.call('DEL',witness); return true end
  if not stamp then return false end
  redis.call('SET', witness, stamp, 'PXAT', expiry)
  return true
end
`

const bindV2AdmissionScript = "local v=redis.call('GET', KEYS[1]); " +
	"if v then if v==ARGV[1] and redis.call('PTTL', KEYS[1])==-1 then return 0 else return -1 end end; " +
	"if ARGV[2]~='true' or redis.call('DBSIZE')~=0 then return -1 end; " +
	"redis.call('SET', KEYS[1], ARGV[1]); return 0"

// BindV2Admission is called once before the client is published. A verified v2
// database without users may initialize an entirely empty cache. A missing or
// changed marker in an existing installation never silently relaxes limits.
func (r *Redis) BindV2Admission(ctx context.Context, identity string, pristine bool) error {
	id, e := uuid.Parse(identity)
	if e != nil || id == uuid.Nil || identity != id.String() {
		return errors.New("invalid v2 database identity for admission binding")
	}
	flag := "false"
	if pristine {
		flag = "true"
	}
	_, e = r.admissionEval(ctx, []string{"EVAL", bindV2AdmissionScript, "1", v2AdmissionBindingKey, identity, flag}, 0)
	if e != nil {
		return e
	}
	r.admissionBinding = identity
	return nil
}

func (r *Redis) CheckV2Admission(ctx context.Context) error {
	if r.admissionBinding == "" {
		return errAdmission
	}
	_, err := r.admissionEval(ctx, []string{"EVAL", bindV2AdmissionScript, "1", v2AdmissionBindingKey, r.admissionBinding, "false"}, 0)
	return err
}
