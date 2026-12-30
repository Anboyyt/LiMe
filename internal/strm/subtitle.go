package strm

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Subtitle 是 STRM 同目录下的外挂字幕。
type Subtitle struct {
	Path     string
	Format   string // srt / ass / ssa / vtt
	Title    string
	Language string // ISO 639-2：chi / eng / jpn / kor
}

var subtitleExts = map[string]bool{
	".srt": true,
	".ass": true,
	".ssa": true,
	".vtt": true,
}

// 目录扫描结果短缓存：列表一页可能带几十上百个片源，同一季目录只读一次；
// 外挂字幕仍按需扫描，新增/删除字幕最多延迟一个 TTL 生效。
const (
	subtitleDirCacheTTL = 60 * time.Second
	subtitleDirCacheMax = 512
)

// subtitleReadDir 抽成变量方便测试统计目录读取次数。
var subtitleReadDir = os.ReadDir

type subtitleDirEntry struct {
	path   string // 完整路径
	stem   string // 去掉扩展名的文件名
	format string // srt / ass / ssa / vtt
}

type subtitleDirCacheEntry struct {
	entries []subtitleDirEntry
	at      time.Time
}

var (
	subtitleDirMu    sync.Mutex
	subtitleDirCache = make(map[string]subtitleDirCacheEntry)
)

// FindSubtitles 查找与 STRM 同名的外挂字幕。
// 支持：
//
//	movie.strm + movie.ass
//	movie.strm + movie.chs.srt
//	movie.strm + movie.zh-CN.vtt
func FindSubtitles(strmPath string) []Subtitle {
	if strmPath == "" {
		return nil
	}
	return matchSubtitles(readSubtitleDir(filepath.Dir(strmPath)), strmPath)
}

// readSubtitleDir 返回目录下所有字幕文件；同一目录在 TTL 内复用上次扫描
// 结果。读取失败不缓存，目录暂时不可用时下次请求仍会重试。
func readSubtitleDir(dir string) []subtitleDirEntry {
	now := time.Now()
	subtitleDirMu.Lock()
	if e, ok := subtitleDirCache[dir]; ok {
		if now.Sub(e.at) <= subtitleDirCacheTTL {
			subtitleDirMu.Unlock()
			return e.entries
		}
		delete(subtitleDirCache, dir)
	}
	subtitleDirMu.Unlock()

	entries, err := listSubtitleDir(dir)
	if err != nil {
		return nil
	}

	subtitleDirMu.Lock()
	if len(subtitleDirCache) >= subtitleDirCacheMax {
		for k, v := range subtitleDirCache {
			if now.Sub(v.at) > subtitleDirCacheTTL {
				delete(subtitleDirCache, k)
			}
		}
		if len(subtitleDirCache) >= subtitleDirCacheMax {
			// 极端情况下直接清空，比无限增长安全。
			subtitleDirCache = make(map[string]subtitleDirCacheEntry)
		}
	}
	subtitleDirCache[dir] = subtitleDirCacheEntry{entries: entries, at: now}
	subtitleDirMu.Unlock()
	return entries
}

func listSubtitleDir(dir string) ([]subtitleDirEntry, error) {
	dirEntries, err := subtitleReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]subtitleDirEntry, 0, 4)
	for _, e := range dirEntries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !subtitleExts[ext] {
			continue
		}
		out = append(out, subtitleDirEntry{
			path:   filepath.Join(dir, name),
			stem:   strings.TrimSuffix(name, filepath.Ext(name)),
			format: strings.TrimPrefix(ext, "."),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

func matchSubtitles(entries []subtitleDirEntry, strmPath string) []Subtitle {
	if len(entries) == 0 {
		return nil
	}
	base := filepath.Base(strmPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))

	out := make([]Subtitle, 0, 2)
	for _, e := range entries {
		if e.stem != stem && !strings.HasPrefix(e.stem, stem+".") {
			continue
		}
		suffix := strings.TrimPrefix(strings.TrimPrefix(e.stem, stem), ".")
		lang, title := subtitleMeta(suffix, stem)
		out = append(out, Subtitle{
			Path:     e.path,
			Format:   e.format,
			Title:    title,
			Language: lang,
		})
	}
	return out
}

func subtitleMeta(suffix, stem string) (lang, title string) {
	low := strings.ToLower(suffix)
	switch {
	case containsAny(low, "chs", "zh-cn", "zh_cn", "sc", "简体", "简中"):
		lang = "chi"
	case containsAny(low, "cht", "zh-tw", "zh_tw", "tc", "繁体", "繁中"):
		lang = "chi"
	case containsAny(low, "eng", "english", "en"):
		lang = "eng"
	case containsAny(low, "jpn", "japanese", "ja", "日文", "日语"):
		lang = "jpn"
	case containsAny(low, "kor", "korean", "ko", "韩文", "韩语"):
		lang = "kor"
	}

	// 没有语言后缀时，从完整文件名猜一下。
	// 有后缀（如 004.fre）但识别不出语言时，不能拿整部片名兜底：
	// 片名里常带“中文字幕”，会把法语/德语轨道全误标成中文。
	if lang == "" && suffix == "" {
		lowStem := strings.ToLower(stem)
		switch {
		case containsAny(lowStem, "中文字幕", "中文", "chs", "cht", "简体", "繁体"):
			lang = "chi"
		case containsAny(lowStem, "english", "eng"):
			lang = "eng"
		case containsAny(lowStem, "日本語", "日语", "jpn"):
			lang = "jpn"
		}
	}

	title = suffix
	if title == "" {
		switch lang {
		case "chi":
			title = "中文字幕"
		case "eng":
			title = "English"
		case "jpn":
			title = "日本語"
		case "kor":
			title = "한국어"
		default:
			title = "字幕"
		}
	}
	return lang, title
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
