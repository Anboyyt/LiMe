package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

type Library struct {
	ID        string
	Name      string
	Path      string   // 第一个路径，兼容旧字段
	Paths     []string // 全部路径（一个库可以有多个文件夹）
	Kind      string   // movies | tvshows | mixed | auto
	CreatedAt time.Time
}

var ErrLibraryPathExists = errors.New("library path already exists")

// LibraryPathOverlapError 表示路径与已有库路径存在父子包含关系（同一库内互相包含时 Library 为空）。
type LibraryPathOverlapError struct {
	Library string
	Path    string
	NewPath string
}

func (e *LibraryPathOverlapError) Error() string {
	if e.Library == "" {
		return "同一媒体库里的文件夹不能互相包含：" + e.Path + " 与 " + e.NewPath
	}
	return "路径与媒体库「" + e.Library + "」的文件夹重叠：" + e.Path + " 与 " + e.NewPath
}

// pathContains 判断 parent 是否等于或包含 child（按路径分隔符边界比较）。
func pathContains(parent, child string) bool {
	if parent == child {
		return true
	}
	if parent == string(filepath.Separator) {
		return strings.HasPrefix(child, parent)
	}
	return strings.HasPrefix(child, parent+string(filepath.Separator))
}

func normalizePaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// CountLibraryItems 返回媒体库里现有的条目数。
func (d *DB) CountLibraryItems(ctx context.Context, libraryID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE library_id = ?`, libraryID).Scan(&n)
	return n, err
}

type existingLibraryPath struct{ path, name string }

func (d *DB) existingLibraryPaths(ctx context.Context, excludeID string) ([]existingLibraryPath, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT lp.path, COALESCE(l.name, '')
		   FROM library_paths lp LEFT JOIN libraries l ON l.id = lp.library_id
		  WHERE lp.library_id <> ?`, excludeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []existingLibraryPath
	for rows.Next() {
		var e existingLibraryPath
		if err := rows.Scan(&e.path, &e.name); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// checkPathConflicts 检查路径是否已被其他库占用或与其它文件夹互相包含。
func (d *DB) checkPathConflicts(ctx context.Context, paths []string, excludeID string) error {
	norm := normalizePaths(paths)
	if len(norm) == 0 {
		return nil
	}
	for i := 0; i < len(norm); i++ {
		for j := i + 1; j < len(norm); j++ {
			if pathContains(norm[i], norm[j]) || pathContains(norm[j], norm[i]) {
				return &LibraryPathOverlapError{Path: norm[i], NewPath: norm[j]}
			}
		}
	}
	existing, err := d.existingLibraryPaths(ctx, excludeID)
	if err != nil {
		return err
	}
	for _, np := range norm {
		for _, e := range existing {
			if e.path == np {
				return ErrLibraryPathExists
			}
		}
	}
	for _, np := range norm {
		for _, e := range existing {
			if pathContains(e.path, np) || pathContains(np, e.path) {
				return &LibraryPathOverlapError{Library: e.name, Path: e.path, NewPath: np}
			}
		}
	}
	return nil
}

// pathsForLibraries 一次取回多个库的全部路径，避免逐个查询。
func (d *DB) pathsForLibraries(ctx context.Context, ids []string) (map[string][]string, error) {
	out := make(map[string][]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := d.QueryContext(ctx,
		`SELECT library_id, path FROM library_paths WHERE library_id IN (`+
			placeholders(len(ids))+`) ORDER BY path`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		out[id] = append(out[id], path)
	}
	return out, rows.Err()
}

func saveLibraryPaths(ctx context.Context, tx *sql.Tx, id string, paths []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_paths WHERE library_id = ?`, id); err != nil {
		return err
	}
	for _, p := range paths {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO library_paths (library_id, path) VALUES (?, ?)`, id, p); err != nil {
			return err
		}
	}
	return nil
}

// CreateLibrary 新建库；任一文件夹路径已被其他库占用时返回 ErrLibraryPathExists。
func (d *DB) CreateLibrary(ctx context.Context, name string, paths []string, kind string) (*Library, error) {
	paths = normalizePaths(paths)
	if len(paths) == 0 {
		return nil, errors.New("library path is required")
	}
	if err := d.checkPathConflicts(ctx, paths, ""); err != nil {
		return nil, err
	}

	id := mustID()
	now := time.Now()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO libraries (id, name, path, kind, created_at, sort_order)
		 VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM libraries))`,
		id, name, paths[0], kind, now.Unix()); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := saveLibraryPaths(ctx, tx, id, paths); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Library{ID: id, Name: name, Path: paths[0], Paths: paths, Kind: kind, CreatedAt: now}, nil
}

// UpdateLibrary 改名、改文件夹列表或改类型。
func (d *DB) UpdateLibrary(ctx context.Context, id, name string, paths []string, kind string) error {
	paths = normalizePaths(paths)
	if len(paths) == 0 {
		return errors.New("library path is required")
	}
	if err := d.checkPathConflicts(ctx, paths, id); err != nil {
		return err
	}

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE libraries SET name = ?, path = ?, kind = ? WHERE id = ?`,
		name, paths[0], kind, id)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		_ = tx.Rollback()
		return ErrNotFound
	}
	if err := saveLibraryPaths(ctx, tx, id, paths); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// DeleteLibrary 删除库；items/media_sources/playstates 由外键级联清理。
func (d *DB) DeleteLibrary(ctx context.Context, id string) error {
	res, err := d.ExecContext(ctx, `DELETE FROM libraries WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	d.invalidateLibraryAccessCache(ctx)
	d.invalidateLibrarySettings()
	return nil
}

// UpsertLibrary 以路径为唯一键，重复配置时更新名称与类型（LIME_LIBRARIES 种子用）。
func (d *DB) UpsertLibrary(ctx context.Context, name, path, kind string) (*Library, error) {
	path = filepath.Clean(path)

	var id string
	err := d.QueryRowContext(ctx, `SELECT library_id FROM library_paths WHERE path = ?`, path).Scan(&id)
	switch {
	case err == nil:
		if _, err = d.ExecContext(ctx, `UPDATE libraries SET name = ?, kind = ? WHERE id = ?`, name, kind, id); err != nil {
			return nil, err
		}
	case errors.Is(err, sql.ErrNoRows):
		id = mustID()
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx,
			`INSERT INTO libraries (id, name, path, kind, created_at, sort_order)
			 VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM libraries))`,
			id, name, path, kind, time.Now().Unix()); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if err = saveLibraryPaths(ctx, tx, id, []string{path}); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}

	return &Library{ID: id, Name: name, Path: path, Paths: []string{path}, Kind: kind}, nil
}

func (d *DB) ListLibraries(ctx context.Context) ([]*Library, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, name, path, kind, created_at FROM libraries ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Library, 0, 4)
	ids := make([]string, 0, 4)
	for rows.Next() {
		var (
			lib       Library
			createdAt int64
		)
		if err := rows.Scan(&lib.ID, &lib.Name, &lib.Path, &lib.Kind, &createdAt); err != nil {
			return nil, err
		}
		lib.CreatedAt = time.Unix(createdAt, 0)
		out = append(out, &lib)
		ids = append(ids, lib.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	paths, err := d.pathsForLibraries(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, lib := range out {
		lib.Paths = paths[lib.ID]
		if len(lib.Paths) == 0 && lib.Path != "" {
			lib.Paths = []string{lib.Path}
		}
	}
	return out, nil
}

func (d *DB) GetLibrary(ctx context.Context, id string) (*Library, error) {
	return d.getLibrary(context.Background(), id)
}

func (d *DB) getLibrary(ctx context.Context, id string) (*Library, error) {
	var (
		lib       Library
		createdAt int64
	)
	err := d.QueryRowContext(ctx,
		`SELECT id, name, path, kind, created_at FROM libraries WHERE id = ?`, id,
	).Scan(&lib.ID, &lib.Name, &lib.Path, &lib.Kind, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	lib.CreatedAt = time.Unix(createdAt, 0)

	rows, err := d.QueryContext(ctx, `SELECT path FROM library_paths WHERE library_id = ? ORDER BY path`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		lib.Paths = append(lib.Paths, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(lib.Paths) == 0 && lib.Path != "" {
		lib.Paths = []string{lib.Path}
	}
	return &lib, nil
}

func (d *DB) UpdateLibraryKind(ctx context.Context, id, kind string) error {
	_, err := d.ExecContext(ctx, `UPDATE libraries SET kind = ? WHERE id = ?`, kind, id)
	return err
}

// MoveLibrary 上移/下移一个库，重排所有库的 sort_order。
func (d *DB) MoveLibrary(ctx context.Context, id string, up bool) error {
	libs, err := d.ListLibraries(ctx)
	if err != nil {
		return err
	}
	idx := -1
	for i, l := range libs {
		if l.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}
	to := idx - 1
	if !up {
		to = idx + 1
	}
	if to < 0 || to >= len(libs) {
		return nil
	}
	libs[idx], libs[to] = libs[to], libs[idx]

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for i, l := range libs {
		if _, err := tx.ExecContext(ctx, `UPDATE libraries SET sort_order = ? WHERE id = ?`, i, l.ID); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ReorderLibraries 按给定 id 顺序重写 sort_order。
func (d *DB) ReorderLibraries(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE libraries SET sort_order = ? WHERE id = ?`, i, id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
