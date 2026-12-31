package store

import (
	"context"
	"lime/internal/pinyin"
)

// BackfillPinyin 给迁移前已入库的条目补拼音排序键。
// 按主键分页扫描，整个过程只过一遍表；已补过的行由 sort_key = ” 过滤掉。
// 返回补全的行数。
func (d *DB) BackfillPinyin(ctx context.Context) (int, error) {
	// 正常库 sort_key 早已补齐，先只读判断避免空 UPDATE 长时间占写锁。
	var pending int
	if err := d.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM items WHERE sort_key = '')`).Scan(&pending); err != nil {
		return 0, err
	}
	if pending == 0 {
		return 0, nil
	}
	// 季/集不需要拼音，排序键直接沿用排序名，一条 SQL 批量处理。
	res, err := d.ExecContext(ctx, `UPDATE items SET sort_key = sort_name
		WHERE sort_key = '' AND type IN ('Season', 'Episode')`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	total := int(n)

	const batch = 5000
	lastID := ""
	for {
		items, err := d.pinyinBatch(ctx, lastID, batch)
		if err != nil {
			return total, err
		}
		if len(items) == 0 {
			break
		}
		lastID = items[len(items)-1].id
		if err := d.applyPinyinBatch(ctx, items); err != nil {
			return total, err
		}
		total += len(items)
	}
	return total, nil
}

type pinyinRow struct{ id, name, sortName string }

// pinyinBatch 按主键取一批还没补排序键的电影/剧集。
func (d *DB) pinyinBatch(ctx context.Context, lastID string, batch int) ([]pinyinRow, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, name, sort_name FROM items
		WHERE id > ? AND sort_key = '' AND type IN ('Movie', 'Series')
		ORDER BY id LIMIT ?`, lastID, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []pinyinRow
	for rows.Next() {
		var r pinyinRow
		if err := rows.Scan(&r.id, &r.name, &r.sortName); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// applyPinyinBatch 把一批条目的拼音排序键写进库。
func (d *DB) applyPinyinBatch(ctx context.Context, items []pinyinRow) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE items SET sort_key = ?, pinyin = ?, pinyin_abbr = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range items {
		full, abbr := pinyin.Key(r.name)
		key := full
		if key == "" {
			key = r.sortName
		}
		if key == "" {
			key = r.id // 名字和排序名都空的脏数据，至少别留空键
		}
		if _, err := stmt.ExecContext(ctx, key, full, abbr, r.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
