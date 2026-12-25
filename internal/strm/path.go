package strm

import (
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// 兼容 {tmdb-123} 和 {tmdbid-123} 两种目录标记（不同刮削工具写法不同）。
	reTmdbInPath   = regexp.MustCompile(`\{tmdb(?:id)?-(\d+)\}`)
	reFolderParent = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)\s*(?:\{tmdb(?:id)?-\d+\})?\s*$`)
	reSeasonFolder = regexp.MustCompile(`(?i)^season\s*(\d+)`)
	// 资源站常见的整季目录名：Show.S02.2021.Complete.1080p...
	// 只认被分隔符包住的独立 Sxx，不能匹配 S02E01 里的 S02。
	reSeasonToken = regexp.MustCompile(`(?i)(?:^|[.\s_\-])S(\d{1,2})(?:[.\s_\-]|$)`)
	// 命名工具给超长/改名目录追加的唯一后缀，例如
	// 「被放逐的…第二人生。_83b8d1ba」。只认结尾、且必须以下划线分隔，
	// 避免误伤 Cry_Wolf 这类合法片名。
	reUniqSuffix = regexp.MustCompile(`_[0-9a-f]{8}[._\-\s]*$`)
	// 特别篇目录必须显式识别，否则会被当成“没有季信息”而归到第 1 季。
	// 允许后面跟版本后缀，例如 "Specials - 1080p"。
	reSpecialFolder = regexp.MustCompile(`(?i)^(?:specials?|sp|特别篇|特别节目)(?:[\s._\-].*)?$`)
	// 裸年份目录：<分类>/2024/xxx.strm。只认整段就是四位的目录，
	// "1969-1989"、"2024年新番" 这类不参与。
	reBareYear = regexp.MustCompile(`^(?:19|20)\d{2}$`)
)

// ParsePath 从相对路径的目录名推断标题、年份、TMDB ID、季号。
// 目录命名形如：逐爱天堂 Angel (2007) {tmdb-11801}/... - 1080p .../file.strm
// 返回 ok=false 表示目录结构不符合预期，调用方应退回文件名解析。
func ParsePath(relPath string) (Metadata, bool) {
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	if len(parts) < 2 {
		return Metadata{}, false
	}

	var m Metadata
	found := false

	// 目录部分（最后一段是文件名）
	for _, part := range parts[:len(parts)-1] {
		titlePart := false
		if !found {
			if loc := reTmdbInPath.FindStringSubmatch(part); loc != nil {
				m.TmdbID = loc[1]
			}
			if loc := reFolderParent.FindStringSubmatch(part); loc != nil {
				// 目录名里的 _83b8d1ba 是网盘侧的唯一后缀，不是标题的一部分。
				if title := reUniqSuffix.ReplaceAllString(strings.TrimSpace(loc[1]), ""); title != "" {
					m.Title = title
					m.Year = atoiSafe(loc[2])
					if m.TmdbID == "" {
						if g := reTmdbInPath.FindStringSubmatch(part); g != nil {
							m.TmdbID = g[1]
						}
					}
					found = true
					titlePart = true
				}
			}
		}
		if !m.SeasonExplicit {
			if loc := reSeasonFolder.FindStringSubmatch(part); loc != nil {
				m.Season = atoiSafe(loc[1])
				m.SeasonExplicit = true
			} else if reSpecialFolder.MatchString(strings.TrimSpace(part)) {
				m.Season = 0
				m.SeasonExplicit = true
			} else if !titlePart {
				// 标题目录本身可能带 Sxx（极端片名），不再对它做季目录识别。
				if loc := reSeasonToken.FindStringSubmatch(part); loc != nil {
					m.Season = atoiSafe(loc[1])
					m.SeasonExplicit = true
				}
			}
		}
	}

	// 没有 <标题 (年份)> 目录时，退一步识别裸年份目录（扁平仓库常见），
	// 只用于补齐展示年份。标记 YearFromDir，剧集归并不使用它——
	// 同一部剧的集数可能发布在不同年份的目录里。
	if m.Year == 0 {
		for _, part := range parts[:len(parts)-1] {
			if part = strings.TrimSpace(part); reBareYear.MatchString(part) {
				m.Year = atoiSafe(part)
				m.YearFromDir = true
			}
		}
	}

	if !found && !m.SeasonExplicit && m.Season == 0 && m.Year == 0 {
		return m, m.TmdbID != ""
	}
	return m, found || m.SeasonExplicit || m.Season > 0 || m.Year > 0
}

// TmdbID 从任意字符串中提取 {tmdb-xxx} / {tmdbid-xxx}。
func TmdbID(s string) string {
	if loc := reTmdbInPath.FindStringSubmatch(s); loc != nil {
		return loc[1]
	}
	return ""
}
