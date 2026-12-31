package scrape

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// imageRefsSigKey 保存上次核对时 data/images 目录的签名（mtime+size）。
// 目录没变化时跳过全表引用查询和目录读取，正常库扫描几乎零开销。
const imageRefsSigKey = "image_refs_sig"

// ReconcileImageRefs 校验 items 里引用的 images/ 缓存文件是否还在：
// 把已丢失的引用清空并重置对应检查状态，之后「缺图回填」或每日刮削
// 就能重新下载。没有缺失时不写条目；只处理 DataDir/images 下的缓存/上传图，
// local: 本地海报仍由扫描逻辑维护。
func (s *Scraper) ReconcileImageRefs() (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	dataDir := strings.TrimSpace(s.cfg.DataDir)
	if dataDir == "" {
		return 0, nil
	}
	imagesDir := filepath.Join(dataDir, "images")
	sig, err := imageDirSig(imagesDir)
	if err != nil {
		return 0, err
	}
	// 目录整个缺失时每次都核对（不记签名），避免遗漏后来新增的引用。
	if sig != "missing" {
		if last, err := s.db.GetSetting(s.baseCtx(), imageRefsSigKey); err == nil && last == sig {
			return 0, nil
		}
	}

	refs, err := s.db.ReferencedImagePaths(context.Background())
	if err != nil {
		return 0, err
	}
	if len(refs) == 0 {
		s.saveImageRefsSig(sig)
		return 0, nil
	}
	existing, err := listImageFiles(imagesDir)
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
		s.saveImageRefsSig(sig)
		return 0, nil
	}
	sort.Strings(missing)
	cleared, err := s.db.ClearImageRefs(s.baseCtx(), missing)
	if err != nil {
		return 0, err
	}
	s.saveImageRefsSig(sig)
	if s.log != nil {
		s.log.Warn("image cache refs missing; cleared for backfill",
			"files_missing", len(missing), "refs_cleared", cleared)
	}
	return cleared, nil
}

func (s *Scraper) saveImageRefsSig(sig string) {
	if sig == "" || sig == "missing" {
		return
	}
	_ = s.db.SetSetting(s.baseCtx(), imageRefsSigKey, sig)
}

// imageDirSig 用目录 mtime+size 作为 images 目录的变更签名。
// 只有文件增删/改名会改目录 mtime；文件内容变化不影响引用是否存在。
func imageDirSig(dir string) (string, error) {
	st, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing", nil
		}
		return "", err
	}
	if !st.IsDir() {
		return "missing", nil
	}
	return fmt.Sprintf("d:%d:%d", st.ModTime().UnixNano(), st.Size()), nil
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
