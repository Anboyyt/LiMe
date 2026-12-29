package library

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"lime/internal/store"
	"lime/internal/strm"
)

// 资源站整季目录：Show.S02.2021.Complete.1080p...。
// 只认被分隔符包住的独立 Sxx，不能匹配 S02E01 里的 S02。
var (
	reSeasonTokenDir = regexp.MustCompile(`(?i)(?:^|[.\s_\-])S\d{1,2}(?:[.\s_\-]|$)`)
	// 标题目录（如「某剧 S01 (2020) {tmdb-1}」）不是季目录。
	// 匹配前会先剥掉 TMDB 标记，见 isSeasonDirName。
	reTitleYearDir = regexp.MustCompile(`\s*\(\d{4}\)\s*$`)
)

// 本地元数据/图片文件的识别规则。实时监控和快速扫描共用：
// 这些文件变化后，同目录的 .strm 需要重新解析，把海报和 NFO 读进来。
var localMetaImageTokens = []string{
	"poster", "folder", "cover", "thumb", "fanart", "backdrop",
	"background", "banner", "logo", "landscape", "clearart", "discart", "clearlogo",
}

func isImageMetaName(lower string) bool {
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
	default:
		return false
	}
	stem := strings.TrimSuffix(lower, ext)
	for _, token := range localMetaImageTokens {
		if strings.Contains(stem, token) {
			return true
		}
	}
	return false
}

// isLocalMetaFile 判断一个文件名是否是扫描时会读取的 NFO/图片。
// 临时文件、macOS 资源分叉和隐藏文件一律忽略。
func isLocalMetaFile(name string) bool {
	base := filepath.Base(name)
	if base == "" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "._") {
		return false
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".nfo") {
		return true
	}
	return isImageMetaName(lower)
}

// localMetaSig 返回一个目录里 NFO/海报的签名。
// 没有相关文件时返回空串；快速扫描用空串表示“这个目录没有本地元数据”。
func localMetaSig(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() || !isLocalMetaFile(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.IsDir() {
			continue
		}
		// ReadDir 按文件名排序，签名天然稳定。
		b.WriteString(e.Name())
		b.WriteByte('|')
		b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		b.WriteByte('|')
		b.WriteString(strconv.FormatInt(info.Size(), 10))
		b.WriteByte(';')
	}
	if b.Len() == 0 {
		return "", nil
	}
	return strconv.FormatUint(store.PathHash(b.String()), 16), nil
}

// seriesRootDir 判断目录是不是季目录；是的话返回剧集根目录。
// 单集直接放在剧集根目录时返回自身。
func seriesRootDir(dir string) string {
	if isSeasonDirName(filepath.Base(dir)) {
		return filepath.Dir(dir)
	}
	return dir
}

func isSeasonDirName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	if lower == "specials" || lower == "special" || lower == "sp" ||
		strings.Contains(lower, "特别篇") || strings.Contains(lower, "特别节目") {
		return true
	}
	if strings.HasPrefix(lower, "season") {
		rest := strings.TrimSpace(strings.TrimPrefix(lower, "season"))
		if rest == "" || allDigits(rest) {
			return true
		}
	}
	// S01 / S1 这种写法：S 后面全是数字。
	if len(lower) > 1 && lower[0] == 's' && allDigits(lower[1:]) {
		return true
	}
	// 资源站整季目录名里带独立 Sxx，例如 Show.S02.2021.Complete.1080p。
	// 标题目录（结尾带 (YYYY)）即使片名里含 Sxx 也不当季目录。
	if reSeasonTokenDir.MatchString(lower) && !reTitleYearDir.MatchString(strm.StripTmdbTag(lower)) {
		return true
	}
	return strings.Contains(lower, "第") && strings.Contains(lower, "季")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// localMetaSigForFile 把单集目录和剧集根目录的签名拼在一起。
// 剧集根目录的 tvshow.nfo/poster 后到时，也能让下属单集重新解析。
// 任何一层目录读失败都返回错误：宁可让本轮重新解析，也不要拿空签名
// 当作「没变化」把新增的海报/NFO 漏掉。
func localMetaSigForFile(path string) (string, error) {
	dir := filepath.Dir(path)
	local, err := localMetaSig(dir)
	if err != nil {
		return "", err
	}
	root := seriesRootDir(dir)
	if root == dir {
		return local, nil
	}
	series, err := localMetaSig(root)
	if err != nil {
		return "", err
	}
	if local == "" && series == "" {
		return "", nil
	}
	return local + "+" + series, nil
}

type sigCacheEntry struct {
	sig string
	err error
}

// metaSigForFile 是扫描期间带缓存的版本，避免同一个目录重复 ReadDir。
func (s *Scanner) metaSigForFile(path string) (string, error) {
	dir := filepath.Dir(path)
	s.sigMu.Lock()
	if s.sigCache == nil {
		s.sigCache = make(map[string]sigCacheEntry)
	}
	if v, ok := s.sigCache[dir]; ok {
		s.sigMu.Unlock()
		return v.sig, v.err
	}
	s.sigMu.Unlock()

	sig, err := localMetaSigForFile(path)
	s.sigMu.Lock()
	s.sigCache[dir] = sigCacheEntry{sig: sig, err: err}
	s.sigMu.Unlock()
	return sig, err
}
