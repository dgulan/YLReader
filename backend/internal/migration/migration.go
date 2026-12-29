package migration

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type Database interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type Beginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

type Entry struct {
	Version  int64  `json:"version"`
	Name     string `json:"name"`
	Checksum string `json:"checksum"`
}
