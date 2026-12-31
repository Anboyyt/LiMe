package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

type PersonImage struct {
	ID       string
	Name     string
	ImageURL string
	// CreatedAt 是这个人最早一条演员署名的入库时间，供 Emby 客户端
	// （以及 NGi）按时间排序演员。0 表示没有可用时间。
	CreatedAt int64
}

// personsBackfillSetting 标记 items.people 已经展开进 persons 表。
const personsBackfillSetting = "persons_backfill_v1"

// PersonID 用演员名生成稳定的 32 位十六进制 ID，和 Jellyfin 的 ID 形态一致。
// 注意：这是单向哈希，无法从 ID 反推名字，所以 persons 表必须保留 name。
func PersonID(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	sum := sha256.Sum256([]byte("person:" + name))
	return hex.EncodeToString(sum[:16])
}

// UpsertPersonImages 批量记录演员头像地址；同一演员只保留一条。
func (d *DB) UpsertPersonImages(ctx context.Context, people []PersonImage) error {
	return d.upsertPersons(ctx, people, true)
}

// UpsertPersons 记录演职人员，允许没有头像。
func (d *DB) UpsertPersons(ctx context.Context, people []PersonImage) error {
	return d.upsertPersons(ctx, people, false)
}

func (d *DB) upsertPersons(ctx context.Context, people []PersonImage, requireImage bool) error {
	if len(people) == 0 {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for _, p := range people {
		if p.ID == "" || p.Name == "" {
			continue
		}
		if requireImage && p.ImageURL == "" {
			continue
		}
		if err := upsertPerson(ctx, tx, p, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func upsertPerson(ctx context.Context, tx execer, p PersonImage, now int64) error {
	// 空头像不覆盖已有头像：刮削流程可能先写入图片地址，再补全无头像的演员。
	_, err := tx.ExecContext(ctx, `
INSERT INTO persons (id, name, image_url, updated_at) VALUES (?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE persons.name END,
  image_url = CASE WHEN excluded.image_url <> '' THEN excluded.image_url ELSE persons.image_url END,
  updated_at = excluded.updated_at`,
		p.ID, p.Name, p.ImageURL, now,
	)
	return err
}

func (d *DB) PersonImageByID(ctx context.Context, id string) (*PersonImage, error) {
	return scanPersonImage(d.QueryRowContext(ctx,
		`SELECT id, name, image_url FROM persons WHERE id = ?`, id))
}

// PersonImageURLsByIDs 批量取演员头像地址（只返回有头像的），
// 供详情/列表接口给 People 补 ImageTag，避免逐条查询。
func (d *DB) PersonImageURLsByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	const chunk = 400
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		rows, err := d.QueryContext(ctx,
			`SELECT id, image_url FROM persons WHERE id IN (`+placeholders(len(part))+`) AND image_url <> ''`,
			toAnyArgs(part)...,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, url string
			if err := rows.Scan(&id, &url); err != nil {
				return nil, err
			}
			out[id] = url
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *DB) PersonImageByName(ctx context.Context, name string) (*PersonImage, error) {
	return scanPersonImage(d.QueryRowContext(ctx,
		`SELECT id, name, image_url FROM persons WHERE name = ? COLLATE NOCASE LIMIT 1`, name))
}

// SetPersonImage 更新演员头像地址（mdc_ng 等刮削器写回本地头像时用）。
func (d *DB) SetPersonImage(ctx context.Context, id, imageURL string) error {
	_, err := d.ExecContext(ctx, `UPDATE persons SET image_url = ?, updated_at = ? WHERE id = ?`,
		imageURL, time.Now().Unix(), id)
	return err
}

// PersonNamesByIDs 把客户端传来的演员 ID 批量还原成名字。
func (d *DB) PersonNamesByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	const chunk = 400
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		rows, err := d.QueryContext(ctx,
			`SELECT id, name FROM persons WHERE id IN (`+placeholders(len(part))+`)`,
			toAnyArgs(part)...,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return nil, err
			}
			out[id] = name
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListPersons 返回全部演员列表，供 /Persons 使用。
func (d *DB) ListPersons(ctx context.Context, search string, start, limit int) ([]PersonImage, int, error) {
	return d.ListPersonsInLibraries(ctx, search, start, limit, nil, true)
}

// PersonNamesMatching 按搜索兜底的匹配强度找演员名。
// mode: exact（完全相等）/ prefix（开头）/ contains（包含）。
// actorOnly 时只返回有演员署名的名字；limit<=0 时默认 10。
func (d *DB) PersonNamesMatching(ctx context.Context, search, mode string, actorOnly bool, limit int) ([]string, error) {
	s := strings.TrimSpace(search)
	if s == "" {
		return []string{}, nil
	}
	where := []string{"p.name <> ''"}
	args := []any{}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "prefix":
		where = append(where, `p.name LIKE ? ESCAPE '\'`)
		args = append(args, likePrefix(s))
	case "contains":
		where = append(where, `p.name LIKE ? ESCAPE '\'`)
		args = append(args, likeContains(s))
	default: // exact 以及未知值都按精确处理，避免退化成模糊匹配
		where = append(where, "p.name = ? COLLATE NOCASE")
		args = append(args, s)
	}
	if actorOnly {
		where = append(where, `EXISTS (
			SELECT 1 FROM item_persons ip
			WHERE ip.name_lower = LOWER(p.name) AND ip.is_actor = 1)`)
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := d.QueryContext(ctx, `SELECT p.name FROM persons p WHERE `+strings.Join(where, " AND ")+
		` ORDER BY p.name COLLATE NOCASE LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, limit)
	seen := make(map[string]bool, limit)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, rows.Err()
}

// ListPersonsInLibraries 只返回出现在指定媒体库里的演员。
// all=true 或 libraryIDs 为空时退回全部演员。第三方工具（mdc_ng）
// 用管理员 Key + userId 查演员时，靠它把范围缩到该用户可见的库。
func (d *DB) ListPersonsInLibraries(ctx context.Context, search string, start, limit int, libraryIDs []string, all bool) ([]PersonImage, int, error) {
	// 只列有演员署名的条目。导演、编剧、片商也在 people 里，
	// 但不应该出现在演员列表（NGi 会逐个去补头像并报“演员已不在媒体库”）。
	where := `p.name <> '' AND EXISTS (
		SELECT 1 FROM item_persons ip
		WHERE ip.name_lower = LOWER(p.name) AND ip.is_actor = 1)`
	args := []any{}
	s := strings.TrimSpace(search)
	if s != "" {
		where += ` AND p.name LIKE ? ESCAPE '\'`
		args = append(args, likeContains(s))
	}
	if !all && len(libraryIDs) > 0 {
		place := make([]string, 0, len(libraryIDs))
		for _, id := range libraryIDs {
			place = append(place, "?")
			args = append(args, id)
		}
		where += ` AND EXISTS (
			SELECT 1 FROM item_persons ip
			JOIN items i ON i.id = ip.item_id
			WHERE ip.name_lower = LOWER(p.name) AND i.library_id IN (` + strings.Join(place, ",") + `))`
	}

	var total int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM persons p WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	order := `p.name COLLATE NOCASE`
	orderArgs := []any{}
	if s != "" {
		// 演员搜索先按匹配度：完全相等 > 开头 > 包含，再按名字。
		order = `CASE WHEN p.name COLLATE NOCASE = ? THEN 0
			WHEN p.name LIKE ? ESCAPE '\' THEN 1 ELSE 2 END, ` + order
		orderArgs = append(orderArgs, s, likePrefix(s))
	}
	sqlText := `SELECT p.id, p.name, p.image_url,
		COALESCE((SELECT MIN(i.created_at) FROM item_persons ip
			JOIN items i ON i.id = ip.item_id
			WHERE ip.name_lower = LOWER(p.name) AND ip.is_actor = 1), 0)
		FROM persons p WHERE ` + where + ` ORDER BY ` + order
	pageArgs := append(append([]any{}, args...), orderArgs...)
	if limit > 0 {
		sqlText += ` LIMIT ? OFFSET ?`
		pageArgs = append(pageArgs, limit, max0(start))
	} else if start > 0 {
		sqlText += ` LIMIT -1 OFFSET ?`
		pageArgs = append(pageArgs, start)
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

// BackfillPersonsFromItems 首次升级时把全部 items.people 展开进 persons 表。
// 之后由扫描/刮削增量维护，不再重复全量跑。
func (d *DB) BackfillPersonsFromItems(ctx context.Context) (int, error) {
	if v, err := d.GetSetting(ctx, personsBackfillSetting); err != nil {
		return 0, err
	} else if v == "done" {
		return 0, nil
	}

	n, err := d.indexPersons(ctx, "", nil)
	if err != nil {
		return n, err
	}
	if err := d.SetSetting(ctx, personsBackfillSetting, "done"); err != nil {
		return n, err
	}
	return n, nil
}

// IndexPersonsFromLibrary 把某个库里所有条目的演员表同步进 persons。
// 本地 NFO 的演员只存在于 items.people，扫描完成后必须展开一次才能按 ID 筛选。
func (d *DB) IndexPersonsFromLibrary(ctx context.Context, libraryID string) (int, error) {
	if libraryID == "" {
		return 0, nil
	}
	return d.indexPersons(ctx, "items.library_id = ?", []any{libraryID})
}

// IndexPersonsFromItems 增量刷新指定条目的演员。
func (d *DB) IndexPersonsFromItems(ctx context.Context, itemIDs []string) (int, error) {
	if len(itemIDs) == 0 {
		return 0, nil
	}
	seen := make(map[string]PersonImage, 256)
	const chunk = 400
	for start := 0; start < len(itemIDs); start += chunk {
		end := start + chunk
		if end > len(itemIDs) {
			end = len(itemIDs)
		}
		part := itemIDs[start:end]
		// 单集 NFO 里通常没有演员，演员挂在剧级。改动一集时把所属剧集
		// 一起展开，新增剧集的演员才不会漏索引。
		marks := placeholders(len(part))
		where := "items.id IN (" + marks + ") OR items.id IN (" +
			"SELECT series_id FROM items WHERE id IN (" + marks + ") AND series_id <> '')"
		args := append(toAnyArgs(part), toAnyArgs(part)...)
		if err := d.collectPersons(ctx, where, args, seen); err != nil {
			return 0, err
		}
	}
	return d.writePersons(ctx, seen)
}

func (d *DB) indexPersons(ctx context.Context, where string, args []any) (int, error) {
	seen := make(map[string]PersonImage, 256)
	if err := d.collectPersons(ctx, where, args, seen); err != nil {
		return 0, err
	}
	return d.writePersons(ctx, seen)
}

func (d *DB) collectPersons(ctx context.Context, where string, args []any, seen map[string]PersonImage) error {
	sqlText := `
SELECT DISTINCT TRIM(json_extract(p.value, '$.Name'))
FROM items, json_each(CASE WHEN json_valid(items.people) THEN items.people ELSE '[]' END) p
WHERE json_type(p.value) = 'object'
  AND TRIM(COALESCE(json_extract(p.value, '$.Name'), '')) <> ''`
	if where != "" {
		sqlText += " AND " + where
	}

	rows, err := d.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		id := PersonID(name)
		if _, ok := seen[id]; !ok {
			seen[id] = PersonImage{ID: id, Name: name}
		}
	}
	return rows.Err()
}

func (d *DB) writePersons(ctx context.Context, seen map[string]PersonImage) (int, error) {
	if len(seen) == 0 {
		return 0, nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	batch := make([]PersonImage, 0, 500)
	now := time.Now().Unix()
	for _, p := range seen {
		batch = append(batch, p)
		if len(batch) >= 500 {
			if err := flushPersons(ctx, tx, batch, now); err != nil {
				return 0, err
			}
			batch = batch[:0]
		}
	}
	if len(batch) > 0 {
		if err := flushPersons(ctx, tx, batch, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(seen), nil
}

func flushPersons(ctx context.Context, tx *sql.Tx, people []PersonImage, now int64) error {
	for _, p := range people {
		if err := upsertPerson(ctx, tx, p, now); err != nil {
			return err
		}
	}
	return nil
}

func likeContains(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func likePrefix(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s) + "%"
}

func scanPersonImage(row interface {
	Scan(dest ...any) error
}) (*PersonImage, error) {
	var p PersonImage
	if err := row.Scan(&p.ID, &p.Name, &p.ImageURL); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}
