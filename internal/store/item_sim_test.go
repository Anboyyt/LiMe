package store

import (
	"context"
	"testing"
)

// 相似推荐覆盖索引依赖的 sim_has_image / sim_has_overview 要随写入更新。
func TestItemSimFlagsTriggers(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	item := &Item{
		ID: "mimg", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "有图电影", SortName: "有图电影", ImagePath: "images/x.jpg", Overview: "简介",
	}
	if err := db.UpsertItem(context.Background(), item); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	var img, ov int
	if err := db.QueryRow(`SELECT sim_has_image, sim_has_overview FROM items WHERE id = ?`, "mimg").Scan(&img, &ov); err != nil {
		t.Fatal(err)
	}
	if img != 1 || ov != 1 {
		t.Fatalf("after insert flags = (%d,%d), want (1,1)", img, ov)
	}

	if _, err := db.Exec(`UPDATE items SET overview = '' WHERE id = ?`, "mimg"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT sim_has_image, sim_has_overview FROM items WHERE id = ?`, "mimg").Scan(&img, &ov); err != nil {
		t.Fatal(err)
	}
	if img != 1 || ov != 0 {
		t.Fatalf("after clearing overview flags = (%d,%d), want (1,0)", img, ov)
	}

	if _, err := db.Exec(`UPDATE items SET image_path = '' WHERE id = ?`, "mimg"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT sim_has_image, sim_has_overview FROM items WHERE id = ?`, "mimg").Scan(&img, &ov); err != nil {
		t.Fatal(err)
	}
	if img != 0 || ov != 0 {
		t.Fatalf("after clearing image flags = (%d,%d), want (0,0)", img, ov)
	}
}

// 相似推荐实际查询必须命中部分覆盖索引，否则 Movie/Series 会回表读大字段。
func TestSimilarItemsUsesCoveringIndex(t *testing.T) {
	db := newTestDB(t)
	seedSimilarFixture(t, db)
	var warm int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&warm); err != nil {
		t.Fatal(err)
	}
	const q = `WITH g AS (
		SELECT item_id, COUNT(*) AS c FROM item_genres WHERE genre IN (?) GROUP BY item_id
	)
	SELECT i.id FROM g
	CROSS JOIN items i INDEXED BY idx_items_sim_cover ON i.id = g.item_id
	LEFT JOIN (SELECT item_id, COUNT(*) AS c FROM item_persons WHERE name_lower IN (?) GROUP BY item_id) p
		ON p.item_id = i.id
	WHERE i.type IN ('Movie', 'Series') AND i.type = ? AND i.id <> ?
	ORDER BY (3*g.c + 2*COALESCE(p.c, 0) + 0.3*COALESCE(i.community_rating, 0)
		+ i.sim_has_image + 0.5*i.sim_has_overview
		- CASE WHEN ? > 0 AND i.production_year > 0
		       THEN 0.2 * MIN(ABS(i.production_year - ?), 10) ELSE 0 END) DESC,
		i.community_rating DESC, i.created_at DESC
	LIMIT ?`
	rows, err := db.Query("EXPLAIN QUERY PLAN "+q, "动作", "张三", TypeMovie, "m1", 2020, 2020, 10)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		if detail == "SEARCH i USING COVERING INDEX idx_items_sim_cover (type=? AND id=?)" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("similar query should use idx_items_sim_cover as a covering index")
	}
}
