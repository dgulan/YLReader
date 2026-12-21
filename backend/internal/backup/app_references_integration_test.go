//go:build integration

package backup

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/migration"
)

func TestAppRestoreReferenceIntegritySynthetic(t *testing.T) {
	dsn := os.Getenv("YLREADER_R3_SYNTHETIC_REFERENCES_DSN")
	if dsn == "" {
		t.Skip("requires the R3 dedicated synthetic database")
	}
	instance := os.Getenv("YLREADER_R3_SYNTHETIC_REFERENCES_INSTANCE")
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !validV2ID(instance) {
		t.Fatal("missing fixture identity")
	}
	addr, err := netip.ParseAddr(cfg.Host)
	if err != nil || addr != netip.MustParseAddr("172.31.245.10") || cfg.Port != 5432 || cfg.Database != "ylreader_v2" || cfg.User != "ylreader_migrator" || len(cfg.Fallbacks) != 0 {
		t.Fatal("not the dedicated R3 fixture endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("fixture connection failed")
	}
	defer c.Close(context.Background())
	id, err := migration.CheckV2(ctx, c)
	if err != nil || id.InstanceID != instance {
		t.Fatal("fixture instance does not match")
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := v2EmptyDatabase(ctx, tx); err != nil {
		t.Fatal("fixture is not empty")
	}
	var beforeSequence string
	if err := tx.QueryRow(ctx, "SELECT last_value::text||'|'||is_called::text FROM public.chapters_id_seq").Scan(&beforeSequence); err != nil {
		t.Fatal("missing fixture sequence")
	}
	const fixture = `
INSERT INTO public.users (id,username,password_hash)
 VALUES ('10000000-0000-4000-8000-000000000001','synthetic-refs','never-a-login');
INSERT INTO public.book_sources (id,user_id,book_source_url,book_source_name,book_source_type) VALUES
 ('20000000-0000-4000-8000-000000000001','10000000-0000-4000-8000-000000000001','https://synthetic.test','Online',0),
 ('20000000-0000-4000-8000-000000000002','10000000-0000-4000-8000-000000000001','local://10000000-0000-4000-8000-000000000001','Local',3);
INSERT INTO public.books (id,user_id,book_type,normalized_name,name,active_source_id,active_book_url) VALUES
 ('30000000-0000-4000-8000-000000000001','10000000-0000-4000-8000-000000000001','online','online','Online','20000000-0000-4000-8000-000000000001','https://synthetic.test/book'),
 ('30000000-0000-4000-8000-000000000002','10000000-0000-4000-8000-000000000001','local','local','Local','20000000-0000-4000-8000-000000000002','local:30000000-0000-4000-8000-000000000002'),
 ('30000000-0000-4000-8000-000000000003','10000000-0000-4000-8000-000000000001','online','unbound','Awaiting new source',NULL,NULL);
INSERT INTO public.book_source_mappings (book_id,source_id,book_url) VALUES
 ('30000000-0000-4000-8000-000000000001','20000000-0000-4000-8000-000000000001','https://synthetic.test/book'),
 ('30000000-0000-4000-8000-000000000002','20000000-0000-4000-8000-000000000002','local:30000000-0000-4000-8000-000000000002');
INSERT INTO public.chapters (id,book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume) OVERRIDING SYSTEM VALUE VALUES
 (1,'30000000-0000-4000-8000-000000000001','20000000-0000-4000-8000-000000000001',0,0,'Start','start','https://synthetic.test/ch','zero',false),
 (2,'30000000-0000-4000-8000-000000000001','20000000-0000-4000-8000-000000000001',NULL,1,'Volume','volume','volume:1','one',true);
INSERT INTO public.chapter_source_overrides (user_id,book_id,chapter_index,source_id,chapter_url,status) VALUES
 ('10000000-0000-4000-8000-000000000001','30000000-0000-4000-8000-000000000001',4,'20000000-0000-4000-8000-000000000001','https://synthetic.test/stale','stale');`
	if _, err := tx.Exec(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	if err := validateAppRestoreReferences(ctx, tx); err != nil {
		t.Fatalf("valid local/online/awaiting-source/volume/stale: %v", err)
	}
	for _, tc := range []struct{ name, sql string }{
		{"active_source_kind", "UPDATE public.books SET active_source_id='20000000-0000-4000-8000-000000000002' WHERE normalized_name='online'"},
		{"active_url_blank", "UPDATE public.books SET active_book_url=' ' WHERE normalized_name='online'"},
		{"mapping_source_kind", "UPDATE public.book_source_mappings SET source_id='20000000-0000-4000-8000-000000000002' WHERE book_url='https://synthetic.test/book'"},
		{"mapping_required_url", "UPDATE public.book_source_mappings SET book_url='' WHERE book_url='https://synthetic.test/book'"},
		{"local_mapping_url", "UPDATE public.book_source_mappings SET book_url='local:not-this-book' WHERE source_id='20000000-0000-4000-8000-000000000002'"},
		{"chapter_source_kind", "UPDATE public.chapters SET source_id='20000000-0000-4000-8000-000000000002' WHERE url_hash='zero'"},
		{"readable_chapter_url", "UPDATE public.chapters SET url='/relative' WHERE url_hash='zero'"},
		{"override_source_kind", "UPDATE public.chapter_source_overrides SET source_id='20000000-0000-4000-8000-000000000002'"},
		{"override_local_book", "UPDATE public.chapter_source_overrides SET book_id='30000000-0000-4000-8000-000000000002'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nested, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer nested.Rollback(context.Background())
			if tag, err := nested.Exec(ctx, tc.sql); err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("synthetic row not established: %v", err)
			}
			if err := validateAppRestoreReferences(ctx, nested); !errors.Is(err, ErrObjectReferences) {
				t.Fatalf("invalid reference not refused: %v", err)
			}
		})
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var afterSequence string
	if err := c.QueryRow(ctx, "SELECT last_value::text||'|'||is_called::text FROM public.chapters_id_seq").Scan(&afterSequence); err != nil || afterSequence != beforeSequence {
		t.Fatal("fixture sequence changed")
	}
	var count int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM public.users").Scan(&count); err != nil || count != 0 {
		t.Fatal("synthetic rows did not roll back")
	}
}
