//go:build integration

package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOPT06TOCUpdatesOnlyFetchedMapping(t *testing.T) {
	const active = "https://opt06-active.fixture.invalid"
	const preview = "https://opt06-preview.fixture.invalid"
	const rules = `{"toc":{"chapterList":"ul.list li","chapterName":"a@text","chapterUrl":"a@href"}}`
	fixed := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		standby bool
	}{
		{"active_binding_with_same_source_alternative", false},
		{"preview_most_recent_binding", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			const toc = "/directory"
			origin := active
			if c.standby {
				origin = preview
			}
			mock := newTOCMock(map[string]string{origin + toc: tocPage(false, []string{"/chap/expected"}, ""), origin + "/unused": tocPage(false, []string{"/chap/wrong"}, "")})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			activeSource := seedSource(t, pool, uid, active, rules)
			_, book := createBook(t, base, token, "目录绑定时间", activeSource, active+"/book")
			var targetSource = activeSource
			if c.standby {
				targetSource = seedSource(t, pool, uid, preview, rules)
			}
			insert := func(detail, tocurl string) uuid.UUID {
				t.Helper()
				var id uuid.UUID
				err := pool.QueryRow(t.Context(), `INSERT INTO book_source_mappings(book_id,source_id,book_url,toc_url,sync_status,last_synced_at) VALUES($1,$2,$3,$4,'pending',$5) RETURNING id`, book.ID, targetSource, detail, tocurl, fixed).Scan(&id)
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			var selected, unused uuid.UUID
			if c.standby {
				unused = insert(origin+"/alternate", origin+"/unused")
				selected = insert(origin+"/book", origin+toc)
			} else {
				err := pool.QueryRow(t.Context(), `UPDATE book_source_mappings SET toc_url=$3,last_synced_at=$4 WHERE book_id=$1 AND source_id=$2 AND sync_status='active' RETURNING id`, book.ID, targetSource, origin+toc, fixed).Scan(&selected)
				if err != nil {
					t.Fatal(err)
				}
				unused = insert(origin+"/alternate", origin+"/unused")
			}
			before := mock.Count()
			code, list := getChapters(t, base, token, book.ID.String(), "?refresh=true&source_id="+targetSource.String())
			if code != http.StatusOK || list.SourceID != targetSource || list.Total != 1 || len(list.Items) != 1 || list.Items[0].Url != origin+"/chap/expected" || list.RefreshedAt == nil || mock.Count()-before != 1 {
				t.Fatalf("unexpected refresh: %d %+v", code, list)
			}
			stamp, err := time.Parse(time.RFC3339Nano, *list.RefreshedAt)
			if err != nil || !stamp.After(fixed) {
				t.Fatalf("bad selected time %v %v", stamp, err)
			}
			read := func(id uuid.UUID) (time.Time, string) {
				t.Helper()
				var at time.Time
				var status string
				if err := pool.QueryRow(t.Context(), "SELECT last_synced_at,sync_status FROM book_source_mappings WHERE id=$1", id).Scan(&at, &status); err != nil {
					t.Fatal(err)
				}
				return at, status
			}
			selAt, selStatus := read(selected)
			otherAt, otherStatus := read(unused)
			wantStatus := "active"
			if c.standby {
				wantStatus = "pending"
			}
			if !selAt.Equal(stamp) || selStatus != wantStatus || otherStatus != "pending" {
				t.Fatalf("selected time/state changed unexpectedly: %v %s/%s", selAt, selStatus, otherStatus)
			}
			if !otherAt.Equal(fixed) {
				t.Errorf("UNFETCHED_MAPPING_STAMP advanced to %s; want %s", otherAt, fixed)
			}
			var current uuid.UUID
			if err := pool.QueryRow(t.Context(), "SELECT active_source_id FROM books WHERE id=$1 AND user_id=$2", book.ID, uid).Scan(&current); err != nil || current != activeSource {
				t.Fatalf("active source changed: %v, %v", current, err)
			}
		})
	}
}
