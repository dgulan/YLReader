package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"yreader/backend/internal/backup"
	"yreader/backend/internal/pkg/crypto"
)

func runV2(ctx context.Context, args []string, out, errs io.Writer) int {
	verb := args[0]
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o backup.V2Options
	fs.StringVar(&o.Storage, "storage", "", "existing absolute dedicated LocalFS directory")
	fs.StringVar(&o.Archive, "file", "", "absolute archive path")
	fs.StringVar(&o.KeyFile, "key-file", "", "private file containing 32 random bytes")
	fs.StringVar(&o.Instance, "instance", "", "confirmed local v2 instance UUID")
	fs.StringVar(&o.ValkeyRunID, "valkey-run-id", "", "target Valkey run_id")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		fmt.Fprintln(errs, "invalid v2 backup arguments")
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	o.DSN = os.Getenv("DATABASE_URL")
	o.ValkeyURL = os.Getenv("VALKEY_URL")
	var e error
	var result backup.V2Report
	switch verb {
	case "v2-id":
		if o.Storage != "" || o.Archive != "" || o.Instance != "" || o.KeyFile != "" || o.ValkeyRunID != "" {
			return 2
		}
		var id string
		id, e = backup.V2ID(ctx, o.DSN)
		if e == nil {
			_, e = fmt.Fprintln(out, id)
		}
	case "v2-inspect":
		if o.Archive == "" || o.KeyFile == "" || o.Instance != "" || o.Storage != "" || o.ValkeyRunID != "" {
			return 2
		}
		result, e = backup.V2Inspect(ctx, o.Archive, o.KeyFile)
	case "v2-create", "v2-restore":
		if o.Storage == "" || o.Archive == "" || o.KeyFile == "" || o.Instance == "" || o.DSN == "" {
			return 2
		}
		if verb == "v2-create" && o.ValkeyRunID != "" {
			return 2
		}
		if verb == "v2-restore" {
			b, d := hex.DecodeString(o.ValkeyRunID)
			if d != nil || len(b) != 20 || o.ValkeyURL == "" {
				return 2
			}
		}
		o.HeaderKeys, e = crypto.LoadKeyringFromEnv()
		if e == crypto.ErrNoKey {
			e = nil
		}
		if e != nil {
			fmt.Fprintln(errs, "v2 header keyring unavailable")
			return 3
		}
		if verb == "v2-create" {
			result, e = backup.V2Backup(ctx, o)
		} else {
			result, e = backup.V2Restore(ctx, o)
		}
	}
	if e != nil {
		// Never echo a parser, OS, DSN or PG detail through a product CLI log;
		// only allow explicitly constructed failure categories and stage names.
		if e == backup.ErrV2Auth || e == backup.ErrV2Format || e == backup.ErrV2Target {
			fmt.Fprintln(errs, e)
		} else if p, ok := e.(interface{ Unwrap() error }); ok && p.Unwrap() == backup.ErrV2Pending {
			fmt.Fprintln(errs, e)
		} else {
			fmt.Fprintln(errs, "v2 backup operation refused or did not confirm completion")
		}
		return 3
	}
	if verb != "v2-id" && json.NewEncoder(out).Encode(result) != nil {
		return 4
	}
	return 0
}
