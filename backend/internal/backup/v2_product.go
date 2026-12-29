package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/pkg/cache"
	headercrypto "yreader/backend/internal/pkg/crypto"
	"yreader/backend/internal/pkg/storage"
)

type V2Options struct {
	DSN, Storage, Archive, KeyFile, Instance                       string
	ValkeyURL, ValkeyRunID                                         string
	HeaderKeys                                                     *headercrypto.Keyring
	LibraryManifest, LibraryID, LibraryDigest, Scratch, JobsReport string
	Budget                                                         int64
}

func v2CollectFiles(ctx context.Context, root *os.Root, p *v2Payload) error {
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if name == "." || name == "local" && d.IsDir() {
			return nil
		}
		if d.IsDir() {
			suffix, ok := strings.CutPrefix(name, "local/")
			if ok && validV2ID(suffix) {
				return nil
			}
			return ErrObjectReferences
		}
		if !d.Type().IsRegular() || !v2ObjectName.MatchString(name) {
			return ErrObjectReferences
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() > int64(v2MaxBytes-p.size) {
			return ErrObjectReferences
		}
		data, e := io.ReadAll(io.LimitReader(f, int64(v2MaxBytes-p.size+1)))
		if e != nil || int64(len(data)) != st.Size() {
			return ErrObjectReferences
		}
		return p.install("object/"+name, data, 0)
	})
}

func v2ObjectReferences(ctx context.Context, tx pgx.Tx, p *v2Payload) error {
	books := map[string]bool{}
	rows, e := tx.Query(ctx, `SELECT id::text FROM public.books WHERE book_type='local'`)
	if e != nil {
		return ErrObjectReferences
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil || !validV2ID(id) {
			rows.Close()
			return ErrObjectReferences
		}
		books[id] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return ErrObjectReferences
	}
	expected := map[string]bool{}
	rows, e = tx.Query(ctx, `SELECT b.id::text,c.chapter_index FROM public.books b JOIN public.chapters c ON c.book_id=b.id WHERE b.book_type='local' AND NOT c.is_volume`)
	if e != nil {
		return ErrObjectReferences
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var i int32
		if rows.Scan(&id, &i) != nil || !books[id] || i < 0 {
			return ErrObjectReferences
		}
		name := fmt.Sprintf("object/local/%s/%d.txt", id, i)
		b, ok := p.data[name]
		if !ok || !utf8.Valid(b) {
			return ErrObjectReferences
		}
		expected[name] = true
	}
	if rows.Err() != nil {
		return ErrObjectReferences
	}
	covers := map[string]bool{}
	for name, b := range p.data {
		if !strings.HasPrefix(name, "object/") {
			continue
		}
		if expected[name] {
			continue
		}
		bits := strings.Split(name, "/")
		if len(bits) != 4 || !books[bits[2]] || !strings.HasPrefix(bits[3], "cover.") || len(b) == 0 || len(b) > 8<<20 || covers[bits[2]] {
			return ErrObjectReferences
		}
		covers[bits[2]] = true
	}
	return nil
}

func V2Backup(ctx context.Context, o V2Options) (V2Report, error) {
	lease, e := storage.V2StorageLease(o.Storage, true)
	if e != nil {
		return V2Report{}, e
	}
	defer lease.Close()
	root, e := os.OpenRoot(o.Storage)
	if e != nil {
		return V2Report{}, ErrV2Target
	}
	defer root.Close()
	if o.Archive == o.Storage || strings.HasPrefix(o.Archive, o.Storage+"/") {
		return V2Report{}, ErrV2Format
	}
	c, e := v2Connect(ctx, o.DSN)
	if e != nil {
		return V2Report{}, e
	}
	defer v2Close(c)
	identity, e := v2Preflight(ctx, c, o.Instance)
	if e != nil {
		return V2Report{}, e
	}
	tx, e := v2Begin(ctx, c)
	if e != nil {
		return V2Report{}, e
	}
	defer v2Rollback(tx)
	p := &v2Payload{meta: v2Manifest{Family: "ylreader-v2", Version: 1, Instance: identity.InstanceID, Sequences: map[string]int64{}, Excluded: map[string]int64{}, Jobs: map[string]int64{}}, data: map[string][]byte{}}
	defer p.clearData()
	if e = v2Capture(ctx, c, tx, p, o.HeaderKeys); e != nil {
		return V2Report{}, e
	}
	if e = v2CollectFiles(ctx, root, p); e != nil {
		return V2Report{}, e
	}
	if e = v2ObjectReferences(ctx, tx, p); e != nil {
		return V2Report{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return V2Report{}, errors.New("v2 snapshot completion unconfirmed")
	}
	return p.write(ctx, o.Archive, o.KeyFile)
}

func v2Empty(ctx context.Context, tx pgx.Tx, root *os.Root) error {
	f, e := root.Open(".")
	if e != nil {
		return ErrV2Target
	}
	names, e := f.Readdirnames(1)
	_ = f.Close()
	if len(names) != 0 || e != io.EOF {
		return ErrV2Target
	}
	return v2EmptyDatabase(ctx, tx)
}

func v2EmptyDatabase(ctx context.Context, tx pgx.Tx) error {
	var tab []string
	for _, t := range v2Tables {
		tab = append(tab, "public."+t.name)
	}
	tab = append(tab, "public.browser_sessions", "public.jobs")
	if _, e := tx.Exec(ctx, "LOCK TABLE "+strings.Join(tab, ",")+" IN EXCLUSIVE MODE NOWAIT"); e != nil {
		return ErrV2Target
	}
	var checks []string
	for _, t := range tab {
		checks = append(checks, "NOT EXISTS(SELECT 1 FROM "+t+" LIMIT 1)")
	}
	var empty bool
	if tx.QueryRow(ctx, "SELECT "+strings.Join(checks, " AND ")).Scan(&empty) != nil || !empty {
		return ErrV2Target
	}
	return nil
}

func v2MarkPending(ctx context.Context, c *pgx.Conn, root *os.Root, p *v2Payload, identity string) (map[string]string, error) {
	tx, e := v2BeginRestore(ctx, c)
	if e != nil {
		return nil, e
	}
	defer v2Rollback(tx)
	cols, catalog, ledger, e := v2Catalog(ctx, tx)
	if e != nil || ledger != p.meta.Ledger || catalog != p.meta.Catalog || identity == p.meta.Instance {
		return nil, ErrV2Target
	}
	if e = v2Empty(ctx, tx, root); e != nil {
		return nil, e
	}
	tag, e := tx.Exec(ctx, `UPDATE public.product_database_identity SET restore_pending=true WHERE singleton AND instance_id=$1 AND NOT restore_pending`, identity)
	if e != nil || tag.RowsAffected() != 1 {
		return nil, ErrV2Target
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, ErrV2Pending
	}
	return cols, nil
}

func v2Stage(ctx context.Context, root *os.Root, p *v2Payload) (string, error) {
	if p.report.Objects == 0 {
		return "", nil
	}
	dir := ".v2-stage-" + uuid.NewString()
	if e := root.Mkdir(dir, 0700); e != nil {
		return "", e
	}
	for name, b := range p.data {
		if e := ctx.Err(); e != nil {
			return dir, e
		}
		if !strings.HasPrefix(name, "object/") {
			continue
		}
		name = dir + "/" + strings.TrimPrefix(name, "object/")
		parent := name[:strings.LastIndexByte(name, '/')]
		if e := root.MkdirAll(parent, 0700); e != nil {
			return dir, e
		}
		f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return dir, e
		}
		_, e = f.Write(b)
		if e == nil {
			e = f.Sync()
		}
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			return dir, errors.Join(e, closeErr)
		}
		check, e := root.ReadFile(name)
		if e != nil || len(b) != len(check) || v2Hash(b) != v2Hash(check) {
			return dir, ErrObjectReferences
		}
	}
	e := fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, e error) error {
		if e != nil || !d.IsDir() {
			return e
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		return f.Sync()
	})
	return dir, e
}

func V2Restore(ctx context.Context, o V2Options) (V2Report, error) {
	p, e := v2ReadPackage(ctx, o.Archive, o.KeyFile)
	if e != nil {
		return V2Report{}, e
	}
	defer p.clearData()
	if _, e = newHeaderVerifier(p.meta.HeaderKeys, o.HeaderKeys); e != nil {
		return V2Report{}, e
	}
	parsed, e := cache.ConfiguredRedis(o.ValkeyURL, "", time.Second)
	if e != nil || parsed == nil || len(o.ValkeyRunID) != 40 {
		return V2Report{}, ErrV2Target
	}
	lease, e := storage.V2StorageLease(o.Storage, true)
	if e != nil {
		return V2Report{}, e
	}
	defer lease.Close()
	root, e := os.OpenRoot(o.Storage)
	if e != nil {
		return V2Report{}, ErrV2Target
	}
	defer root.Close()
	c, e := v2Connect(ctx, o.DSN)
	if e != nil {
		return V2Report{}, e
	}
	defer v2Close(c)
	id, e := v2Preflight(ctx, c, o.Instance)
	if e != nil {
		return V2Report{}, e
	}
	cols, e := v2MarkPending(ctx, c, root, p, id.InstanceID)
	if e != nil {
		return V2Report{}, e
	}
	pending := func(stage string) (V2Report, error) {
		return V2Report{}, fmt.Errorf("%w: stopped at %s", ErrV2Pending, stage)
	}
	stage, e := v2Stage(ctx, root, p)
	// Leave only the explicitly pending identity/data on failure; this stage is
	// known to belong to this operation and never mistaken for published objects.
	if stage != "" {
		defer root.RemoveAll(stage)
	}
	if e != nil {
		return pending("object staging")
	}
	tx, e := v2BeginRestore(ctx, c)
	if e != nil {
		return pending("database start")
	}
	defer v2Rollback(tx)
	var trusted bool
	if tx.QueryRow(ctx, `SELECT restore_pending FROM public.product_database_identity WHERE singleton AND instance_id=$1 FOR UPDATE`, id.InstanceID).Scan(&trusted) != nil || !trusted {
		return pending("identity recheck")
	}
	if e = v2EmptyDatabase(ctx, tx); e != nil {
		return pending("target was no longer empty")
	}
	if e = v2ApplyTables(ctx, c, tx, p, cols); e != nil {
		return pending(e.Error())
	}
	if e = validateRestoredHeaders(ctx, tx, p.meta.HeaderKeys, o.HeaderKeys); e != nil {
		return pending("encrypted source verification")
	}
	if e = v2ObjectReferences(ctx, tx, p); e != nil {
		return pending("object ownership verification")
	}
	if e = parsed.BindV2Restored(ctx, id.InstanceID, o.ValkeyRunID); e != nil {
		return pending("empty Valkey identity initialization: " + e.Error())
	}
	if stage != "" {
		if e = storage.V2PublishLocal(lease, stage); e != nil {
			return pending("object publication")
		}
		if e = lease.Sync(); e != nil {
			return pending("object durability")
		}
	}
	tag, e := tx.Exec(ctx, `UPDATE public.product_database_identity SET restore_pending=false WHERE singleton AND instance_id=$1 AND restore_pending`, id.InstanceID)
	if e != nil || tag.RowsAffected() != 1 {
		return pending("final publication")
	}
	vi, e := migration.CheckV2(ctx, tx)
	if e != nil || vi.InstanceID != id.InstanceID {
		return pending("final schema readback")
	}
	if e = tx.Commit(ctx); e != nil {
		return pending("commit unconfirmed")
	}
	r := p.report
	r.Operation = "restore"
	r.TargetInstance = id.InstanceID
	return r, nil
}
