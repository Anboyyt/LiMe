package scrape

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ReconcileImageRefs 校验 items 里引用的 images/ 缓存文件是否还在：
// 把已丢失的引用清空并重置对应检查状态，之后「缺图回填」或每日刮削
// 就能重新下载。没有缺失时不写库；只处理 DataDir/images 下的缓存/上传图，
// local: 本地海报仍由扫描逻辑维护。
func (s *Scraper) ReconcileImageRefs() (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	dataDir := strings.TrimSpace(s.cfg.DataDir)
	if dataDir == "" {
		return 0, nil
	}
	refs, err := s.db.ReferencedImagePaths()
	if err != nil {
		return 0, err
	}
	if len(refs) == 0 {
		return 0, nil
	}
	existing, err := listImageFiles(filepath.Join(dataDir, "images"))
	if err != nil {
		return 0, err
	}
	missing := make([]string, 0)
	for rel := range refs {
		if _, ok := existing[rel]; !ok {
			missing = append(missing, rel)
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}
	sort.Strings(missing)
	cleared, err := s.db.ClearImageRefs(missing)
	if err != nil {
		return 0, err
	}
	if s.log != nil {
		s.log.Warn("image cache refs missing; cleared for backfill",
			"files_missing", len(missing), "refs_cleared", cleared)
	}
	return cleared, nil
}

// listImageFiles 列出 images 目录下直接存在的文件（相对路径 images/<name>）。
// 目录整个不存在（例如清空了缓存）视为所有引用都缺失；其它读取错误返回给
// 调用方，避免权限抖动时误清空。
func listImageFiles(dir string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, 1024)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out["images/"+e.Name()] = struct{}{}
	}
	return out, nil
}
