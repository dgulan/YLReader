//go:build integration

package service

import (
	"testing"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func TestOrderedRuleBudgetsPerProjection(t *testing.T) {
	ctx := t.Context()
	pool := testutil.TestPool(t)
	uid := seedUserForServiceTest(t, pool)
	// Title-only rows must not displace body rows. All-scope rows after the
	// title budget still participate in the content projection.
	_, err := pool.Exec(ctx, `INSERT INTO replace_rules(user_id,name,pattern,replacement,scope,order_index)
 SELECT $1,'r'||i,'^A$','B',CASE WHEN i<=256 THEN 'title' ELSE 'all' END,i FROM generate_series(1,513) i`, uid)
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.NewReplaceRuleRepository()
	body, titles, err := readingRules(ctx, pool, uid)
	if err != nil || len(body) != 256 || len(titles) != 256 || body[0].OrderIndex != 257 || body[255].OrderIndex != 512 {
		t.Fatalf("body=%d title=%d err=%v", len(body), len(titles), err)
	}
	other, err := repo.ListEnabledForContent(ctx, pool, uid)
	if err != nil || len(other) != len(body) || other[255].ID != body[255].ID {
		t.Fatal("prefetch diverged", err)
	}
	all, err := repo.List(ctx, pool, uid, nil)
	if err != nil || len(all) != 513 {
		t.Fatal("management list lost rules", err)
	}
}
