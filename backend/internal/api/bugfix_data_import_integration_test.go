//go:build integration

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"yreader/backend/internal/pkg/crypto"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

type dataImportFetch struct{ body string }

func (f *dataImportFetch) Get(_ context.Context, u string, _ http.Header) (*fetcher.Response, error) {
	return &fetcher.Response{StatusCode: 200, Body: []byte(f.body), FinalURL: u}, nil
}

func TestDataImportPreviewBinding(t *testing.T) {
	db := testutil.TestPool(t)
	owner, peer := w33User(t, db), w33User(t, db)
	const a = "https://a.fixture.invalid"
	const b = "https://b.fixture.invalid"
	const baseBody = `[{"bookSourceUrl":"https://a.fixture.invalid","bookSourceName":"new A"}]`
	f := &dataImportFetch{body: baseBody}
	s := NewServer(Deps{Sources: service.NewSourceService(db).WithFetcher(f)})
	for _, u := range []string{owner.String(), peer.String()} {
		w33Exec(t, db, "INSERT INTO book_sources(user_id,book_source_url,book_source_name) VALUES($1,$2,'old A')", u, a)
	}
	preview := w33HTTP(t, owner, "POST", "/sources/import-url", `{"url":"https://fixture.invalid","dry_run":true}`, func(w http.ResponseWriter, r *http.Request) {
		s.ImportSourcesFromUrl(w, r, ImportSourcesFromUrlParams{})
	})
	if preview.Code != 200 {
		t.Fatalf("preview HTTP %d %s", preview.Code, preview.Body)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(baseBody)))
	if !strings.Contains(preview.Body.String(), sum) {
		t.Error("preview missing raw payload digest")
	}
	f.body = `[{"bookSourceUrl":"https://a.fixture.invalid","bookSourceName":"new A"},{"bookSourceUrl":"https://b.fixture.invalid","bookSourceName":"new B"}]`
	commit := func(digest string) {
		out := w33HTTP(t, owner, "POST", "/sources/import-url", fmt.Sprintf(`{"url":"https://fixture.invalid","conflict_mode":"overwrite","expected_payload_sha256":%q,"overwrite_urls":[%q]}`, digest, a), func(w http.ResponseWriter, r *http.Request) {
			s.ImportSourcesFromUrl(w, r, ImportSourcesFromUrlParams{})
		})
		t.Logf("commit %d %s", out.Code, out.Body)
		if out.Code != 409 || !strings.Contains(out.Body.String(), "import_preview_changed") {
			t.Error("changed snapshot must reject 409")
		}
	}
	commit(sum)
	if got := w33Read(t, db, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url=$2", owner, a); got != "old A" {
		t.Errorf("changed import overwrote A: %q", got)
	}
	if got := w33Read(t, db, "SELECT count(*)::text FROM book_sources WHERE user_id=$1 AND book_source_url=$2", owner, b); got != "0" {
		t.Errorf("changed import wrote B: %s", got)
	}
	// Isolate the confirmed-list test even after a baseline mutation, then model a
	// row created after the second preview before the same snapshot is submitted.
	w33Exec(t, db, "DELETE FROM book_sources WHERE user_id=$1 AND book_source_url=$2", owner, b)
	w33Exec(t, db, "UPDATE book_sources SET book_source_name='old A' WHERE user_id=$1 AND book_source_url=$2", owner, a)
	preview = w33HTTP(t, owner, "POST", "/sources/import-url", `{"url":"https://fixture.invalid","dry_run":true}`, func(w http.ResponseWriter, r *http.Request) {
		s.ImportSourcesFromUrl(w, r, ImportSourcesFromUrlParams{})
	})
	if preview.Code != 200 {
		t.Fatal(preview.Body.String())
	}
	w33Exec(t, db, "INSERT INTO book_sources(user_id,book_source_url,book_source_name) VALUES($1,$2,'concurrent B')", owner, b)
	sum = fmt.Sprintf("%x", sha256.Sum256([]byte(f.body)))
	out := w33HTTP(t, owner, "POST", "/sources/import-url", fmt.Sprintf(`{"url":"https://fixture.invalid","conflict_mode":"overwrite","expected_payload_sha256":%q,"overwrite_urls":[%q]}`, sum, a), func(w http.ResponseWriter, r *http.Request) {
		s.ImportSourcesFromUrl(w, r, ImportSourcesFromUrlParams{})
	})
	if out.Code != 200 {
		t.Fatal(out.Body.String())
	}
	if got := w33Read(t, db, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url=$2", owner, b); got != "concurrent B" {
		t.Errorf("unconfirmed duplicate overwritten: %q", got)
	}
	if got := w33Read(t, db, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url=$2", owner, a); got != "new A" {
		t.Errorf("confirmed duplicate not updated: %q", got)
	}
	if got := w33Read(t, db, "SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url=$2", peer, a); got != "old A" {
		t.Errorf("peer changed: %q", got)
	}
}

func TestDataImportSourcePrecision(t *testing.T) {
	db := testutil.TestPool(t)
	owner := w33User(t, db)
	const precise = `{"future":{"code":9007199254740993,"decimal":0.1234567890123456789}}`
	ring, err := crypto.NewKeyring("synthetic", map[string][]byte{"synthetic": bytes.Repeat([]byte{'X'}, crypto.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	crypto.SetDefaultKeyring(ring)
	t.Cleanup(func() { crypto.SetDefaultKeyring(nil) })
	const header = `{"Cookie":"synthetic-cookie","X-Future":9007199254740993}`
	var id SourceId
	if err := db.QueryRow(t.Context(), "INSERT INTO book_sources(user_id,book_source_url,book_source_name,rules) VALUES($1,'https://precision.fixture.invalid','fixture',$2::jsonb) RETURNING id", owner, precise).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s := NewServer(Deps{Sources: service.NewSourceService(db)})
	get := func() {
		out := w33HTTP(t, owner, "GET", "/sources/"+id.String(), "", func(w http.ResponseWriter, r *http.Request) { s.GetSource(w, r, id) })
		if out.Code != 200 {
			t.Fatal(out.Body.String())
		}
		for _, marker := range []string{"9007199254740993", "0.1234567890123456789"} {
			if !strings.Contains(out.Body.String(), marker) {
				t.Errorf("GET lost %s", marker)
			}
		}
	}
	get()
	version := w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id)
	out := w33HTTP(t, owner, "PUT", "/sources/"+id.String(), `{"version":`+version+`,"rules":`+precise+`}`, func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) })
	if out.Code != 200 {
		t.Fatal(out.Body.String())
	}
	got := w33Read(t, db, "SELECT rules::text FROM book_sources WHERE id=$1", id)
	for _, marker := range []string{"9007199254740993", "0.1234567890123456789"} {
		if !strings.Contains(got, marker) {
			t.Errorf("PUT storage lost %s", marker)
		}
	}
	get()
	list := w33HTTP(t, owner, "GET", "/sources", "", func(w http.ResponseWriter, r *http.Request) { s.ListSources(w, r, ListSourcesParams{}) })
	if list.Code != 200 || !strings.Contains(list.Body.String(), "9007199254740993") || !strings.Contains(list.Body.String(), "0.1234567890123456789") {
		t.Fatalf("list lost exact rules: %d", list.Code)
	}
	version = w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id)
	for _, invalid := range []string{`"rules":[]`, `"rules":null`, `"rules":{"search":"bad"}`, `"header":42`, `"header":{"value":"\u0000"}`} {
		result := w33HTTP(t, owner, "PUT", "/sources/"+id.String(), `{"version":`+version+","+invalid+`}`, func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) })
		if result.Code != 400 {
			t.Errorf("invalid rule/header shape accepted: HTTP %d", result.Code)
		}
	}
	if current := w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id); current != version {
		t.Error("invalid edit mutated version")
	}
	// Exercise raw header encryption, GET and metadata-only preservation.
	saved := w33HTTP(t, owner, "PUT", "/sources/"+id.String(), `{"version":`+version+`,"header":`+header+`}`, func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) })
	if saved.Code != 200 || !strings.Contains(saved.Body.String(), "X-Future") || !strings.Contains(saved.Body.String(), "9007199254740993") {
		t.Fatalf("header raw round-trip HTTP %d", saved.Code)
	}
	if got := w33Read(t, db, "SELECT header::text FROM book_sources WHERE id=$1", id); !strings.Contains(got, "__enc") || strings.Contains(got, "synthetic-cookie") {
		t.Fatal("header not sealed")
	}
	version = w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id)
	saved = w33HTTP(t, owner, "PUT", "/sources/"+id.String(), `{"version":`+version+`,"book_source_name":"renamed"}`, func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) })
	if saved.Code != 200 || !strings.Contains(saved.Body.String(), "9007199254740993") || !strings.Contains(saved.Body.String(), "0.1234567890123456789") || !strings.Contains(saved.Body.String(), "synthetic-cookie") {
		t.Fatalf("metadata-only edit lost raw fields HTTP %d", saved.Code)
	}
	stale := w33HTTP(t, owner, "PUT", "/sources/"+id.String(), `{"version":`+version+`,"book_source_name":"stale"}`, func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) })
	if stale.Code != 409 {
		t.Errorf("stale CAS accepted HTTP %d", stale.Code)
	}
}
