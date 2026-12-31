package store

import (
	"context"
	"strings"
)

// EnsureLibraryPersonsIndex 创建维护 library_persons 的触发器。
// 表本身由迁移 0053 建好并回填；这里只负责增量同步：
//   - item_persons 增删改时，按 item 所在库补/删映射；
//   - items 换库时，把该条目的演员映射从旧库搬到新库。
//
// 触发器每次启动都重建，方便后续版本更新定义。
func (d *DB) EnsureLibraryPersonsIndex(ctx context.Context) error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS library_persons_ip_ai`,
		`CREATE TRIGGER library_persons_ip_ai AFTER INSERT ON item_persons
WHEN new.is_actor = 1
BEGIN
    INSERT INTO library_persons (library_id, name_lower, name, created_at)
    SELECT i.library_id, new.name_lower, new.name, i.created_at
    FROM items i
    WHERE i.id = new.item_id
    ON CONFLICT(library_id, name_lower) DO UPDATE SET
        name = excluded.name,
        created_at = MIN(library_persons.created_at, excluded.created_at);
END`,
		`DROP TRIGGER IF EXISTS library_persons_ip_au`,
		`CREATE TRIGGER library_persons_ip_au AFTER UPDATE OF name, name_lower, is_actor ON item_persons
BEGIN
    DELETE FROM library_persons
    WHERE name_lower = old.name_lower
      AND NOT EXISTS (
        SELECT 1 FROM item_persons ip
        JOIN items i ON i.id = ip.item_id
        WHERE ip.name_lower = old.name_lower
          AND ip.is_actor = 1
          AND i.library_id = library_persons.library_id
      );
    INSERT INTO library_persons (library_id, name_lower, name, created_at)
    SELECT i.library_id, new.name_lower, new.name, i.created_at
    FROM items i
    WHERE i.id = new.item_id AND new.is_actor = 1
    ON CONFLICT(library_id, name_lower) DO UPDATE SET
        name = excluded.name,
        created_at = MIN(library_persons.created_at, excluded.created_at);
END`,
		`DROP TRIGGER IF EXISTS library_persons_ip_ad`,
		`CREATE TRIGGER library_persons_ip_ad AFTER DELETE ON item_persons
WHEN old.is_actor = 1
BEGIN
    DELETE FROM library_persons
    WHERE name_lower = old.name_lower
      AND NOT EXISTS (
        SELECT 1 FROM item_persons ip
        JOIN items i ON i.id = ip.item_id
        WHERE ip.name_lower = old.name_lower
          AND ip.is_actor = 1
          AND i.library_id = library_persons.library_id
      );
END`,
		`DROP TRIGGER IF EXISTS library_persons_items_lib_au`,
		`CREATE TRIGGER library_persons_items_lib_au AFTER UPDATE OF library_id ON items
WHEN old.library_id IS NOT new.library_id
BEGIN
    DELETE FROM library_persons
    WHERE library_id = old.library_id
      AND name_lower IN (
        SELECT name_lower FROM item_persons
        WHERE item_id = new.id AND is_actor = 1
      )
      AND NOT EXISTS (
        SELECT 1 FROM item_persons ip
        JOIN items i ON i.id = ip.item_id
        WHERE ip.name_lower = library_persons.name_lower
          AND ip.is_actor = 1
          AND i.library_id = old.library_id
      );
    INSERT INTO library_persons (library_id, name_lower, name, created_at)
    SELECT new.library_id, ip.name_lower, ip.name, new.created_at
    FROM item_persons ip
    WHERE ip.item_id = new.id AND ip.is_actor = 1
    ON CONFLICT(library_id, name_lower) DO UPDATE SET
        name = excluded.name,
        created_at = MIN(library_persons.created_at, excluded.created_at);
END`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// ListLibraryPersons 返回单个媒体库的演员，供 /Persons?ParentId= 使用。
// 走 library_persons 的 (library_id, name) 索引，不再对全站 persons 做相关子查询。
func (d *DB) ListLibraryPersons(ctx context.Context, libraryID, search string, start, limit int) ([]PersonImage, int, error) {
	if libraryID == "" {
		return nil, 0, nil
	}
	where := "lp.library_id = ?"
	args := []any{libraryID}
	s := strings.TrimSpace(search)
	if s != "" {
		where += ` AND lp.name LIKE ? ESCAPE '\'`
		args = append(args, likeContains(s))
	}

	var total int
	if err := d.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM library_persons lp
JOIN persons p ON p.name = lp.name COLLATE NOCASE
WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	order := "lp.name COLLATE NOCASE"
	orderArgs := []any{}
	if s != "" {
		order = `CASE WHEN lp.name COLLATE NOCASE = ? THEN 0
			WHEN lp.name LIKE ? ESCAPE '\' THEN 1 ELSE 2 END, ` + order
		orderArgs = append(orderArgs, s, likePrefix(s))
	}
	sqlText := `
SELECT p.id, p.name, p.image_url, lp.created_at
FROM library_persons lp
JOIN persons p ON p.name = lp.name COLLATE NOCASE
WHERE ` + where + `
ORDER BY ` + order
	pageArgs := append(append([]any(nil), args...), orderArgs...)
	if limit > 0 {
		sqlText += " LIMIT ? OFFSET ?"
		pageArgs = append(pageArgs, limit, max0(start))
	} else if start > 0 {
		sqlText += " LIMIT -1 OFFSET ?"
		pageArgs = append(pageArgs, max0(start))
	}

	rows, err := d.QueryContext(ctx, sqlText, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]PersonImage, 0, 32)
	for rows.Next() {
		var p PersonImage
		if err := rows.Scan(&p.ID, &p.Name, &p.ImageURL, &p.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, p)
	}
	return out, total, rows.Err()
}
