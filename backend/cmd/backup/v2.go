package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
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
	fs.StringVar(&o.LibraryDigest, "library-sha256", "", "verified external inventory SHA256 (required for create)")
	fs.StringVar(&o.LibraryID, "library-id", "", "confirmed immutable library snapshot UUID")
	fs.StringVar(&o.LibraryManifest, "library-manifest", "", "private certified library inventory path")
	fs.StringVar(&o.Scratch, "scratch", "", "existing private staging directory (defaults to archive directory)")
	fs.StringVar(&o.JobsReport, "jobs-report", "", "optional new private full job reference report path")
	fs.Int64Var(&o.Budget, "max-stage-bytes", backup.DefaultAppBudget, "bounded archive plaintext and staging budget")
	var duration time.Duration
	fs.DurationVar(&duration, "timeout", 30*time.Minute, "maximum maintenance operation time (1s to 2h)")

	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || !backup.ValidAppWindow(duration) {
		fmt.Fprintln(errs, "invalid v2 backup arguments")
		return 2
	}
	signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, duration)
	defer cancel()
	if verb == "v2-library-check" {
		valid := filepath.IsAbs(o.Storage) && filepath.Clean(o.Storage) == o.Storage
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "storage" && f.Name != "timeout" {
				valid = false
			}
		})
		if !valid {
			fmt.Fprintln(errs, "invalid v2 library-check arguments")
			return 2
		}
		report, e := backup.CheckLibrary(ctx, o.Storage)
		if e != nil {
			fmt.Fprintln(errs, "v2 library-check storage unavailable")
			return 3
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 3
		}
		if !report.OK {
			return 4
		}
		return 0
	}
	o.DSN = os.Getenv("DATABASE_URL")
	o.ValkeyURL = os.Getenv("VALKEY_URL")
	var e error
	var result backup.V2Report
	switch verb {
	case "v2-library-seal":
		if o.LibraryDigest != "" {
			return 2
		}
		if o.Storage == "" || o.LibraryManifest == "" || o.LibraryID == "" || o.Archive != "" || o.KeyFile != "" || o.Instance != "" || o.ValkeyRunID != "" || o.Scratch != "" || o.JobsReport != "" {
			return 2
		}
		e = backup.SealLibrary(ctx, o)
		if e == nil {
			fmt.Fprintln(out, "library inventory written and synchronized; retain it with the confirmed independent snapshot")
		}
	case "v2-id":
		if o.LibraryDigest != "" {
			return 2
		}
		if o.Storage != "" || o.Archive != "" || o.Instance != "" || o.KeyFile != "" || o.ValkeyRunID != "" || o.LibraryID != "" || o.LibraryManifest != "" || o.JobsReport != "" || o.Scratch != "" {
			return 2
		}
		var id string
		id, e = backup.V2ID(ctx, o.DSN)
		if e == nil {
			_, e = fmt.Fprintln(out, id)
		}
	case "v2-inspect":
		if o.LibraryDigest != "" {
			return 2
		}
		if o.Archive == "" || o.KeyFile == "" || o.Instance != "" || o.Storage != "" || o.ValkeyRunID != "" || o.LibraryID != "" || o.LibraryManifest != "" {
			return 2
		}
		result, e = backup.AppInspect(ctx, o)
	case "v2-create", "v2-restore":
		if o.Storage == "" || o.Archive == "" || o.KeyFile == "" || o.Instance == "" || o.DSN == "" || o.LibraryID == "" || o.JobsReport != "" {
			return 2
		}
		if verb == "v2-create" && (o.ValkeyRunID != "" || o.LibraryManifest == "" || len(o.LibraryDigest) != 64) {
			return 2
		}
		if verb == "v2-restore" {
			b, d := hex.DecodeString(o.ValkeyRunID)
			if d != nil || len(b) != 20 || o.ValkeyURL == "" || o.LibraryManifest != "" || o.LibraryDigest != "" {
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
			result, e = backup.AppBackup(ctx, o)
		} else {
			result, e = backup.AppRestore(ctx, o)
		}
	}
	if e != nil {
		// Never echo a parser, OS, DSN or PG detail through a product CLI log;
		// only allow explicitly constructed failure categories and stage names.
		var staged *backup.AppOperationError
		if errors.As(e, &staged) {
			fmt.Fprintln(errs, staged)
		} else if e == backup.ErrV2Auth || e == backup.ErrV2Format || e == backup.ErrV2Target || e == backup.ErrAppBudget || e == backup.ErrObjectReferences || e == backup.ErrHeaderKey || e == backup.ErrHeaderKeyring || e == backup.ErrHeaderDecrypt {
			fmt.Fprintln(errs, e)
		} else if errors.Is(e, os.ErrExist) {
			fmt.Fprintln(errs, "archive or report already exists; never overwritten")
		} else if p, ok := e.(interface{ Unwrap() error }); ok && p.Unwrap() == backup.ErrV2Pending {
			fmt.Fprintln(errs, e)
		} else {
			fmt.Fprintln(errs, "v2 backup operation refused or did not confirm completion")
		}
		return 3
	}
	if verb != "v2-id" && verb != "v2-library-seal" && json.NewEncoder(out).Encode(result) != nil {
		return 4
	}
	return 0
}
