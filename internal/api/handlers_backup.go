package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lime/internal/nightly"
	"lime/internal/store"
)

// backupCompressEnabled 表示备份是否启用 gzip 压缩（设置项 backup_compress，默认关闭）。
func (h *Handler) backupCompressEnabled() bool {
	v, err := h.db.GetSetting(context.Background(), "backup_compress")
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// backupDir 返回实际写备份的目录：面板设置 > LIME_BACKUP_DIR > 数据目录。
func (h *Handler) backupDir() string {
	dir := h.cfg.BackupDir
	if v, err := h.db.GetSetting(context.Background(), "backup_dir"); err == nil && strings.TrimSpace(v) != "" {
		dir = strings.TrimSpace(v)
	}
	if dir == "" {
		dir = h.cfg.DataDir
	}
	return dir
}

// backupKeep 返回保留份数：面板设置 > LIME_BACKUP_KEEP。
func (h *Handler) backupKeep() int {
	keep := h.cfg.BackupKeep
	if v, err := h.db.GetSetting(context.Background(), "backup_keep"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			keep = n
		}
	}
	return keep
}

// webBackup 立即生成一份数据库备份（管理员）。
// 如果有扫描/刮削等独占任务在跑，不阻塞 HTTP 请求，转为后台排队并返回 202；
// 真正的备份结果会写进任务记录。
func (h *Handler) webBackup(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if !nightly.TryLock("backup") {
		if h.backupQueued.CompareAndSwap(false, true) {
			go func() {
				defer h.backupQueued.Store(false)
				if _, _, _, _, err := h.doBackup(); err != nil {
					h.log.Error("queued backup failed", "err", err)
				}
			}()
			writeJSON(w, http.StatusAccepted, map[string]any{"Queued": true})
		} else {
			writeJSON(w, http.StatusAccepted, map[string]any{"Queued": true, "AlreadyQueued": true})
		}
		return
	}
	defer nightly.Unlock("backup")
	h.backupMu.Lock()
	defer h.backupMu.Unlock()

	name, dir, size, removed, err := h.backupBody()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"File":    name,
		"Dir":     dir,
		"MB":      size >> 20,
		"Removed": removed,
	})
}

// doBackup 执行一次数据库备份。备份是重 IO 操作，同一时间只允许一个，
// 面板「立即备份」和后台任务卡片的「立即执行」都走这里。
func (h *Handler) doBackup() (name, dir string, size int64, removed int, err error) {
	if !nightly.Lock(h.baseCtx(), "backup") {
		return "", "", 0, 0, fmt.Errorf("backup canceled")
	}
	defer nightly.Unlock("backup")
	h.backupMu.Lock()
	defer h.backupMu.Unlock()
	return h.backupBody()
}

// backupBody 执行备份并清理旧备份；调用方必须持有 backupMu 和 nightly 独占门。
func (h *Handler) backupBody() (name, dir string, size int64, removed int, err error) {
	start := time.Now()
	dir = h.backupDir()
	// 备份含观看记录/用户配置等隐私数据：目录只给运行用户，文件默认 0600（含 *.gz）。
	if err = os.MkdirAll(dir, 0o750); err != nil {
		_ = h.db.RecordTaskRun(context.Background(), "backup", start.Unix(), time.Now().Unix(), "error", "备份目录不可用："+err.Error())
		h.log.Error("manual backup failed", "dir", dir, "err", err)
		return "", dir, 0, 0, fmt.Errorf("backup dir unavailable: %w", err)
	}
	name = "lime.db.bak-" + time.Now().Format("20060102-150405")
	compress := h.backupCompressEnabled()
	if compress {
		name += ".gz"
	}
	dest := filepath.Join(dir, name)
	if compress {
		err = h.db.BackupToGzip(context.Background(), dest)
	} else {
		err = h.db.BackupTo(context.Background(), dest)
	}
	if err != nil {
		_ = h.db.RecordTaskRun(context.Background(), "backup", start.Unix(), time.Now().Unix(), "error", "备份失败："+err.Error())
		h.log.Error("manual backup failed", "dir", dir, "err", err)
		return "", dir, 0, 0, fmt.Errorf("backup failed: %w", err)
	}
	removed, _ = store.PruneBackups(dir, h.backupKeep())
	if st, statErr := os.Stat(dest); statErr == nil {
		size = st.Size()
	}
	h.log.Info("database backup created",
		"file", name, "dir", dir, "mb", size>>20, "dur", time.Since(start).Round(time.Second).String())
	_ = h.db.RecordTaskRun(context.Background(), "backup", start.Unix(), time.Now().Unix(), "ok",
		fmt.Sprintf("手动备份 %s（%d MB）", name, size>>20))
	return name, dir, size, removed, nil
}
