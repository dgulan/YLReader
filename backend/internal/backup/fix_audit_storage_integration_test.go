//go:build integration && linux

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/migration"
)

func auditBackupPool(t *testing.T, db string) (*pgxpool.Pool, string, string) {
	t.Helper()
	if os.Getenv("AUDIT_STORAGE_FIXTURE") != "/fixture" {
		t.Skip("dedicated isolated backup fixture required")
	}
	dsn := "host=/fixture/pg port=5432 sslmode=disable user=ylreader_migrator dbname=" + db
	p, e := pgxpool.New(t.Context(), dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(p.Close)
	if e = migration.UpV2(t.Context(), p); e != nil {
		t.Fatal(e)
	}
	id, e := migration.CheckV2(t.Context(), p)
	if e != nil {
		t.Fatal(e)
	}
	return p, dsn, id.InstanceID
}
func auditBackupOptions(t *testing.T, dsn, id string) V2Options {
	t.Helper()
	base, e := os.MkdirTemp("/fixture", "audit-backup-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	root := filepath.Join(base, "library")
	if e = os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	key := filepath.Join(base, "key")
	if e = os.WriteFile(key, bytes.Repeat([]byte{42}, 32), 0600); e != nil {
		t.Fatal(e)
	}
	o := V2Options{DSN: dsn, Storage: root, Instance: id, KeyFile: key, Archive: filepath.Join(base, "format2"), LibraryID: uuid.NewString(), LibraryManifest: filepath.Join(base, "inventory"), Budget: DefaultAppBudget}
	if e = SealLibrary(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(o.LibraryManifest)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(raw)
	o.LibraryDigest = hex.EncodeToString(sum[:])
	return o
}
func TestAuditStorageP1_2BackupBadReference(t *testing.T) {
	p, dsn, id := auditBackupPool(t, "audit_bad")
	o := auditBackupOptions(t, dsn, id)
	if _, e := p.Exec(t.Context(), `INSERT INTO users(id,username,password_hash) VALUES('10000000-0000-4000-8000-000000000001','synthetic','never-login'); INSERT INTO book_sources(id,user_id,book_source_url,book_source_name) VALUES('20000000-0000-4000-8000-000000000001','10000000-0000-4000-8000-000000000001','https://fixture.invalid','fixture'); INSERT INTO books(id,user_id,book_type,normalized_name,name,active_source_id,active_book_url) VALUES('30000000-0000-4000-8000-000000000001','10000000-0000-4000-8000-000000000001','online','fixture','fixture','20000000-0000-4000-8000-000000000001','https://fixture.invalid/book'); INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES('30000000-0000-4000-8000-000000000001','20000000-0000-4000-8000-000000000001',0,0,'broken','broken','/relative','fixture')`); e != nil {
		t.Fatal(e)
	}
	_, e := AppBackup(t.Context(), o)
	if !errors.Is(e, ErrObjectReferences) {
		t.Errorf("bad snapshot published or wrong error: %v", e)
	}
	if _, e = os.Stat(o.Archive); !errors.Is(e, os.ErrNotExist) {
		t.Errorf("bad archive landed: %v", e)
	}
}
func TestAuditStorageP2_13RestoreOptions(t *testing.T) {
	_, dsn, id := auditBackupPool(t, "audit_good")
	o := auditBackupOptions(t, dsn, id)
	if _, e := AppBackup(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	if _, e := AppInspect(t.Context(), o); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ db, url, pin string }{
		{"audit_tgt_db", "redis://:synthetic-audit-only@127.0.0.1:6379/1", os.Getenv("AUDIT_STORAGE_VALKEY_RUN")},
		{"audit_tgt_pass", "redis://127.0.0.1:6379/0", os.Getenv("AUDIT_STORAGE_VALKEY_RUN")},
		{"audit_tgt_pin", "redis://:synthetic-audit-only@127.0.0.1:6379/0", "ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ"},
	} {
		t.Run(tc.db, func(t *testing.T) {
			p, targetDSN, targetID := auditBackupPool(t, tc.db)
			copy := o
			copy.DSN = targetDSN
			copy.Instance = targetID
			copy.Storage = filepath.Join(filepath.Dir(o.Storage), tc.db)
			if e := os.Mkdir(copy.Storage, 0700); e != nil {
				t.Fatal(e)
			}
			copy.ValkeyURL = tc.url
			copy.ValkeyRunID = tc.pin
			_, e := AppRestore(t.Context(), copy)
			var pending bool
			var users int
			if q := p.QueryRow(context.Background(), "SELECT restore_pending,(SELECT count(*) FROM users) FROM product_database_identity").Scan(&pending, &users); q != nil {
				t.Fatal(q)
			}
			if !errors.Is(e, ErrV2Target) || pending || users != 0 {
				t.Fatalf("invalid config poisoned empty target: err=%v pending=%v users=%d", e, pending, users)
			}
		})
	}
}
