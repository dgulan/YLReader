package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"os"
	"time"
	"yreader/backend/internal/service"
)

func resetV2Password(args []string, input io.Reader, dsn string) error {
	if len(args) != 3 || dsn == "" {
		return errors.New("reset requires expected instance UUID, user UUID, exact username and configured DATABASE_URL")
	}
	instance, e := uuid.Parse(args[0])
	if e != nil || instance == uuid.Nil {
		return errors.New("invalid instance UUID")
	}
	user, e := uuid.Parse(args[1])
	if e != nil || user == uuid.Nil {
		return errors.New("invalid account UUID")
	}
	if f, ok := input.(*os.File); ok {
		st, e := f.Stat()
		if e != nil || st.Mode()&os.ModeCharDevice != 0 {
			return errors.New("refuse interactive terminal: pass password from protected stdin")
		}
	}
	raw, e := io.ReadAll(io.LimitReader(input, 516))
	if e != nil {
		return errors.New("invalid private input")
	}
	defer clear(raw)
	fields := bytes.Split(raw, []byte("\n"))
	if len(raw) > 514 || len(fields) != 3 || len(fields[2]) != 0 || !bytes.Equal(fields[0], fields[1]) || !service.ValidManagedPassword(string(fields[0])) {
		return errors.New("invalid or mismatched private input")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, e := pgxpool.ParseConfig(dsn)
	if e != nil || cfg.ConnConfig.User != "ylreader_app" || cfg.ConnConfig.Database != "ylreader_v2" {
		return errors.New("refuse non-product database connection")
	}
	cfg.MaxConns = 1
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		return errors.New("database connection failed")
	}
	defer pool.Close()
	s, e := service.NewBrowserSessions(pool, service.DefaultBrowserPersistenceDays)
	if e != nil {
		return errors.New("cannot initialize reset")
	}
	if e = s.ResetPassword(ctx, instance, user, args[2], string(fields[0])); e != nil {
		if errors.Is(e, service.ErrAccountTarget) {
			return errors.New("database or enabled account identity did not match")
		}
		if errors.Is(e, service.ErrAccountInput) {
			return errors.New("replacement must differ and satisfy password policy")
		}
		return errors.New("reset not confirmed; verify state before retrying")
	}
	return nil
}
