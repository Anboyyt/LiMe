package store

import "testing"

// 0045 原本把剧/季的 playstate 整行删掉，连 is_favorite 一起丢了。
// 这里锁住修复后的行为：收藏保留，进度清零，非收藏的剧/季记录清掉。
func TestMigration0045KeepsSeriesFavorites(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	for _, row := range []struct {
		user, item string
		pos        int64
		played     int
		fav        int
	}{
		{"u1", "s1", 120, 0, 1}, // 剧集收藏
		{"u1", "se1", 60, 0, 0}, // 季的误报进度
		{"u1", "m1", 0, 0, 1},   // 电影收藏不应受影响
	} {
		if _, err := db.Exec(`
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, updated_at)
VALUES (?, ?, ?, ?, ?, 1)`, row.user, row.item, row.pos, row.played, row.fav); err != nil {
			t.Fatalf("seed playstate %s: %v", row.item, err)
		}
	}

	raw, err := migrationsFS.ReadFile("migrations/0045_clean_series_playstates.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range splitStatements(string(raw)) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("run 0045: %v", err)
		}
	}

	var pos, played, fav int
	if err := db.QueryRow(`
SELECT position_ticks, played, is_favorite FROM playstates WHERE user_id='u1' AND item_id='s1'`).
		Scan(&pos, &played, &fav); err != nil {
		t.Fatalf("series favorite should survive: %v", err)
	}
	if fav != 1 || pos != 0 || played != 0 {
		t.Fatalf("series favorite = pos %d played %d fav %d, want 0/0/1", pos, played, fav)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM playstates WHERE item_id='se1'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("non-favorite season playstate should be deleted, got %d", n)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM playstates WHERE item_id='m1' AND is_favorite=1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("movie favorite should remain, got %d", n)
	}
}
