package probe

import (
	"net/url"
	"regexp"
	"strings"
)

var urlInText = regexp.MustCompile(`https?://[^\s"']+`)

// ffprobeErrText 把 ffprobe stderr 压成一行可诊断文本：
//  1. 优先保留 "Server returned 404"：URL 本身有 200 多字符，
//     直接截断会把最重要的状态码切掉；
//  2. URL 去掉 query/fragment —— pickcode/sha1 是播放凭证，不能进日志；
//  3. 最后截到 200 字。
func ffprobeErrText(stderr string) string {
	line := ""
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.Contains(l, "Server returned") {
			line = l
			break
		}
		if line == "" {
			line = l
		}
	}
	if i := strings.Index(line, "Server returned"); i >= 0 {
		line = line[i:]
	}
	line = urlInText.ReplaceAllStringFunc(line, sanitizeErrURL)
	return truncateText(line, 200)
}

// sanitizeErrURL 只保留协议、主机和路径；query 里可能带 pickcode/sha1。
func sanitizeErrURL(raw string) string {
	raw = strings.TrimRight(raw, `.,;:)]}`)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "[url]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
