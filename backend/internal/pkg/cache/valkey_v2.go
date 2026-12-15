package cache

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

const v2AdmissionBindingKey = "ylreader:v2:admission-identity"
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
