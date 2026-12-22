package store

import (
	"strings"
	"testing"
)

// tombstone 回迁按云盘文件 / sha1 查重新入库的片源，必须走部分索引：
// 少了非空条件 SQLite 会退化成全表扫 30 万行 media_sources。
func TestTombstoneLookupsUseIndexes(t *testing.T) {
	db := newTestDB(t)
	cases := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name: "tombstone cloud lookup",
			query: `SELECT ms.item_id FROM media_sources ms
WHERE ms.item_id <> ? AND ms.drive_id = ? AND ms.cloud_file_id = ? AND ms.cloud_file_id <> ''
LIMIT 1`,
			args:      []any{"old", "5", "123"},
			wantIndex: "idx_media_sources_cloud",
		},
		{
			name: "tombstone sha1 lookup",
			query: `SELECT ms.item_id FROM media_sources ms
WHERE ms.item_id <> ? AND ms.sha1_etag = ? AND ms.sha1_etag <> ''
LIMIT 1`,
			args:      []any{"old", "ABC"},
			wantIndex: "idx_media_sources_sha1",
		},
		{
			name: "item by cloud file",
			query: `SELECT ms.item_id FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ? AND i.type = ? AND ms.drive_id = ? AND ms.cloud_file_id = ? AND ms.cloud_file_id <> ''
LIMIT 1`,
			args:      []any{"lib", TypeMovie, "5", "123"},
			wantIndex: "idx_media_sources_cloud",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 先跑一条普通查询让连接加载最新 schema：modernc 在新连接上把
			// EXPLAIN QUERY PLAN 作为第一条语句时看不到迁移新增的索引。
			var warm int
			if err := db.QueryRow(`SELECT COUNT(*) FROM media_sources`).Scan(&warm); err != nil {
				t.Fatalf("warm connection: %v", err)
			}
			rows, err := db.Query("EXPLAIN QUERY PLAN "+c.query, c.args...)
			if err != nil {
				t.Fatalf("explain: %v", err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatalf("scan plan: %v", err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("plan rows: %v", err)
			}
			joined := strings.Join(plan, " | ")
			if !strings.Contains(joined, c.wantIndex) {
				t.Fatalf("plan should use %s, got: %s", c.wantIndex, joined)
			}
		})
	}
}
