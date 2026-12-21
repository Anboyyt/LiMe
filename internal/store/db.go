package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type DB struct {
	*sql.DB
	// searchReady 为 true 时，长度 >= 3 的搜索词走 FTS5 trigram 索引；
	// 建索引失败时保持 false，查询退回 LIKE。启动时后台重建会并发读写，用原子量。
	searchReady atomic.Bool

	// authCache 缓存 token -> 用户，短 TTL；用户/令牌写操作会整体失效。
	// requireUser、图片/字幕鉴权等每个请求都会走 UserByToken，高并发时
	// 省掉一次 JOIN 查询，也避免写事务持锁期间的读等待。
	authMu    sync.Mutex
	authCache map[string]authCacheEntry
}

// OpenOptions 控制 SQLite 的连接数与页缓存。CacheMB 是每个连接的页缓存，
// MmapMB 是共享 mmap 大小；两者都会计入容器 RSS，机器内存紧张时可调小。
type OpenOptions struct {
	CacheMB int
	MmapMB  int
}

func Open(path string, opts ...OpenOptions) (*DB, error) {
	// 页缓存按连接叠加：8 连接 × 64MB = 512MB，是容器 RSS 的大头。
	// 默认降到 32MB（总 256MB），需要更快时用 LIME_SQLITE_CACHE_MB 调回。
	cacheMB, mmapMB := 32, 256
	if len(opts) > 0 {
		if opts[0].CacheMB > 0 {
			cacheMB = opts[0].CacheMB
		}
		if opts[0].MmapMB >= 0 {
			mmapMB = opts[0].MmapMB
		}
	}
	p := filepath.ToSlash(path)
	dsn := fmt.Sprintf(
		// _txlock=immediate：探测、扫描、入库通知会并发写库。默认 deferred
		// 事务在「先读后写」时会尝试把读锁升级成写锁，两个连接同时升级会
		// 直接返回 SQLITE_BUSY（busy_timeout 对锁升级死锁不生效）。
		// 统一在 BEGIN 时拿写锁，由 busy_timeout 排队，避免中途失败。
		"file:%s?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(15000)&_pragma=foreign_keys(1)"+
			"&_pragma=synchronous(NORMAL)&_pragma=cache_size(-%d)&_pragma=temp_store(memory)"+
			"&_pragma=mmap_size(%d)&_pragma=journal_size_limit(67108864)&_pragma=wal_autocheckpoint(2000)",
		p, cacheMB*1024, mmapMB<<20,
	)

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// WAL 模式下读写不互斥：多留几个连接，扫描写入时首页查询仍能读，
	// 不会出现扫描期间所有 API 排队几十秒的情况。写事务仍由 SQLite 串行化。
	// 客户端首页会一次并发十几个库的查询，4 个连接会排队；8 个足够。
	sqlDB.SetMaxOpenConns(8)
	// 空闲连接与最大连接数对齐：默认 2 会让其余连接用后即关，
	// 每次重连都要重跑 PRAGMA、页缓存从冷开始，首页查询延迟抖动明显。
	sqlDB.SetMaxIdleConns(8)
	sqlDB.SetConnMaxLifetime(0)

	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return &DB{DB: sqlDB}, nil
}

func (d *DB) Migrate() error {
	if _, err := d.Exec(
		`CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)`,
	); err != nil {
		return err
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}

		var applied int
		if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, name).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			continue
		}

		raw, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}

		// 一个迁移文件的所有语句 + 版本标记放在同一个事务里：
		// 中途失败时整体回滚，不会留下「半迁移」导致下次启动永远起不来。
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		for _, stmt := range splitStatements(string(raw)) {
			if _, err := tx.Exec(stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migration %s: %w", name, err)
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`,
			name, time.Now().Unix(),
		); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := d.EnsureItemPersonsIndex(); err != nil {
		return err
	}
	if err := d.EnsureLibraryPersonsIndex(); err != nil {
		return err
	}
	if err := d.EnsureItemGenresIndex(); err != nil {
		return err
	}
	return nil
}

// splitStatements 按 ; 切分 DDL。迁移文件里没有分号字符串和触发器，
// 因此不需要完整的 SQL 词法分析。
func splitStatements(text string) []string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}

	var out []string
	for _, part := range strings.Split(b.String(), ";") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Optimize 让 SQLite 更新统计信息；大库扫描/刮削后调用，
// 避免查询规划器一直用旧的表大小估计。
// analysis_limit 必须和 optimize 在同一连接上生效：不限制时 30 万条 +
// 多索引的 ANALYZE 会持写锁几十秒，重启时阻塞播放进度写入。
func (d *DB) Optimize() error {
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA analysis_limit=400`); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `PRAGMA optimize`)
	return err
}
