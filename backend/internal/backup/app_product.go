package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/storage"
)

type AppOperationError struct {
	Stage string
	Cause error
}

func (e *AppOperationError) Error() string {
	return "application backup refused: " + e.Stage + " (" + e.Cause.Error() + ")"
}
func (e *AppOperationError) Unwrap() error { return e.Cause }
func appStep(stage string, e error) error {
	var prior *AppOperationError
	if errors.As(e, &prior) {
		return prior
	}
	return &AppOperationError{Stage: stage, Cause: appStageErr(e)}
}

func appParent(o V2Options) string {
	if o.Scratch != "" {
		return o.Scratch
	}
	return filepath.Dir(o.Archive)
}
func appStageErr(e error) error {
	if errors.Is(e, ErrV2Auth) {
		return ErrV2Auth
	}
	if errors.Is(e, ErrAppBudget) {
		return ErrAppBudget
	}
	if errors.Is(e, ErrObjectReferences) {
		return ErrObjectReferences
	}
	if errors.Is(e, ErrPendingStorageCleanup) {
		return ErrPendingStorageCleanup
	}
	if errors.Is(e, ErrHeaderKey) {
		return ErrHeaderKey
	}
	if errors.Is(e, ErrHeaderKeyring) {
		return ErrHeaderKeyring
	}
	if errors.Is(e, ErrHeaderDecrypt) {
		return ErrHeaderDecrypt
	}
	if errors.Is(e, os.ErrExist) {
		return os.ErrExist
	}
	if errors.Is(e, storage.ErrCommitUnknown) {
		return storage.ErrCommitUnknown
	}
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return errors.New("application maintenance canceled or timed out")
	}
	return ErrV2Format
}

func AppBackup(ctx context.Context, o V2Options) (V2Report, error) {
	var result V2Report
	if !validAppBudget(o.Budget) || !validV2ID(o.LibraryID) || !v2HexHash(o.LibraryDigest) || !outsideLibrary(o.LibraryManifest, o.Storage) || !outsideLibrary(o.Archive, o.Storage) {
		return result, appStep("application backup inputs", ErrV2Format)
	}
	lease, e := storage.V2StorageLease(o.Storage, true)
	if e != nil {
		return result, ErrV2Target
	}
	defer lease.Close()
	c, e := v2Connect(ctx, o.DSN)
	if e != nil {
		return result, e
	}
	defer v2Close(c)
	id, e := v2Preflight(ctx, c, o.Instance)
	if e != nil {
		return result, e
	}
	key, e := v2AEAD(ctx, o.KeyFile)
	if e != nil {
		return result, e
	}
	stage, clean, e := makeAppScratch(appParent(o), o.Storage)
	if e != nil {
		return result, appStep("private staging directory", e)
	}
	defer clean()
	f, e := appPrivateInput(ctx, o.LibraryManifest)
	if e != nil {
		return result, appStep("open certified inventory", e)
	}
	defer f.Close()
	cert, e := stage.OpenFile("input-library", os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if e != nil {
		return result, appStep("prepare inventory staging", e)
	}
	defer cert.Close()
	invHash := sha256.New()
	if _, e = io.Copy(&appLimitedWriter{out: io.MultiWriter(cert, invHash), remain: o.Budget}, &appContextReader{ctx, f}); e != nil {
		return result, appStep("copy certified inventory", e)
	}
	if hex.EncodeToString(invHash.Sum(nil)) != o.LibraryDigest {
		return result, appStep("certified snapshot digest does not match", ErrObjectReferences)
	}
	if _, e = cert.Seek(0, io.SeekStart); e != nil {
		return result, ErrV2Format
	}
	tx, e := v2Begin(ctx, c)
	if e != nil {
		return result, appStep("begin database snapshot", e)
	}
	defer v2Rollback(tx)
	if e = validateAppRestoreReferences(ctx, tx); e != nil {
		return result, appStep("snapshot source and chapter references", e)
	}
	if e = validateNoPendingStorageCleanups(ctx, tx); e != nil {
		return result, appStep("pending local book storage cleanup", e)
	}
	data := v2Manifest{Family: "ylreader-v2", Version: 2, Instance: id.InstanceID, Sequences: map[string]int64{}, Excluded: map[string]int64{}, Jobs: map[string]int64{}}
	m := appMeta{Data: data, Mode: appMode, LibraryID: o.LibraryID, CreatedUTC: time.Now().UTC().Format(time.RFC3339)}
	e = appAtomic(o.Archive, func(dst *os.File) error {
		s, e := newAppWriter(ctx, dst, key, o.Budget)
		if e != nil {
			return e
		}
		tw := tar.NewWriter(s)
		p := &v2Payload{meta: data}
		p.storeTable = func(t v2Table, columns string) (v2Entry, error) {
			return appWriteMember(ctx, tw, stage, "db/"+t.name, s.remaining, func(w io.Writer) (int64, error) { return v2CopyOut(ctx, c, t, columns, w) })
		}
		p.storeJobs = func() error { return nil }
		if e = v2Capture(ctx, c, tx, p, o.HeaderKeys); e != nil {
			return appStep("database capture", e)
		}
		totals, e := validateLedgerPaths(ctx, tx, cert, o.LibraryID)
		if e != nil {
			return appStep("inventory against database", e)
		}
		m.LibraryObjects, m.LibraryBytes = totals.objects, totals.bytes
		if _, e = cert.Seek(0, io.SeekStart); e != nil {
			return ErrV2Format
		}
		ent, e := appWritePreparedMember(ctx, tw, cert, inventoryName, totals.objects, s.remaining)
		if e != nil {
			return e
		}
		if e = cert.Close(); e != nil {
			return e
		}
		if e = stage.Remove("input-library"); e != nil {
			return e
		}
		p.meta.Entries = append(p.meta.Entries, ent)
		// COPY uses a bounded disk spool. References are never truncated and are
		// not materialized inside the JSON manifest or a restored jobs table.
		refs, e := stage.OpenFile("capture-jobs", os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		defer refs.Close()
		tag, e := c.PgConn().CopyTo(ctx, &appLimitedWriter{out: refs, remain: s.remaining},
			"COPY (SELECT id::text,status::text FROM public.jobs ORDER BY id) TO STDOUT WITH (FORMAT text, ENCODING 'UTF8')")
		if e != nil {
			return e
		}
		if _, e = refs.Seek(0, io.SeekStart); e != nil {
			return e
		}
		n, counts, e := appJobs(refs)
		if e != nil || n != tag.RowsAffected() || n != p.meta.Excluded["jobs"] {
			return ErrV2Format
		}
		if _, e = refs.Seek(0, io.SeekStart); e != nil {
			return e
		}
		ent, e = appWritePreparedMember(ctx, tw, refs, jobsName, n, s.remaining)
		if e != nil {
			return e
		}
		if e = refs.Close(); e != nil {
			return e
		}
		if e = stage.Remove("capture-jobs"); e != nil {
			return e
		}
		p.meta.Jobs = counts
		p.meta.Entries = append(p.meta.Entries, ent)
		m.Data = p.meta
		b, e := json.Marshal(m)
		if e != nil || len(b) > appMetadataMax {
			return ErrV2Format
		}
		if e = v2TarWrite(tw, manifestName, b); e != nil {
			return e
		}
		if e = tw.Close(); e != nil {
			return e
		}
		if e = s.finish(); e != nil {
			return e
		}
		if _, e = dst.Seek(0, io.SeekStart); e != nil {
			return e
		}
		_, result, e = appReadPackage(ctx, dst, o.KeyFile, o.Budget, stage, false)
		if e != nil {
			return appStep("written archive readback", e)
		}
		if e = tx.Commit(ctx); e != nil {
			return e
		}
		result.Operation = "backup"
		return nil
	})
	if e != nil {
		return V2Report{}, appStep("archive staging/publication", e)
	}
	return result, nil
}

func AppInspect(ctx context.Context, o V2Options) (V2Report, error) {
	var blank V2Report
	if !validAppBudget(o.Budget) {
		return blank, ErrV2Format
	}
	tmp, clean, e := makeAppScratch(appParent(o), "")
	if e != nil {
		return blank, e
	}
	defer clean()
	f, e := appPrivateInput(ctx, o.Archive)
	if e != nil {
		return blank, e
	}
	defer f.Close()
	_, result, e := appReadPackage(ctx, f, o.KeyFile, o.Budget, tmp, false)
	if e != nil {
		return blank, appStageErr(e)
	}
	if o.JobsReport != "" {
		j, e := tmp.Open(jobsName)
		if e != nil {
			return blank, e
		}
		defer j.Close()
		if e = appAtomic(o.JobsReport, func(w *os.File) error { _, e := io.Copy(w, &appContextReader{ctx, j}); return e }); e != nil {
			return blank, appStageErr(e)
		}
	}
	result.Operation = "inspect"
	return result, nil
}

func AppRestore(ctx context.Context, o V2Options) (V2Report, error) {
	var blank V2Report
	if !validAppBudget(o.Budget) || !validV2ID(o.LibraryID) || !outsideLibrary(o.Archive, o.Storage) {
		return blank, ErrV2Format
	}
	tmp, clean, e := makeAppScratch(appParent(o), o.Storage)
	if e != nil {
		return blank, e
	}
	defer clean()
	f, e := appPrivateInput(ctx, o.Archive)
	if e != nil {
		return blank, e
	}
	defer f.Close()
	m, result, e := appReadPackage(ctx, f, o.KeyFile, o.Budget, tmp, true)
	if e != nil {
		return blank, appStageErr(e)
	}
	if m.LibraryID != o.LibraryID {
		return blank, ErrObjectReferences
	}
	if _, e = newHeaderVerifier(m.Data.HeaderKeys, o.HeaderKeys); e != nil {
		return blank, e
	}
	redis, e := cache.ConfiguredRedis(o.ValkeyURL, "", time.Second)
	if e != nil || redis == nil || redis.ValidateV2RestoreOptions(o.Instance, o.ValkeyRunID) != nil {
		return blank, ErrV2Target
	}
	lease, e := storage.V2StorageLease(o.Storage, true)
	if e != nil {
		return blank, ErrV2Target
	}
	defer lease.Close()
	root, e := os.OpenRoot(o.Storage)
	if e != nil {
		return blank, ErrV2Target
	}
	defer root.Close()
	c, e := v2Connect(ctx, o.DSN)
	if e != nil {
		return blank, e
	}
	defer v2Close(c)
	id, e := v2Preflight(ctx, c, o.Instance)
	if e != nil {
		return blank, e
	}
	pending := func(stage string) (V2Report, error) {
		return blank, fmt.Errorf("%w: stopped at %s", ErrV2Pending, stage)
	}
	tx, e := v2BeginRestore(ctx, c)
	if e != nil {
		return blank, e
	}
	defer v2Rollback(tx)
	cols, cat, ledger, e := v2Catalog(ctx, tx)
	if e != nil || cat != m.Data.Catalog || ledger != m.Data.Ledger || id.InstanceID == m.Data.Instance {
		return blank, ErrV2Target
	}
	if e = v2EmptyDatabase(ctx, tx); e != nil {
		return blank, e
	}
	// A protected target is now positively identified as the empty new instance.
	tag, e := tx.Exec(ctx, "UPDATE public.product_database_identity SET restore_pending=true WHERE singleton AND instance_id=$1 AND NOT restore_pending", id.InstanceID)
	if e != nil || tag.RowsAffected() != 1 {
		return blank, ErrV2Target
	}
	if e = tx.Commit(ctx); e != nil {
		return pending("pending commit unconfirmed")
	}
	ledgerFile, e := tmp.Open(inventoryName)
	if e != nil {
		return pending("library inventory read")
	}
	defer ledgerFile.Close()
	if e = verifyLibrary(ctx, root, ledgerFile, m.LibraryID); e != nil {
		return pending("independent library is missing, different, damaged or has unsafe paths")
	}
	stage, e := v2BeginRestore(ctx, c)
	if e != nil {
		return pending("database stage setup")
	}
	defer v2Rollback(stage)
	return appFinishRestore(ctx, c, stage, cols, id, m, result, tmp, ledgerFile, redis, o)
}

func appFinishRestore(ctx context.Context, c *pgx.Conn, tx pgx.Tx, cols map[string]string, id migration.V2Identity, m appMeta, result V2Report, tmp *os.Root, manifest *os.File, redis *cache.Redis, o V2Options) (V2Report, error) {
	pend := func(stage string) (V2Report, error) {
		return V2Report{}, fmt.Errorf("%w: stopped at %s", ErrV2Pending, stage)
	}
	var trusted bool
	if tx.QueryRow(ctx, "SELECT restore_pending FROM public.product_database_identity WHERE singleton AND instance_id=$1 FOR UPDATE", id.InstanceID).Scan(&trusted) != nil || !trusted {
		return pend("identity recheck")
	}
	if e := v2EmptyDatabase(ctx, tx); e != nil {
		return pend("target was no longer empty")
	}
	_, catalog, ledger, e := v2Catalog(ctx, tx)
	if e != nil || catalog != m.Data.Catalog || ledger != m.Data.Ledger {
		return pend("schema changed during maintenance")
	}
	if e = v2ApplyTables(ctx, c, tx, &v2Payload{meta: m.Data, stage: tmp}, cols); e != nil {
		return pend(e.Error())
	}
	if e = validateAppRestoreReferences(ctx, tx); e != nil {
		return pend("database source and chapter references")
	}
	if e = validateRestoredHeaders(ctx, tx, m.Data.HeaderKeys, o.HeaderKeys); e != nil {
		return pend("encrypted source verification")
	}
	if _, e = manifest.Seek(0, io.SeekStart); e != nil {
		return pend("library inventory read")
	}
	if totals, e := validateLedgerPaths(ctx, tx, manifest, m.LibraryID); e != nil || totals.objects != m.LibraryObjects || totals.bytes != m.LibraryBytes {
		return pend("library ownership or chapter mapping")
	}
	if e = redis.BindV2Restored(ctx, id.InstanceID, o.ValkeyRunID); e != nil {
		return pend("new Valkey initialization: " + e.Error())
	}
	tag, e := tx.Exec(ctx, "UPDATE public.product_database_identity SET restore_pending=false WHERE singleton AND instance_id=$1 AND restore_pending", id.InstanceID)
	if e != nil || tag.RowsAffected() != 1 {
		return pend("final identity staging")
	}
	before, e := migration.CheckV2(ctx, tx)
	if e != nil || before.InstanceID != id.InstanceID {
		return pend("final database readback")
	}
	if e = tx.Commit(ctx); e != nil {
		return pend("commit unconfirmed; isolate and independently read back, do not retry")
	}
	result.Operation = "restore"
	result.TargetInstance = id.InstanceID
	return result, nil
}
