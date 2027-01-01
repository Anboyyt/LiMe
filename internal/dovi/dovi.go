// Package dovi 识别文件名/版本名里的杜比视界（Dolby Vision）线索。
//
// ffprobe 的 DOVI configuration record 是权威来源，但不少 MKV 或旧版
// ffprobe 拿不到这条记录，这时文件名里的 DoVi / DV / P5 是唯一能判断
// “这是杜比视界、兼容层是什么”的依据。这里只做保守识别，拿不准就不猜。
package dovi

import (
	"regexp"
	"strconv"
	"strings"
)

// Hint 是从文件名/版本名推断出的杜比视界线索。
type Hint struct {
	// DoVi 表示名字里明确带杜比视界标记（DoVi / DV / Dolby Vision / 杜比视界）。
	DoVi bool
	// Profile 是名字里明确写出的杜比视界 profile（5/7/8/10 等），0 表示没写。
	// 只接受能对应到兼容层语义的写法，例如 P8 不带小数时保持 0。
	Profile int
	// Compat 是 DOVI 兼容层 ID（1=HDR10，2=SDR，4=HLG），0 表示未写。
	Compat int
}

var (
	// 独立词匹配：前后必须是分隔符/边界，避免把 DVD、ADVENTURE 当成 DV。
	reDoVi = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:dovi|dv|dolby[\s._-]*vision)(?:[^a-z0-9]|$)|杜比视界`)
	// P5 / P8.1 / P7 / Profile 5 / Profile 8.1。p 前不能是字母数字，避免 1080p 被误判。
	reProfile = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:p|profile[\s._-]*)(\d{1,2})(?:\.(\d))?(?:[^a-z0-9]|$)`)
)

// ParseNameHint 依次从片源文件名、版本名等文本里提取杜比视界线索。
// 多个名字合并：任一命中 DoVi 即视为 DoVi；profile 取第一个明确写出的。
func ParseNameHint(names ...string) Hint {
	var h Hint
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || !reDoVi.MatchString(name) {
			continue
		}
		h.DoVi = true
		if h.Profile > 0 {
			continue
		}
		if m := reProfile.FindStringSubmatch(name); len(m) >= 2 {
			if p, c, ok := normalizeProfile(m[1], m[2]); ok {
				h.Profile, h.Compat = p, c
			}
		}
	}
	return h
}

func normalizeProfile(rawProfile, rawCompat string) (int, int, bool) {
	p, err := strconv.Atoi(rawProfile)
	if err != nil {
		return 0, 0, false
	}
	compat := 0
	if rawCompat != "" {
		compat, _ = strconv.Atoi(rawCompat)
	}
	switch p {
	case 4, 5, 7, 9:
		// 这些 profile 没有独立的兼容层区分；小数点后缀不是兼容层，忽略。
		return p, 0, true
	case 8:
		// 8 必须带兼容层才有意义：8.1 HDR10 / 8.2 SDR / 8.4 HLG；
		// 只写 P8 时无法判断兼容层，宁可不猜 profile。
		switch compat {
		case 1, 2, 4:
			return 8, compat, true
		}
		return 0, 0, false
	case 10:
		switch compat {
		case 0, 1, 2, 4:
			return 10, compat, true
		}
		return 0, 0, false
	}
	return 0, 0, false
}

// KnownProfile 判断 profile 是否是 Jellyfin/Emby 能识别的杜比视界 profile。
func KnownProfile(p int) bool {
	switch p {
	case 4, 5, 7, 8, 9, 10:
		return true
	}
	return false
}

// Title 按 Jellyfin 的 VideoDoViTitle 格式生成标题；
// profile <= 0 时退化为 "Dolby Vision"（供只读标题的客户端显示）。
func Title(profile, compat int) string {
	if profile <= 0 {
		return "Dolby Vision"
	}
	title := "Dolby Vision Profile " + strconv.Itoa(profile)
	if compat > 0 {
		title += "." + strconv.Itoa(compat)
	}
	switch compat {
	case 1, 6:
		return title + " (HDR10)"
	case 2:
		return title + " (SDR)"
	case 4:
		return title + " (HLG)"
	}
	return title
}

// IsDoViRange 判断 VideoRange 字段表示的是不是杜比视界。
func IsDoViRange(videoRange string) bool {
	switch strings.ToUpper(strings.TrimSpace(videoRange)) {
	case "DOVI", "DV", "DOLBY VISION":
		return true
	}
	return strings.Contains(strings.ToUpper(videoRange), "DOVI") || strings.Contains(videoRange, "杜比")
}
