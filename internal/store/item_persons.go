package store

import (
	"context"
	"strings"
)

const (
	itemPersonsBackfillKey      = "item_persons_backfill"
	itemPersonsActorBackfillKey = "item_persons_actor_backfill_v1"
)

// BackfillItemPersonActors 给老库补 is_actor 标记。
// 迁移只能把已有行默认成 1，这里按 items.people 的 Type 重新算一遍：
// 导演/编剧等非演员行置 0，演员行置 1，/Persons 随后只返回演员。
func (d *DB) BackfillItemPersonActors(ctx context.Context) (int, error) {
	if v, err := d.GetSetting(ctx, itemPersonsActorBackfillKey); err == nil && v == "done" {
		return 0, nil
	}
	total := 0
	lastID := ""
	for {
		ids, err := d.itemIDsWithPeopleAfter(ctx, lastID, 400)
		if err != nil {
			return total, err
		}
		if len(ids) == 0 {
			break
		}
		lastID = ids[len(ids)-1]
		args := make([]any, 0, len(ids))
		for _, id := range ids {
			args = append(args, id)
		}
		in := placeholders(len(ids))

		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return total, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE item_persons SET is_actor = 0 WHERE item_id IN (`+in+`)`, args...); err != nil {
			_ = tx.Rollback()
			return total, err
		}
		res, err := tx.ExecContext(ctx, `
INSERT INTO item_persons (item_id, name, name_lower, is_actor)
SELECT i.id,
       MIN(TRIM(json_extract(p.value, '$.Name'))),
       LOWER(TRIM(json_extract(p.value, '$.Name'))),
       1
FROM items i, json_each(CASE WHEN json_valid(i.people) THEN i.people ELSE '[]' END) p
WHERE i.id IN (`+in+`)
  AND TRIM(COALESCE(json_extract(p.value, '$.Name'), '')) <> ''
  AND LOWER(TRIM(COALESCE(json_extract(p.value, '$.Type'), 'Actor')))
      IN ('actor', 'gueststar', 'guest star')
GROUP BY 1, 3
ON CONFLICT(item_id, name_lower) DO UPDATE SET is_actor = 1`, args...)
		if err != nil {
			_ = tx.Rollback()
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
	}
	if err := d.SetSetting(ctx, itemPersonsActorBackfillKey, "done"); err != nil {
		return total, err
	}
	return total, nil
}

// EnsureItemPersonsIndex 创建维护 item_persons 的触发器。
// 迁移文件按分号切分，BEGIN...END 里的分号会被切坏，所以触发器必须单独 Exec。
//
// 触发器每次启动都重建：老库里的定义可能是旧版本，IF NOT EXISTS 不会更新。
// SELECT 里按 name_lower 聚合，是因为 SQLite 的 UPSERT 触发 AFTER UPDATE 时，
// 同一条 INSERT OR IGNORE ... SELECT 里的重复行仍可能报 UNIQUE 错误
// （people 里存在同名但大小写不同的演员时就会触发）。
func (d *DB) EnsureItemPersonsIndex(ctx context.Context) error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS item_persons_ai`,
		`CREATE TRIGGER item_persons_ai AFTER INSERT ON items
WHEN new.people <> ''
BEGIN
    INSERT OR IGNORE INTO item_persons (item_id, name, name_lower, is_actor)
    SELECT new.id,
           MIN(TRIM(json_extract(p.value, '$.Name'))),
           LOWER(TRIM(json_extract(p.value, '$.Name'))),
           MAX(CASE WHEN LOWER(TRIM(COALESCE(json_extract(p.value, '$.Type'), 'Actor')))
                     IN ('actor', 'gueststar', 'guest star') THEN 1 ELSE 0 END)
    FROM json_each(CASE WHEN json_valid(new.people) THEN new.people ELSE '[]' END) p
    WHERE TRIM(COALESCE(json_extract(p.value, '$.Name'), '')) <> ''
    GROUP BY 3;
END`,
		`DROP TRIGGER IF EXISTS item_persons_au`,
		`CREATE TRIGGER item_persons_au AFTER UPDATE OF people ON items
WHEN old.people IS NOT new.people
BEGIN
    DELETE FROM item_persons WHERE item_id = old.id;
    INSERT OR IGNORE INTO item_persons (item_id, name, name_lower, is_actor)
    SELECT new.id,
           MIN(TRIM(json_extract(p.value, '$.Name'))),
           LOWER(TRIM(json_extract(p.value, '$.Name'))),
           MAX(CASE WHEN LOWER(TRIM(COALESCE(json_extract(p.value, '$.Type'), 'Actor')))
                     IN ('actor', 'gueststar', 'guest star') THEN 1 ELSE 0 END)
    FROM json_each(CASE WHEN json_valid(new.people) THEN new.people ELSE '[]' END) p
    WHERE TRIM(COALESCE(json_extract(p.value, '$.Name'), '')) <> ''
    GROUP BY 3;
END`,
		`DROP TRIGGER IF EXISTS item_persons_ad`,
		`CREATE TRIGGER item_persons_ad AFTER DELETE ON items
BEGIN
    DELETE FROM item_persons WHERE item_id = old.id;
END`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// BackfillItemPersons 把已有条目的 people JSON 展开进 item_persons。
// 迁移只建表，不阻塞启动；这里用 keyset 分批，避免一次性把几十万行读进内存。
func (d *DB) BackfillItemPersons(ctx context.Context) (int, error) {
	if v, err := d.GetSetting(ctx, itemPersonsBackfillKey); err == nil && v == "done" {
		return 0, nil
	}

	total := 0
	lastID := ""
	for {
		ids, err := d.itemIDsWithPeopleAfter(ctx, lastID, 400)
		if err != nil {
			return total, err
		}
		if len(ids) == 0 {
			break
		}
		lastID = ids[len(ids)-1]

		args := make([]any, 0, len(ids))
		for _, id := range ids {
			args = append(args, id)
		}
		res, err := d.ExecContext(ctx, `
INSERT OR IGNORE INTO item_persons (item_id, name, name_lower)
SELECT i.id,
       TRIM(json_extract(p.value, '$.Name')),
       LOWER(TRIM(json_extract(p.value, '$.Name')))
FROM items i, json_each(CASE WHEN json_valid(i.people) THEN i.people ELSE '[]' END) p
WHERE i.id IN (`+placeholders(len(ids))+`)
  AND TRIM(COALESCE(json_extract(p.value, '$.Name'), '')) <> ''`, args...)
		if err != nil {
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
	}
	if err := d.SetSetting(ctx, itemPersonsBackfillKey, "done"); err != nil {
		return total, err
	}
	return total, nil
}

func (d *DB) itemIDsWithPeopleAfter(ctx context.Context, after string, limit int) ([]string, error) {
	rows, err := d.QueryContext(ctx, `
SELECT id FROM items
WHERE people <> '' AND id > ?
ORDER BY id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// lowerPersonNames 给查询参数统一小写，和 item_persons.name_lower 对齐。
func lowerPersonNames(names []string) []any {
	out := make([]any, 0, len(names))
	for _, n := range names {
		if v := strings.ToLower(strings.TrimSpace(n)); v != "" {
			out = append(out, v)
		}
	}
	return out
}
