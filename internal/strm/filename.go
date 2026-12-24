package strm

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Metadata 是从媒体文件名推断出的信息。
// 解析失败不是错误：字段留空即可，不影响播放。
type Metadata struct {
	Title string
	Year  int
	// YearFromDir 表示年份来自裸年份目录（<分类>/2024/xxx.strm），
	// 不是标题目录里的 (YYYY)。它只适合做展示年份，不参与剧集归并：
	// 同一部剧的集数可能发布在不同年份的目录里。
	YearFromDir bool
	Season      int
	// SeasonExplicit 为 true 表示季号来自 Season 目录或 SxxExx 文件名；
	// 为 false 时季号只是默认值，扫描器会把它归到第 1 季。
	SeasonExplicit bool
	Episode        int
	IsEpisode      bool
	Resolution     string
	Width          int
	Height         int
	VideoCodec     string
	AudioCodec     string
	AudioLang      string // ISO 639-2，如 chi/yue/jpn
	AudioLangName  string // 展示名，如 国语/粤语
	Channels       int
	BitDepth       int
	FrameRate      float64
	VideoRange     string
	Source         string
	Platform       string // 发布平台，如 MyTVSuper / Tencent / Netflix
	ReleaseGroup   string
	Container      string
	TmdbID         string
	// Part 是分盘序号：同一部片被切成 cd1/cd2/… 时，标题要剥掉后缀，
	// 只把序号留在片源名里，否则条目名会变成 "FC2-4972410-cd2"。
	Part int
}

var (
	reSeasonEp  = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(?:S(\d{1,2})E(\d{1,4}))(?:[.\s_\-]|$)`)
	reSeasonEp2 = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(\d{1,2})x(\d{1,4})(?:[.\s_\-]|$)`)
	reChineseEp = regexp.MustCompile(`第(\d{1,4})[集话話]`)
	reYear      = regexp.MustCompile(`(?:^|[.\s_\-\(\[])((?:19|20)\d{2})(?:[.\s_\)\]]|$)`)
	reRes       = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(2160p|1080p|720p|480p|4k|8k)(?:[.\s_\-]|$)`)
	reCodec     = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(H\.?264|H\.?265|HEVC|x264|x265|AV1|VP9)(?:[.\s_\-]|$)`)
	// 顺序有讲究：DDP 在 DD 前，E-AC3 在 AC3 前，LPCM 在 PCM 前。
	// 前缀限制避免把标题里的字母误当编码。
	reAudio    = regexp.MustCompile(`(?i)(?:^|[.\s_\-\[\(])(DDP[\d.]*|DD\+[\d.]*|E-?AC3|AC3|DD[\d.]*|AAC[\d.]*|DTS(?:[.\s-]?(?:HD(?:[.\s-]?MA)?|X))?|TrueHD[\d.]*|FLAC|OPUS[\d.]*|MP3|LPCM|PCM)`)
	reBitDepth = regexp.MustCompile(`(?i)(\d{1,2})\s?bit`)
	reFPS      = regexp.MustCompile(`(?i)(\d{1,3}(?:\.\d+)?)\s?fps`)
	reRange    = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(SDR|HDR10\+|HDR10|HDR|DoVi|DV)(?:[.\s_\-]|$)`)
	reSource   = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(WEB-?DL|WEBRip|BluRay|BDRip|HDTV|Remux|WEB)(?:[.\s_\-]|$)`)
	// 分盘后缀，只认结尾：-cd1 / -cd-2 / _CD3 / .cd4。
	rePart = regexp.MustCompile(`(?i)[-_.\s]cd[-_.\s]?(\d{1,2})$`)
	// 番号：整个名字以「字母前缀-数字」开头，后面可以跟 -C / .1080p 等后缀。
	// 前缀允许带数字（FC2），数字 2–7 位；四位年份会在 codeFrom 里排除。
	reCode = regexp.MustCompile(`(?i)^([a-z]{2,6}\d{0,2})[-_](\d{2,7})(?:[-_. ].*)?$`)
	// 声道：DDP5.1 → 6。解析每个来源都会调用，不能每次 regexp.MustCompile。
	reChannels = regexp.MustCompile(`(\d)\.(\d)`)
	// 标题清洗用的分隔符替换。strings.Replacer 首次 Replace 才构建内部表，
	// 每次调用新建会让每个文件的解析多花约 1ms。
	titleReplacer = strings.NewReplacer("_", " ", ".", " ")
)

// mediaExts 是可以安全当作容器扩展名去掉的后缀。
// 不在这个集合里的点分后缀（例如 S01E01）会被当成标题/季集信息保留。
var mediaExts = map[string]bool{
	"mkv": true, "mp4": true, "m4v": true, "avi": true, "mov": true,
	"wmv": true, "flv": true, "webm": true, "ts": true, "m2ts": true,
	"mpg": true, "mpeg": true, "rmvb": true, "rm": true, "iso": true,
	"strm": true,
}

// Code 从文件名或所在目录提取番号，返回归一化的大写形式
// （SONE-266 / FC2-4972410 / MIRD-275）。普通片名返回空串。
// 只认「整个名字以番号开头」，避免把 "Some-Movie-1999" 这类当成番号。
func Code(name string) string {
	base := filepath.Base(name)
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	if code := codeFrom(base); code != "" {
		return code
	}
	// 文件名不是番号时看父目录：道具/演员/SONE-266/xxx.mp4。
	dir := filepath.Base(filepath.Dir(name))
	if dir != "." && dir != "/" {
		return codeFrom(dir)
	}
	return ""
}

func codeFrom(s string) string {
	s = strings.TrimSpace(s)
	if loc := rePart.FindStringSubmatchIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	loc := reCode.FindStringSubmatch(s)
	if loc == nil {
		return ""
	}
	// 四位且落在 1900–2099 的当成年份，不是番号。
	if n := atoiSafe(loc[2]); len(loc[2]) == 4 && n >= 1900 && n <= 2099 {
		return ""
	}
	return strings.ToUpper(loc[1]) + "-" + loc[2]
}

// PartOf 返回文件名里的分盘序号（cd1/cd2…），没有则返回 0。
func PartOf(name string) int {
	base := filepath.Base(name)
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	if loc := rePart.FindStringSubmatch(base); loc != nil {
		return atoiSafe(loc[1])
	}
	return 0
}

// Parse 解析文件名。输入可以是完整路径或纯文件名。
func Parse(name string) Metadata {
	var m Metadata

	base := filepath.Base(name)
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(base), "."))
	// 只有真正像容器扩展名时才去掉最后一段。否则 "剧名.S01E01" 会把
	// S01E01 当成扩展名，季集识别直接失败。
	if !mediaExts[ext] {
		ext = ""
	}
	m.Container = ext

	stem := base
	if ext != "" {
		stem = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if stem == "" {
		stem = base
	}

	// 分盘后缀先剥掉：同一部片的 cd1/cd2 共用一个条目，标题里不该带
	// "-cd2"。序号留给片源名区分。
	if loc := rePart.FindStringSubmatchIndex(stem); loc != nil {
		m.Part = atoiSafe(stem[loc[2]:loc[3]])
		stem = stem[:loc[0]]
	}

	// 标题切点：优先 SxxExx，其次年份，最后技术标记。
	cut := len(stem)
	lower := func(i int) {
		if i >= 0 && i < cut {
			cut = i
		}
	}

	if loc := reSeasonEp.FindStringSubmatchIndex(stem); loc != nil {
		m.Season = atoiSafe(stem[loc[2]:loc[3]])
		m.SeasonExplicit = true
		m.Episode = atoiSafe(stem[loc[4]:loc[5]])
		m.IsEpisode = true
		lower(loc[0])
	} else if loc := reSeasonEp2.FindStringSubmatchIndex(stem); loc != nil {
		m.Season = atoiSafe(stem[loc[2]:loc[3]])
		m.SeasonExplicit = true
		m.Episode = atoiSafe(stem[loc[4]:loc[5]])
		m.IsEpisode = true
		lower(loc[0])
	} else if loc := reChineseEp.FindStringSubmatchIndex(stem); loc != nil {
		m.Episode = atoiSafe(stem[loc[2]:loc[3]])
		m.IsEpisode = true
		lower(loc[0])
	}

	if loc := reYear.FindStringSubmatchIndex(stem); loc != nil && loc[0] < cut {
		m.Year = atoiSafe(stem[loc[2]:loc[3]])
		lower(loc[0])
	}

	// 没有任何结构标记时，退到技术标记处截断。
	if cut == len(stem) {
		for _, re := range []*regexp.Regexp{reRes, reSource, reCodec} {
			if loc := re.FindStringIndex(stem); loc != nil {
				lower(loc[0])
			}
		}
	}

	// 网盘侧会给超长/改名文件追加 _83b8d1ba 这类唯一后缀，先剥掉再清洗标题。
	title := cleanTitle(reUniqSuffix.ReplaceAllString(stem[:cut], ""))
	if title == "" {
		title = cleanTitle(reUniqSuffix.ReplaceAllString(stem, ""))
	}
	m.Title = title

	// ---- 技术字段：在整个 stem 上匹配 ----

	if loc := reRes.FindStringSubmatch(stem); loc != nil {
		m.Resolution = strings.ToLower(loc[1])
		m.Width, m.Height = resolutionSize(m.Resolution)
	}

	if loc := reCodec.FindStringSubmatch(stem); loc != nil {
		m.VideoCodec = normalizeCodec(loc[1])
	}

	if loc := reAudio.FindStringSubmatchIndex(stem); loc != nil {
		m.AudioCodec, m.Channels = normalizeAudio(stem[loc[2]:loc[3]])
		if m.Channels == 0 {
			// 声道可能写在下一个 token 里，例如 AC3.5.1
			tail := stem[loc[1]:min(len(stem), loc[1]+12)]
			m.Channels = parseChannels(tail)
		}
	}

	if loc := reBitDepth.FindStringSubmatch(stem); loc != nil {
		m.BitDepth = atoiSafe(loc[1])
	}

	if loc := reFPS.FindStringSubmatch(stem); loc != nil {
		m.FrameRate, _ = strconv.ParseFloat(loc[1], 64)
	}

	if loc := reRange.FindStringSubmatch(stem); loc != nil {
		m.VideoRange = normalizeRange(loc[1])
	}

	if loc := reSource.FindStringSubmatch(stem); loc != nil {
		m.Source = strings.ToUpper(loc[1])
	}

	m.ReleaseGroup = detectReleaseGroup(stem)
	m.Platform = detectPlatform(stem)
	m.AudioLang, m.AudioLangName = detectAudioLang(stem)

	return m
}

// 常见流媒体平台。按 token 匹配，避免把标题里的普通单词当成平台。
var platformNames = []string{
	"MyTVSuper", "MyTV", "TVBAnywhere", "TVB", "ViuTV", "HOYTV",
	"Tencent", "TencentVideo", "QQVideo", "iQIYI", "Youku", "MangoTV",
	"Netflix", "Disney+", "DisneyPlus", "DSNP", "Amazon", "AMZN", "PrimeVideo",
	"AppleTV+", "AppleTV", "ATVP",
	"Viu", "WeTV", "Bilibili", "Baha", "KKTV", "HamiVideo", "HBO", "HMAX",
	"Peacock", "Hulu", "Crunchyroll", "ABEMA", "U-NEXT", "NHK", "KBS", "SBS",
	"MBC", "JTBC", "tvN", "WOWOW", "FOD", "TVer", "Lemino", "DMM", "RakutenTV",
	"MyVideo", "friDay", "Viki", "CATCHPLAY+", "CATCHPLAY", "iTunes", "GooglePlay",
	"Paramount+", "ParamountPlus", "SHOWTIME", "Starz", "NOWTV", "NowE",
	"CCTV",
}

// detectPlatform 在整个文件名上找已知平台 token。
// 返回空串表示识别不到，通知里直接省略这一行。
func detectPlatform(stem string) string {
	// 先走高特异规则，支持 B-Global、Hami Video、Amazon Prime 这类多词平台。
	// 每条正则前先用字面量做子串预筛：绝大多数文件名不含平台名，跳过 40 条
	// 正则能省掉解析里最大的 CPU 开销（1000 集首次打开约 0.2–0.5s）。
	lower := ""
	for _, m := range platformMatchers {
		if m.hint != "" {
			if m.exact {
				if !strings.Contains(stem, m.hint) {
					continue
				}
			} else {
				if lower == "" {
					lower = strings.ToLower(stem)
				}
				if !strings.Contains(lower, m.hint) {
					continue
				}
			}
		}
		if m.re.MatchString(stem) {
			return m.name
		}
	}
	// 再走原有的单 token 匹配，覆盖规则表里没列出的平台。
	tokens := strings.FieldsFunc(stem, func(r rune) bool {
		switch r {
		case '.', ' ', '_', '-', '[', ']', '(', ')':
			return true
		}
		return false
	})
	for _, token := range tokens {
		if name, ok := platformTokenLookup[normalizePlatformToken(token)]; ok {
			return name
		}
	}
	return ""
}

// platformTokenLookup 预先算好平台名归一化后的查表；以前是 token × 平台
// 双层循环（每层还新建 Replacer），一集列表解析 500 个文件名能烧掉近 1 秒 CPU。
var platformTokenLookup = func() map[string]string {
	out := make(map[string]string, len(platformNames))
	for _, name := range platformNames {
		norm := normalizePlatformToken(name)
		if _, exists := out[norm]; !exists {
			out[norm] = name
		}
	}
	return out
}()

func normalizePlatformToken(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '+', '-', ' ', '.':
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// detectAudioLang 从文件名里的常见标记推断音轨语言。
// 只认明确的关键词，避免把普通英文单词误判成语言代码。
func detectAudioLang(s string) (string, string) {
	ls := strings.ToLower(s)
	cases := []struct {
		keys []string
		code string
		name string
	}{
		{[]string{"国配", "国语", "普通话", "mandarin"}, "chi", "国语"},
		{[]string{"粤语", "粤配", "cantonese"}, "yue", "粤语"},
		{[]string{"日语", "日配", "japanese"}, "jpn", "日语"},
		{[]string{"韩语", "韩配", "korean"}, "kor", "韩语"},
		{[]string{"英语", "英文", "english"}, "eng", "英语"},
	}
	for _, c := range cases {
		for _, k := range c.keys {
			if strings.Contains(ls, k) {
				return c.code, c.name
			}
		}
	}
	return "", ""
}

func atoiSafe(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}

// reLeadTag 匹配标题开头的发布组/厂牌标记，例如 "[DISCOVERY×Milky] "。
var reLeadTag = regexp.MustCompile(`^(?:\[[^\]]*\]|【[^】]*】)\s*`)

func cleanTitle(s string) string {
	s = titleReplacer.Replace(s)
	for {
		t := reLeadTag.ReplaceAllString(s, "")
		if t == s {
			break
		}
		s = t
	}
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimFunc(s, func(r rune) bool {
		return strings.ContainsRune(" [](){}《》·【】", r)
	})
}

func resolutionSize(res string) (int, int) {
	switch res {
	case "8k":
		return 7680, 4320
	case "2160p", "4k":
		return 3840, 2160
	case "1080p":
		return 1920, 1080
	case "720p":
		return 1280, 720
	case "480p":
		return 854, 480
	}
	return 0, 0
}

func normalizeCodec(raw string) string {
	switch strings.ToLower(strings.ReplaceAll(raw, ".", "")) {
	case "h264", "x264", "avc":
		return "h264"
	case "h265", "x265", "hevc":
		return "hevc"
	case "av1":
		return "av1"
	case "vp9":
		return "vp9"
	}
	return strings.ToLower(raw)
}

func normalizeAudio(raw string) (string, int) {
	upper := strings.ToUpper(raw)
	channels := parseChannels(upper)

	switch {
	case strings.HasPrefix(upper, "DDP"), strings.HasPrefix(upper, "DD+"),
		strings.HasPrefix(upper, "EAC3"), strings.HasPrefix(upper, "E-AC3"):
		return "eac3", channels
	case strings.HasPrefix(upper, "AC3"):
		return "ac3", channels
	case strings.HasPrefix(upper, "DD"):
		// 纯 DD 就是 Dolby Digital（AC3）
		return "ac3", channels
	case strings.HasPrefix(upper, "AAC"):
		return "aac", channels
	case strings.HasPrefix(upper, "DTS"):
		return "dts", channels
	case strings.HasPrefix(upper, "TRUEHD"):
		return "truehd", channels
	case strings.HasPrefix(upper, "FLAC"):
		return "flac", channels
	case strings.HasPrefix(upper, "OPUS"):
		return "opus", channels
	case strings.HasPrefix(upper, "MP3"):
		return "mp3", channels
	case strings.HasPrefix(upper, "LPCM"), strings.HasPrefix(upper, "PCM"):
		return "pcm", channels
	}
	return strings.ToLower(raw), channels
}

// parseChannels 从 "DDP5.1" 这类串里取声道数：5.1 -> 6，2.0 -> 2。
func parseChannels(s string) int {
	loc := reChannels.FindStringSubmatch(s)
	if loc == nil {
		return 0
	}
	front, _ := strconv.Atoi(loc[1])
	back, _ := strconv.Atoi(loc[2])
	if back > 0 {
		return front + 1
	}
	return front
}

func normalizeRange(raw string) string {
	switch strings.ToUpper(raw) {
	case "SDR":
		return "SDR"
	case "DOVI", "DV":
		// 保留杜比视界，版本列表要显示 DV
		return "DoVi"
	case "HDR":
		return "HDR"
	case "HDR10":
		return "HDR10"
	case "HDR10+":
		return "HDR10+"
	}
	return raw
}
