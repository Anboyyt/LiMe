package store

import (
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// BackupTo 用 VACUUM INTO 写一份一致的数据库快照。
// 先写 .tmp 再改名，避免中途失败留下半个备份。
func (d *DB) BackupTo(ctx context.Context, path string) error {
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// 备份含观看记录与用户配置：无论 umask 如何都收紧到仅属主可读写。
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// BackupToGzip 生成 gzip 压缩的数据库快照。
// 先 VACUUM INTO 到系统临时目录（避免在目标盘先写一份未压缩的大文件），
// 再流式压缩写到目标路径；失败时清理临时文件，不留半个备份。
func (d *DB) BackupToGzip(ctx context.Context, path string) error {
	raw, err := os.CreateTemp("", "lime-backup-*.db")
	if err != nil {
		return err
	}
	rawPath := raw.Name()
	_ = raw.Close()
	_ = os.Remove(rawPath) // VACUUM INTO 要求目标文件不存在
	defer func() { _ = os.Remove(rawPath) }()
	if err := d.BackupTo(ctx, rawPath); err != nil {
		return err
	}
	in, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	fail := func() {
		_ = out.Close()
		_ = os.Remove(tmp)
	}
	zw, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err != nil {
		fail()
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		fail()
		return err
	}
	if err := zw.Close(); err != nil {
		fail()
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// PruneBackups 只保留 dir 下最新的 keep 份 lime.db.bak-*（含 .gz），返回删除数量。
func PruneBackups(dir string, keep int) (int, error) {
	if keep <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "lime.db.bak-") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names))) // 文件名带时间戳，倒序即最新在前
	if len(names) <= keep {
		return 0, nil
	}
	removed := 0
	for _, name := range names[keep:] {
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed, nil
}
