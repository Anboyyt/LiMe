package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"lime/internal/pinyin"
)

// 合集（BoxSet）的数据层。
//
// 合集不写进 items 表：items 的 library_id 绑定单一媒体库，而合集天然跨库；
// 这里用 collections（合集元数据）+ item_collections（成员映射）两张表，
// API 层再按需把合集合成为 Jellyfin 的 BoxSet 条目。
const (
	CollectionSourceTMDB   = "tmdb"
	CollectionSourceManual = "manual"
	// MinCollectionMembers 是合集对外展示的最少成员数：只有 1 部影片的
	// 合集没有意义，列表和详情都自动隐藏。
	MinCollectionMembers = 2
	// CollectionDetailsVersion 是合集详情/图片的当前结构版本。版本低于它的
	// 合集会被回填任务重新拉一次详情（例如 v2 起海报/背景图改为中文优先）。
	CollectionDetailsVersion = 1
)

type Collection struct {
	ID           string
	TmdbID       string
	Name         string
	SortName     string
	SortKey      string
	Overview     string
	PosterPath   string
	BackdropPath string
	// PosterLocked / BackdropLocked 表示该图是客户端上传的自定义封面，
	// TMDB 回填/重刮不覆盖；删除自定义图时解锁。
	PosterLocked    bool
	BackdropLocked  bool
	Source          string
	Hidden          bool
	MetadataChecked bool
	// DetailsVersion 是详情结构版本，低于 CollectionDetailsVersion 时回填会重拉。
	DetailsVersion int
	// NameLocked 为 true 表示管理员在面板改过名称，TMDB 回填/重刮不再覆盖。
	NameLocked bool
	CreatedAt  time.Time
	UpdatedAt  time.Time

	// MemberCount / PlayedCount 只在列表查询里按当前用户可见成员填充，不落库。
	MemberCount int
	PlayedCount int
}

const collectionColumns = `id, tmdb_id, name, sort_name, sort_key, overview, poster_path, backdrop_path,
  source, hidden, metadata_checked, name_locked, poster_locked, backdrop_locked, created_at, updated_at, details_version`

// collectionColumnsC 是带 c. 前缀的列清单，用于和 item_collections/items 联表时避免 id 歧义。
const collectionColumnsC = `c.id, c.tmdb_id, c.name, c.sort_name, c.sort_key, c.overview, c.poster_path, c.backdrop_path,
  c.source, c.hidden, c.metadata_checked, c.name_locked, c.poster_locked, c.backdrop_locked, c.created_at, c.updated_at, c.details_version`

// collectionScanState 收集合集行里的布尔/时间列，避免扫描辅助的参数越拉越长。
type collectionScanState struct {
	hidden, checked, nameLocked, posterLocked, backdropLocked int
	createdAt, updated, detailsVersion                        int64
}

// collectionScanDest 返回按 collectionColumns 顺序的 Scan 目标；extra 追加在末尾。
func collectionScanDest(c *Collection, st *collectionScanState, extra ...any) []any {
	dest := []any{&c.ID, &c.TmdbID, &c.Name, &c.SortName, &c.SortKey, &c.Overview,
		&c.PosterPath, &c.BackdropPath, &c.Source,
		&st.hidden, &st.checked, &st.nameLocked, &st.posterLocked, &st.backdropLocked,
		&st.createdAt, &st.updated, &st.detailsVersion}
	return append(dest, extra...)
}

func finishCollectionScan(c *Collection, st collectionScanState) {
	c.Hidden = st.hidden != 0
	c.MetadataChecked = st.checked != 0
	c.DetailsVersion = int(st.detailsVersion)
	c.NameLocked = st.nameLocked != 0
	c.PosterLocked = st.posterLocked != 0
	c.BackdropLocked = st.backdropLocked != 0
	c.CreatedAt = time.Unix(st.createdAt, 0)
	c.UpdatedAt = time.Unix(st.updated, 0)
}

func scanCollection(row interface {
	Scan(dest ...any) error
}) (*Collection, error) {
	var (
		c  Collection
		st collectionScanState
	)
	if err := row.Scan(collectionScanDest(&c, &st)...); err != nil {
		return nil, err
	}
	finishCollectionScan(&c, st)
	return &c, nil
}

// CollectionIDForTMDB 按 TMDB 合集 ID 生成稳定的条目 ID（32 位 hex，与 items 同构）。
func CollectionIDForTMDB(tmdbID string) string {
	sum := sha256.Sum256([]byte("collection\x00tmdb\x00" + tmdbID))
	return hex.EncodeToString(sum[:16])
}

// NewManualCollectionID 生成手动合集 ID。
func NewManualCollectionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("collection\x00manual\x00%d", time.Now().UnixNano())))
	return hex.EncodeToString(sum[:16])
}

func collectionSortKey(name string) string {
	full, _ := pinyin.Key(name)
	return full
}

// GetCollection 按 ID 取合集；不存在返回 ErrNotFound。
func (d *DB) GetCollection(ctx context.Context, id string) (*Collection, error) {
	c, err := scanCollection(d.QueryRowContext(ctx, `SELECT `+collectionColumns+` FROM collections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// UpsertTMDBCollection 按 TMDB 合集 ID 写入/更新自动合集。
// name / poster / backdrop 为空时保留旧值，避免备用语言或个别影片的空字段
// 覆盖已写入的中文名和已下载的图片；管理员改过名称（name_locked）时也不覆盖名称。
func (d *DB) UpsertTMDBCollection(ctx context.Context, tmdbID, name, poster, backdrop string) (*Collection, error) {
	tmdbID = strings.TrimSpace(tmdbID)
	if tmdbID == "" {
		return nil, errors.New("empty tmdb collection id")
	}
	id := CollectionIDForTMDB(tmdbID)
	now := time.Now().Unix()
	name = strings.TrimSpace(name)

	cur, err := d.GetCollection(ctx, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if cur == nil {
		insertName := name
		if insertName == "" {
			insertName = "TMDB 合集 " + tmdbID
		}
		_, err = d.ExecContext(ctx, `
INSERT INTO collections (id, tmdb_id, name, sort_name, sort_key, overview, poster_path, backdrop_path,
  source, hidden, metadata_checked, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  name = CASE WHEN excluded.name <> '' AND collections.name_locked = 0 THEN excluded.name ELSE collections.name END,
  sort_name = CASE WHEN excluded.name <> '' AND collections.name_locked = 0 THEN excluded.name ELSE collections.sort_name END,
  sort_key = CASE WHEN excluded.name <> '' AND collections.name_locked = 0 THEN excluded.sort_key ELSE collections.sort_key END,
  poster_path = CASE WHEN excluded.poster_path <> '' AND collections.poster_locked = 0 THEN excluded.poster_path ELSE collections.poster_path END,
  backdrop_path = CASE WHEN excluded.backdrop_path <> '' AND collections.backdrop_locked = 0 THEN excluded.backdrop_path ELSE collections.backdrop_path END,
  updated_at = excluded.updated_at`,
			id, tmdbID, insertName, insertName, collectionSortKey(insertName), "", poster, backdrop,
			CollectionSourceTMDB, 0, 0, now, now)
		if err != nil {
			return nil, err
		}
		return d.GetCollection(ctx, id)
	}

	newName := cur.Name
	if name != "" && !cur.NameLocked {
		newName = name
	}
	newPoster := cur.PosterPath
	if strings.TrimSpace(poster) != "" && !cur.PosterLocked {
		newPoster = poster
	}
	newBackdrop := cur.BackdropPath
	if strings.TrimSpace(backdrop) != "" && !cur.BackdropLocked {
		newBackdrop = backdrop
	}
	if newName == cur.Name && newPoster == cur.PosterPath && newBackdrop == cur.BackdropPath {
		return cur, nil
	}
	newSortKey := cur.SortKey
	if newName != cur.Name {
		newSortKey = collectionSortKey(newName)
	}
	_, err = d.ExecContext(ctx, `UPDATE collections SET name = ?, sort_name = ?, sort_key = ?, poster_path = ?, backdrop_path = ?, updated_at = ? WHERE id = ?`,
		newName, newName, newSortKey, newPoster, newBackdrop, now, id)
	if err != nil {
		return nil, err
	}
	return d.GetCollection(ctx, id)
}

// UpdateCollectionDetails 写入合集详情文字（名称、简介）并标记已拉取当前版本。
// 传入空字符串表示保留旧值（先落文字、图片下载失败也不影响名称/简介保存）；
// 名称被管理员锁定（name_locked）时保留管理员的名称。
func (d *DB) UpdateCollectionDetails(ctx context.Context, id, name, overview, poster, backdrop string) error {
	now := time.Now().Unix()
	cur, err := d.GetCollection(ctx, id)
	if err != nil {
		return err
	}
	newName := cur.Name
	if strings.TrimSpace(name) != "" && !cur.NameLocked {
		newName = strings.TrimSpace(name)
	}
	newPoster := cur.PosterPath
	if strings.TrimSpace(poster) != "" && !cur.PosterLocked {
		newPoster = poster
	}
	newBackdrop := cur.BackdropPath
	if strings.TrimSpace(backdrop) != "" && !cur.BackdropLocked {
		newBackdrop = backdrop
	}
	newOverview := cur.Overview
	if strings.TrimSpace(overview) != "" {
		newOverview = overview
	}
	newSortKey := cur.SortKey
	if newName != cur.Name {
		newSortKey = collectionSortKey(newName)
	}
	_, err = d.ExecContext(ctx, `UPDATE collections SET name = ?, sort_name = ?, sort_key = ?, overview = ?, poster_path = ?, backdrop_path = ?, metadata_checked = 1, details_version = ?, updated_at = ? WHERE id = ?`,
		newName, newName, newSortKey, newOverview, newPoster, newBackdrop, CollectionDetailsVersion, now, id)
	return err
}

// UpdateCollectionArtwork 只更新合集海报/背景图路径（尊重自定义图锁定），
// 不改变同步状态。详情刷新时先保存文字元数据，再单独补图，图片失败不拖住文字。
func (d *DB) UpdateCollectionArtwork(ctx context.Context, id, poster, backdrop string) error {
	cur, err := d.GetCollection(ctx, id)
	if err != nil {
		return err
	}
	newPoster := cur.PosterPath
	if strings.TrimSpace(poster) != "" && !cur.PosterLocked {
		newPoster = poster
	}
	newBackdrop := cur.BackdropPath
	if strings.TrimSpace(backdrop) != "" && !cur.BackdropLocked {
		newBackdrop = backdrop
	}
	if newPoster == cur.PosterPath && newBackdrop == cur.BackdropPath {
		return nil
	}
	_, err = d.ExecContext(ctx, `UPDATE collections SET poster_path = ?, backdrop_path = ?, updated_at = ? WHERE id = ?`,
		newPoster, newBackdrop, time.Now().Unix(), id)
	return err
}

// SetCollectionImage 写入合集自定义封面路径：primary → poster_path，backdrop → backdrop_path。
// rel 非空时加锁，TMDB 回填/重刮不再覆盖该图；rel 为空时清空并解锁，回退到 TMDB/成员图兜底。
func (d *DB) SetCollectionImage(ctx context.Context, id, imageType, rel string) error {
	var col, lockCol string
	switch strings.ToLower(imageType) {
	case "primary":
		col, lockCol = "poster_path", "poster_locked"
	case "backdrop":
		col, lockCol = "backdrop_path", "backdrop_locked"
	default:
		return ErrNotFound
	}
	locked := 0
	if rel != "" {
		locked = 1
	}
	res, err := d.ExecContext(ctx, `UPDATE collections SET `+col+` = ?, `+lockCol+` = ?, updated_at = ? WHERE id = ?`,
		rel, locked, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkCollectionDetailsChecked 把合集标记为详情已处理（如 TMDB 已删除该合集的 404），
// 避免每次回填都重复请求同一个不存在的合集。
func (d *DB) MarkCollectionDetailsChecked(ctx context.Context, id string) error {
	_, err := d.ExecContext(ctx, `UPDATE collections SET metadata_checked = 1, details_version = ?, updated_at = ? WHERE id = ?`,
		CollectionDetailsVersion, time.Now().Unix(), id)
	return err
}

// LinkItemCollection 建立成员映射；已存在时保留原 source（手动加进自动合集不降级）。
func (d *DB) LinkItemCollection(ctx context.Context, itemID, collectionID, source string) error {
	if source == "" {
		source = CollectionSourceTMDB
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO item_collections (item_id, collection_id, source, added_at) VALUES (?,?,?,?)
ON CONFLICT(item_id, collection_id) DO NOTHING`, itemID, collectionID, source, time.Now().Unix())
	return err
}

// UnlinkItemTMDBCollections 删掉某条目所有自动合集映射（影片不再属于该系列时用），
// 手动加入的映射保留。
func (d *DB) UnlinkItemTMDBCollections(ctx context.Context, itemID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM item_collections WHERE item_id = ? AND source = ?`, itemID, CollectionSourceTMDB)
	return err
}

// SetItemTMDBCollection 在一个事务里写入某部电影的 TMDB 合集归属：
// tmdbID 非空时确保合集存在（不覆盖管理员锁定的名称）、替换旧的自动映射并建立新映射；
// tmdbID 为空表示独立影片，只清掉自动映射（手动映射保留）。最后标记已回填。
// 拆成多步单独执行时中途失败会丢归属，所以统一放进一个事务。
func (d *DB) SetItemTMDBCollection(ctx context.Context, itemID, tmdbID, name string) error {
	tmdbID = strings.TrimSpace(tmdbID)
	name = strings.TrimSpace(name)
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()

	if tmdbID != "" {
		id := CollectionIDForTMDB(tmdbID)
		insertName := name
		if insertName == "" {
			insertName = "TMDB 合集 " + tmdbID
		}
		insertKey := collectionSortKey(insertName)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO collections (id, tmdb_id, name, sort_name, sort_key, overview, poster_path, backdrop_path,
  source, hidden, metadata_checked, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO NOTHING`,
			id, tmdbID, insertName, insertName, insertKey, "", "", "",
			CollectionSourceTMDB, 0, 0, now, now); err != nil {
			return err
		}
		if name != "" {
			key := collectionSortKey(name)
			if _, err := tx.ExecContext(ctx, `UPDATE collections SET name = ?, sort_name = ?, sort_key = ?, updated_at = ?
WHERE id = ? AND name_locked = 0 AND (name <> ? OR sort_name <> ? OR sort_key <> ?)`,
				name, name, key, now, id, name, name, key); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_collections WHERE item_id = ? AND source = ?`, itemID, CollectionSourceTMDB); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO item_collections (item_id, collection_id, source, added_at) VALUES (?,?,?,?)
ON CONFLICT(item_id, collection_id) DO NOTHING`, itemID, id, CollectionSourceTMDB, now); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `DELETE FROM item_collections WHERE item_id = ? AND source = ?`, itemID, CollectionSourceTMDB); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO item_collection_checks (item_id, checked_at) VALUES (?, ?)
ON CONFLICT(item_id) DO UPDATE SET checked_at = excluded.checked_at`, itemID, now); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteEmptyTMDBCollections 删掉已经没有任何成员的自动合集（电影重新识别成
// 独立影片或删除后留下），避免孤儿合集一直占着统计数字。
func (d *DB) DeleteEmptyTMDBCollections(ctx context.Context) (int64, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM collections WHERE source = ?
  AND NOT EXISTS (SELECT 1 FROM item_collections ic WHERE ic.collection_id = collections.id)`,
		CollectionSourceTMDB)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MarkItemCollectionChecked 记录某部电影已回填过合集归属。
func (d *DB) MarkItemCollectionChecked(ctx context.Context, itemID string) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO item_collection_checks (item_id, checked_at) VALUES (?, ?)
ON CONFLICT(item_id) DO UPDATE SET checked_at = excluded.checked_at`, itemID, time.Now().Unix())
	return err
}

// ClearItemCollectionCheck 清掉回填标记（重新识别 TMDB ID / 重置刮削后重查）。
func (d *DB) ClearItemCollectionCheck(ctx context.Context, itemID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM item_collection_checks WHERE item_id = ?`, itemID)
	return err
}

// MovieCollectionCandidate 是待回填合集归属的电影。
type MovieCollectionCandidate struct {
	ID     string
	TmdbID string
}

// MoviesMissingCollectionCheck 按 id 游标分页返回还没查过合集归属的电影。
func (d *DB) MoviesMissingCollectionCheck(ctx context.Context, afterID string, limit int) ([]MovieCollectionCandidate, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := d.QueryContext(ctx, `
SELECT i.id, i.tmdb_id FROM items i
LEFT JOIN item_collection_checks c ON c.item_id = i.id
WHERE i.type = 'Movie' AND i.tmdb_id <> '' AND c.item_id IS NULL AND i.id > ?
ORDER BY i.id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MovieCollectionCandidate, 0, limit)
	for rows.Next() {
		var it MovieCollectionCandidate
		if err := rows.Scan(&it.ID, &it.TmdbID); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountMoviesMissingCollectionCheck 返回待回填合集归属的电影数。
func (d *DB) CountMoviesMissingCollectionCheck(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM items i
LEFT JOIN item_collection_checks c ON c.item_id = i.id
WHERE i.type = 'Movie' AND i.tmdb_id <> '' AND c.item_id IS NULL`).Scan(&n)
	return n, err
}

// CollectionsNeedingDetails 按 (created_at, id) 游标分页返回还没拉过合集
// 详情/图片的自动合集。拉取失败的合集不推进游标以外的状态，下次运行会重试。
func (d *DB) CollectionsNeedingDetails(ctx context.Context, afterCreated int64, afterID string, limit int) ([]*Collection, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.QueryContext(ctx, `SELECT `+collectionColumns+` FROM collections
WHERE source = ? AND tmdb_id <> '' AND (metadata_checked = 0 OR details_version < ?)
  AND (created_at > ? OR (created_at = ? AND id > ?))
ORDER BY created_at, id LIMIT ?`, CollectionSourceTMDB, CollectionDetailsVersion, afterCreated, afterCreated, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Collection, 0, limit)
	for rows.Next() {
		c, err := scanCollection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CountCollectionsNeedingDetails 返回待拉取详情/图片的自动合集数（含低版本待重刷）。
func (d *DB) CountCollectionsNeedingDetails(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM collections WHERE source = ? AND tmdb_id <> '' AND (metadata_checked = 0 OR details_version < ?)`,
		CollectionSourceTMDB, CollectionDetailsVersion).Scan(&n)
	return n, err
}

// CollectionsForItems 批量查条目所属的合集（含隐藏的，调用方决定是否过滤）。
func (d *DB) CollectionsForItems(ctx context.Context, itemIDs []string) (map[string][]*Collection, error) {
	out := make(map[string][]*Collection)
	if len(itemIDs) == 0 {
		return out, nil
	}
	ids := make([]any, 0, len(itemIDs)+1)
	for _, id := range itemIDs {
		ids = append(ids, id)
	}
	rows, err := d.QueryContext(ctx, `
SELECT ic.item_id, `+collectionColumnsC+`
FROM item_collections ic JOIN collections c ON c.id = ic.collection_id
WHERE ic.item_id IN (`+placeholders(len(itemIDs))+`)
ORDER BY c.sort_name, c.name`, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var itemID string
		var (
			c  Collection
			st collectionScanState
		)
		dest := append([]any{&itemID}, collectionScanDest(&c, &st)...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		finishCollectionScan(&c, st)
		out[itemID] = append(out[itemID], &c)
	}
	return out, rows.Err()
}

// CollectionItemLinks 返回合集成员关系：item_id -> 合集 ID 列表。
// 只查传入的合集（通常是当前用户可见合集），供电影库列表把成员影片折叠成
// 合集条目。按入参顺序分批查询，同一影片属于多个合集时列表大致按入参顺序排列。
func (d *DB) CollectionItemLinks(ctx context.Context, collectionIDs []string) (map[string][]string, error) {
	out := make(map[string][]string)
	if len(collectionIDs) == 0 {
		return out, nil
	}
	const chunk = 400
	for start := 0; start < len(collectionIDs); start += chunk {
		end := start + chunk
		if end > len(collectionIDs) {
			end = len(collectionIDs)
		}
		part := collectionIDs[start:end]
		err := func() error {
			rows, err := d.QueryContext(ctx, `SELECT item_id, collection_id FROM item_collections
WHERE collection_id IN (`+placeholders(len(part))+`) ORDER BY collection_id, item_id`, toAnyArgs(part)...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var itemID, colID string
				if err := rows.Scan(&itemID, &colID); err != nil {
					return err
				}
				out[itemID] = append(out[itemID], colID)
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CollectionFilter 是合集列表查询条件。
type CollectionFilter struct {
	// LibraryIDs 限定「可见成员」所在媒体库；空表示不限库（管理员/未配权限）。
	LibraryIDs []string
	// MaxRating > 0 时只统计未分级或分级不高于该值的成员。
	MaxRating int
	UserID    string
	// MinMembers 是最少可见成员数：0 用默认 MinCollectionMembers（客户端可见口径），
	// 负数表示不限制（管理端要看到空合集/单成员合集）。
	MinMembers    int
	IncludeAuto   bool
	IncludeManual bool
	IncludeHidden bool
	// FavoriteOnly 只返回当前用户在 collection_favorites 里收藏的合集。
	FavoriteOnly bool
	// PlayedOnly / UnplayedOnly 按成员观看状态过滤合集：全部成员看完算已看。
	PlayedOnly   bool
	UnplayedOnly bool
	// IDs 只返回指定 ID 的合集（电影库折叠翻页时按当前页批量取详情与计数）。
	IDs        []string
	Search     string
	SortBy     string
	Descending bool
	StartIndex int
	Limit      int
}

// collectionQuery 是合集列表/ID 查询共用的条件与排序。
type collectionQuery struct {
	whereSQL  string // 仅 c 级过滤（Favorites/Search/来源/隐藏）
	whereArgs []any
	// genWhereSQL / genArgs 额外把成员级过滤（库权限/分级）放在 WHERE 里，
	// 供仍走 JOIN + GROUP BY 的已看/未看过滤路径使用。
	genWhereSQL string
	genArgs     []any
	memberSQL   string // 成员级过滤（含 ic.collection_id = c.id）
	memberArgs  []any
	memberJoin  bool // 成员过滤需要回 items 表
	minMembers  int
	order       string
}

// memberCountExpr 返回「可见成员数」相关子查询。
func (q *collectionQuery) memberCountExpr() string {
	from := `FROM item_collections ic`
	if q.memberJoin {
		from += ` JOIN items i ON i.id = ic.item_id`
	}
	return `(SELECT COUNT(*) ` + from + ` WHERE ` + q.memberSQL + `)`
}

// playedCountExpr 返回「可见且已看完成员数」相关子查询（占位符 user_id 在前）。
func (q *collectionQuery) playedCountExpr() string {
	from := `FROM item_collections ic`
	if q.memberJoin {
		from += ` JOIN items i ON i.id = ic.item_id`
	}
	return `(SELECT COUNT(*) ` + from + `
   JOIN playstates ps ON ps.item_id = ic.item_id AND ps.user_id = ? AND ps.played = 1
   WHERE ` + q.memberSQL + `)`
}

// buildCollectionQuery 把 CollectionFilter 转成 SQL 条件；来源为空时返回 nil。
func buildCollectionQuery(f CollectionFilter) *collectionQuery {
	var sources []string
	if f.IncludeAuto {
		sources = append(sources, CollectionSourceTMDB)
	}
	if f.IncludeManual {
		sources = append(sources, CollectionSourceManual)
	}
	if len(sources) == 0 {
		return nil
	}
	where := []string{"c.source IN (" + placeholders(len(sources)) + ")"}
	args := toAnyArgs(sources)
	if !f.IncludeHidden {
		where = append(where, "c.hidden = 0")
	}
	if f.FavoriteOnly {
		where = append(where, "EXISTS (SELECT 1 FROM collection_favorites cf WHERE cf.collection_id = c.id AND cf.user_id = ?)")
		args = append(args, f.UserID)
	}
	if term := strings.TrimSpace(f.Search); term != "" {
		like := "%" + escapeLike(strings.ToLower(term)) + "%"
		where = append(where, `(lower(c.name) LIKE ? ESCAPE '\' OR lower(c.sort_name) LIKE ? ESCAPE '\' OR c.sort_key LIKE ? ESCAPE '\' OR c.tmdb_id = ?)`)
		args = append(args, like, like, like, term)
	}
	if len(f.IDs) > 0 {
		where = append(where, "c.id IN ("+placeholders(len(f.IDs))+")")
		args = append(args, toAnyArgs(f.IDs)...)
	}
	q := &collectionQuery{
		whereSQL:    strings.Join(where, " AND "),
		whereArgs:   args,
		genWhereSQL: strings.Join(append([]string{}, where...), " AND "),
		genArgs:     append([]any{}, args...),
		memberSQL:   "ic.collection_id = c.id",
		order:       "COALESCE(NULLIF(c.sort_key, ''), c.sort_name) ASC, c.name ASC",
	}
	if len(f.LibraryIDs) > 0 {
		cond := "i.library_id IN (" + placeholders(len(f.LibraryIDs)) + ")"
		q.memberSQL += " AND " + cond
		q.memberArgs = append(q.memberArgs, toAnyArgs(f.LibraryIDs)...)
		q.genWhereSQL += " AND " + cond
		q.genArgs = append(q.genArgs, toAnyArgs(f.LibraryIDs)...)
		q.memberJoin = true
	}
	if f.MaxRating > 0 {
		cond := "(i.rating_score = 0 OR i.rating_score <= ?)"
		q.memberSQL += " AND " + cond
		q.memberArgs = append(q.memberArgs, f.MaxRating)
		q.genWhereSQL += " AND " + cond
		q.genArgs = append(q.genArgs, f.MaxRating)
		q.memberJoin = true
	}
	switch strings.ToLower(strings.TrimSpace(f.SortBy)) {
	case "datecreated", "datemodified", "lastcontentsadded":
		q.order = "c.created_at DESC, c.id"
		if !f.Descending {
			q.order = "c.created_at ASC, c.id"
		}
	case "random":
		q.order = "RANDOM()"
	case "name", "sortname", "":
		if f.Descending {
			q.order = "COALESCE(NULLIF(c.sort_key, ''), c.sort_name) DESC, c.name DESC"
		}
	}
	q.minMembers = f.MinMembers
	if q.minMembers == 0 {
		q.minMembers = MinCollectionMembers
	}
	return q
}

// countWhereSQL 返回带可见成员数过滤的 WHERE 段与对应参数（快速路径用）。
func (q *collectionQuery) countWhereSQL() (string, []any) {
	where := q.whereSQL
	args := append([]any{}, q.whereArgs...)
	if q.minMembers > 0 {
		where += ` AND ` + q.memberCountExpr() + ` >= ?`
		args = append(args, q.memberArgs...)
		args = append(args, q.minMembers)
	} else if q.memberJoin {
		// 旧 JOIN 版把库权限/分级放在 WHERE 里，成员全部被过滤掉的合集不会出现在
		// 分组结果里（管理端 MinMembers<0 也一样）；这里用 COUNT>0 保持同样口径。
		where += ` AND ` + q.memberCountExpr() + ` > 0`
		args = append(args, q.memberArgs...)
	}
	return where, args
}

// ListCollections 返回合集列表与总数。
// 只列出「当前用户可见成员 ≥ MinCollectionMembers」的合集，
// 成员数按 LibraryIDs / MaxRating 过滤后计算，避免受限用户从合集里
// 看到无权访问或超出家长分级的影片。
func (d *DB) ListCollections(ctx context.Context, f CollectionFilter) ([]*Collection, int, error) {
	q := buildCollectionQuery(f)
	if q == nil {
		return []*Collection{}, 0, nil
	}
	// 不需要按成员已看状态过滤时走快速路径：按 c 过滤后逐合集用覆盖索引
	// 数成员，避免四表 JOIN + GROUP BY 把全部合集与成员行展开。
	if !f.PlayedOnly && !f.UnplayedOnly {
		return d.listCollectionsFast(ctx, f, q)
	}
	minMembers := q.minMembers
	// LEFT JOIN 让没有任何成员的合集也能被管理端列出（minMembers < 0 时）；
	// 客户端口径 minMembers > 0 时由 HAVING COUNT(i.id) 过滤掉小合集。
	group := `
FROM collections c
LEFT JOIN item_collections ic ON ic.collection_id = c.id
LEFT JOIN items i ON i.id = ic.item_id
LEFT JOIN playstates ps ON ps.item_id = i.id AND ps.user_id = ?
WHERE ` + q.genWhereSQL + `
GROUP BY c.id`
	groupArgs := append([]any{f.UserID}, q.genArgs...)
	having := make([]string, 0, 3)
	if minMembers > 0 {
		having = append(having, "COUNT(i.id) >= ?")
		groupArgs = append(groupArgs, minMembers)
	}
	if f.PlayedOnly {
		having = append(having, "COUNT(i.id) > 0 AND COALESCE(SUM(CASE WHEN ps.played = 1 THEN 1 ELSE 0 END), 0) >= COUNT(i.id)")
	}
	if f.UnplayedOnly {
		having = append(having, "COALESCE(SUM(CASE WHEN ps.played = 1 THEN 1 ELSE 0 END), 0) < COUNT(i.id)")
	}
	if len(having) > 0 {
		group += "\nHAVING " + strings.Join(having, " AND ")
	}

	var total int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT c.id `+group+`)`, groupArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []*Collection{}, 0, nil
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT ` + collectionColumnsC + `, COUNT(i.id), COALESCE(SUM(CASE WHEN ps.played = 1 THEN 1 ELSE 0 END), 0) ` + group +
		` ORDER BY ` + q.order + ` LIMIT ? OFFSET ?`
	qArgs := append(append([]any{}, groupArgs...), limit, max0(f.StartIndex))
	rows, err := d.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]*Collection, 0, limit)
	for rows.Next() {
		var (
			c  Collection
			st collectionScanState
		)
		dest := collectionScanDest(&c, &st, &c.MemberCount, &c.PlayedCount)
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		finishCollectionScan(&c, st)
		out = append(out, &c)
	}
	return out, total, rows.Err()
}

// listCollectionsFast 是 ListCollections 在不按成员已看状态过滤时的快速实现。
// 成员数/已看数用相关子查询按合集逐个走 idx_item_collections_collection
// 覆盖索引计数，语义与四表 JOIN + GROUP BY 版一致（与 COUNT(i.id) 保持相同口径；
// 库权限/分级条件落在子查询内，等价于旧版 WHERE 过滤成员行后再分组计数）。
func (d *DB) listCollectionsFast(ctx context.Context, f CollectionFilter, q *collectionQuery) ([]*Collection, int, error) {
	countWhere, countArgs := q.countWhereSQL()
	var total int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM collections c WHERE `+countWhere, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []*Collection{}, 0, nil
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	memberCount := q.memberCountExpr()
	query := `SELECT ` + collectionColumnsC + `, ` + memberCount + `, ` + q.playedCountExpr() + `
FROM collections c
WHERE ` + countWhere + `
ORDER BY ` + q.order + ` LIMIT ? OFFSET ?`
	// 占位符顺序：SELECT 里 memberCount(memberArgs) → playedCount(userID+memberArgs)
	// → WHERE(whereArgs + 可选 memberArgs+minMembers) → LIMIT/OFFSET。
	qArgs := make([]any, 0, len(q.memberArgs)*3+len(countArgs)+4)
	qArgs = append(qArgs, q.memberArgs...)
	qArgs = append(qArgs, f.UserID)
	qArgs = append(qArgs, q.memberArgs...)
	qArgs = append(qArgs, countArgs...)
	qArgs = append(qArgs, limit, max0(f.StartIndex))
	rows, err := d.QueryContext(ctx, query, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]*Collection, 0, limit)
	for rows.Next() {
		var (
			c  Collection
			st collectionScanState
		)
		dest := collectionScanDest(&c, &st, &c.MemberCount, &c.PlayedCount)
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		finishCollectionScan(&c, st)
		out = append(out, &c)
	}
	return out, total, rows.Err()
}

// ListCollectionIDs 返回可见合集的有序 ID（成员数/库权限/分级口径与 ListCollections 一致）。
// 电影库折叠只需要有序 ID 与成员映射，不必扫描合集全部文本列：900+ 合集时
// 只取 id 比 ListCollections 少一半以上耗时。
func (d *DB) ListCollectionIDs(ctx context.Context, f CollectionFilter) ([]string, error) {
	if f.PlayedOnly || f.UnplayedOnly {
		cols, _, err := d.ListCollections(ctx, f)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(cols))
		for _, c := range cols {
			ids = append(ids, c.ID)
		}
		return ids, nil
	}
	q := buildCollectionQuery(f)
	if q == nil {
		return []string{}, nil
	}
	where, args := q.countWhereSQL()
	query := `SELECT c.id FROM collections c WHERE ` + where + ` ORDER BY ` + q.order
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, 1024)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CollectionMembers 返回合集内当前用户可见的成员（按上映日期升序）。
func (d *DB) CollectionMembers(ctx context.Context, collectionID string, libraryIDs []string, maxRating int) ([]*Item, error) {
	q := `SELECT ` + itemColumns + ` FROM items
WHERE id IN (SELECT item_id FROM item_collections WHERE collection_id = ?)`
	args := []any{collectionID}
	if len(libraryIDs) > 0 {
		q += ` AND library_id IN (` + placeholders(len(libraryIDs)) + `)`
		args = append(args, toAnyArgs(libraryIDs)...)
	}
	if maxRating > 0 {
		q += ` AND (rating_score = 0 OR rating_score <= ?)`
		args = append(args, maxRating)
	}
	q += ` ORDER BY CASE WHEN premiere_date = '' THEN 1 ELSE 0 END, premiere_date ASC, production_year ASC,
COALESCE(NULLIF(sort_key, ''), sort_name) ASC, name ASC`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Item, 0, 8)
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CollectionMemberIDs 返回合集全部成员 ID（不过滤权限，用于权限判断/统计）。
func (d *DB) CollectionMemberIDs(ctx context.Context, collectionID string) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT item_id FROM item_collections WHERE collection_id = ?`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, 8)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CreateManualCollection 创建手动合集并写入初始成员（只接受已存在的条目）。
func (d *DB) CreateManualCollection(ctx context.Context, name, overview string, itemIDs []string) (*Collection, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("collection name is required")
	}
	id := NewManualCollectionID()
	now := time.Now().Unix()
	if _, err := d.ExecContext(ctx, `
INSERT INTO collections (id, tmdb_id, name, sort_name, sort_key, overview, poster_path, backdrop_path,
  source, hidden, metadata_checked, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, "", name, name, collectionSortKey(name), strings.TrimSpace(overview), "", "",
		CollectionSourceManual, 0, 1, now, now); err != nil {
		return nil, err
	}
	if len(itemIDs) > 0 {
		if _, err := d.AddCollectionItems(ctx, id, itemIDs, CollectionSourceManual); err != nil {
			return nil, err
		}
	}
	return d.GetCollection(ctx, id)
}

// sqlRunner 同时被 *DB 与 *sql.Tx 满足，用于在事务里复用同一套读写逻辑。
type sqlRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// UpdateCollectionMeta 修改合集名称/简介/隐藏状态；nil 表示不改。
// 改过名称的合集置 name_locked，之后 TMDB 回填/重刮不再覆盖该名称。
func (d *DB) UpdateCollectionMeta(ctx context.Context, id string, name, overview *string, hidden *bool) error {
	return updateCollectionMeta(ctx, d, id, name, overview, hidden)
}

func updateCollectionMeta(ctx context.Context, q sqlRunner, id string, name, overview *string, hidden *bool) error {
	cur, err := scanCollection(q.QueryRowContext(ctx, `SELECT `+collectionColumns+` FROM collections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	newName, newOverview, newHidden := cur.Name, cur.Overview, cur.Hidden
	nameChanged := false
	if name != nil {
		if v := strings.TrimSpace(*name); v != "" && v != cur.Name {
			newName = v
			nameChanged = true
		}
	}
	if overview != nil {
		newOverview = strings.TrimSpace(*overview)
	}
	if hidden != nil {
		newHidden = *hidden
	}
	h, locked := 0, 0
	if newHidden {
		h = 1
	}
	if cur.NameLocked || nameChanged {
		locked = 1
	}
	_, err = q.ExecContext(ctx, `UPDATE collections SET name = ?, sort_name = ?, sort_key = ?, overview = ?, hidden = ?, name_locked = ?, updated_at = ? WHERE id = ?`,
		newName, newName, collectionSortKey(newName), newOverview, h, locked, time.Now().Unix(), id)
	return err
}

// SetCollectionHidden 隐藏/恢复单个合集（不删数据）。
func (d *DB) SetCollectionHidden(ctx context.Context, id string, hidden bool) error {
	h := 0
	if hidden {
		h = 1
	}
	_, err := d.ExecContext(ctx, `UPDATE collections SET hidden = ?, updated_at = ? WHERE id = ?`, h, time.Now().Unix(), id)
	return err
}

// DeleteCollection 删除合集（item_collections 随外键级联删除，不影响影片本身）。
func (d *DB) DeleteCollection(ctx context.Context, id string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM collections WHERE id = ?`, id)
	return err
}

// AddCollectionItems 把已存在的影片加入合集；不存在的 ID 静默忽略。
func (d *DB) AddCollectionItems(ctx context.Context, collectionID string, itemIDs []string, source string) (int64, error) {
	if len(itemIDs) == 0 {
		return 0, nil
	}
	if source == "" {
		source = CollectionSourceManual
	}
	now := time.Now().Unix()
	args := []any{collectionID, source, now}
	ph := make([]string, 0, len(itemIDs))
	for _, id := range itemIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		ph = append(ph, "?")
		args = append(args, id)
	}
	if len(ph) == 0 {
		return 0, nil
	}
	res, err := d.ExecContext(ctx, `
INSERT OR IGNORE INTO item_collections (item_id, collection_id, source, added_at)
SELECT id, ?, ?, ? FROM items WHERE id IN (`+strings.Join(ph, ",")+`) AND type = 'Movie'`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// RemoveCollectionItems 从合集移除成员（只删映射，不影响影片）。
func (d *DB) RemoveCollectionItems(ctx context.Context, collectionID string, itemIDs []string) (int64, error) {
	if len(itemIDs) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(itemIDs)+1)
	args = append(args, collectionID)
	ph := make([]string, 0, len(itemIDs))
	for _, id := range itemIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		ph = append(ph, "?")
		args = append(args, id)
	}
	if len(ph) == 0 {
		return 0, nil
	}
	res, err := d.ExecContext(ctx, `DELETE FROM item_collections WHERE collection_id = ? AND item_id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ReplaceManualCollectionItems 用给定影片列表整体替换合集成员（手动合集编辑用）。
func (d *DB) ReplaceManualCollectionItems(ctx context.Context, collectionID string, itemIDs []string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceManualItems(ctx, tx, collectionID, itemIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateManualCollection 在一个事务里改手动合集的名称/简介/隐藏状态并整体替换成员，
// 避免改名成功但替换成员失败时只改了一半。
func (d *DB) UpdateManualCollection(ctx context.Context, id string, name, overview *string, hidden *bool, itemIDs []string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if name != nil || overview != nil || hidden != nil {
		if err := updateCollectionMeta(ctx, tx, id, name, overview, hidden); err != nil {
			return err
		}
	}
	if err := replaceManualItems(ctx, tx, id, itemIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceManualItems(ctx context.Context, tx *sql.Tx, collectionID string, itemIDs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_collections WHERE collection_id = ?`, collectionID); err != nil {
		return err
	}
	seen := make(map[string]bool, len(itemIDs))
	now := time.Now().Unix()
	for _, id := range itemIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO item_collections (item_id, collection_id, source, added_at)
SELECT id, ?, ?, ? FROM items WHERE id = ? AND type = 'Movie'`,
			collectionID, CollectionSourceManual, now, id); err != nil {
			return err
		}
	}
	return nil
}

// CollectionArtwork 是合集缺少自己的海报/背景图时，从可见成员里挑出的兜底图。
type CollectionArtwork struct {
	PosterPath   string
	BackdropPath string
}

// CollectionFallbackArtwork 为没有自己图片的合集（典型是手动合集）挑一张可见
// 成员的图作兜底：成员按上映日期升序（与合集详情顺序一致），取第一个有图的。
// libraryIDs / maxRating 与列表口径一致，避免受限用户从兜底图看到无权成员的封面。
func (d *DB) CollectionFallbackArtwork(ctx context.Context, collectionIDs []string, libraryIDs []string, maxRating int) (map[string]CollectionArtwork, error) {
	out := make(map[string]CollectionArtwork)
	if len(collectionIDs) == 0 {
		return out, nil
	}
	q := `SELECT ic.collection_id, i.image_path, i.backdrop_path
FROM item_collections ic JOIN items i ON i.id = ic.item_id
WHERE ic.collection_id IN (` + placeholders(len(collectionIDs)) + `)
  AND (i.image_path <> '' OR i.backdrop_path <> '')`
	args := toAnyArgs(collectionIDs)
	if len(libraryIDs) > 0 {
		q += ` AND i.library_id IN (` + placeholders(len(libraryIDs)) + `)`
		args = append(args, toAnyArgs(libraryIDs)...)
	}
	if maxRating > 0 {
		q += ` AND (i.rating_score = 0 OR i.rating_score <= ?)`
		args = append(args, maxRating)
	}
	q += ` ORDER BY ic.collection_id,
  CASE WHEN i.premiere_date = '' THEN 1 ELSE 0 END, i.premiere_date ASC,
  i.production_year ASC, COALESCE(NULLIF(i.sort_key, ''), i.sort_name) ASC, i.name ASC`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, poster, backdrop string
		if err := rows.Scan(&cid, &poster, &backdrop); err != nil {
			return nil, err
		}
		a := out[cid]
		if a.PosterPath == "" && poster != "" {
			a.PosterPath = poster
		}
		if a.BackdropPath == "" && backdrop != "" {
			a.BackdropPath = backdrop
		}
		out[cid] = a
	}
	return out, rows.Err()
}

// CollectionStats 返回合集数量统计：自动合集数、手动合集数、被隐藏的合集数。
// 面板设置页展示用，不按成员数过滤。
func (d *DB) CollectionStats(ctx context.Context) (auto, manual, hidden int, err error) {
	err = d.QueryRowContext(ctx, `SELECT
  COALESCE(SUM(CASE WHEN source = 'tmdb' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN source = 'manual' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN hidden = 1 THEN 1 ELSE 0 END), 0)
FROM collections`).Scan(&auto, &manual, &hidden)
	return auto, manual, hidden, err
}

// CollectionVisibleCount 返回某合集对当前用户可见的成员数（用于单合集权限判断）。
func (d *DB) CollectionVisibleCount(ctx context.Context, collectionID string, libraryIDs []string, maxRating int) (int, error) {
	q := `SELECT COUNT(*) FROM item_collections ic JOIN items i ON i.id = ic.item_id WHERE ic.collection_id = ?`
	args := []any{collectionID}
	if len(libraryIDs) > 0 {
		q += ` AND i.library_id IN (` + placeholders(len(libraryIDs)) + `)`
		args = append(args, toAnyArgs(libraryIDs)...)
	}
	if maxRating > 0 {
		q += ` AND (i.rating_score = 0 OR i.rating_score <= ?)`
		args = append(args, maxRating)
	}
	var n int
	err := d.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}
