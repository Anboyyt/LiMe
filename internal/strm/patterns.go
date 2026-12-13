package strm

import (
	"regexp"
	"sort"
	"strings"
)

// 文件名里的平台/发布组写法很杂：有的用点分隔，有的用空格、连字符或方括号。
// 这里集中维护匹配规则，避免在 Parse 里堆分支。
type platformMatcher struct {
	name string
	re   *regexp.Regexp
}

// 平台名两侧必须是分隔符或字符串边界，避免把标题里的普通单词当成平台。
func platformPattern(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z])(?:` + pattern + `)(?:[^0-9A-Za-z]|$)`)
}

// 短别名（CR/NF/AMZN/iT 等）容易和标题或发布组撞车，只认原始大小写。
func platformPatternExact(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^0-9A-Za-z])(?:` + pattern + `)(?:[^0-9A-Za-z]|$)`)
}

// 顺序按“长词/高特异优先”，避免 Amazon 抢在 Amazon Prime 前面、
// HMAX 抢在 MAX 前面。短别名放最后。
var platformMatchers = []platformMatcher{
	{"MyTVSuper", platformPattern(`MyTVSuper`)},
	{"B-Global", platformPattern(`B[ ._-]*Global`)},
	{"Crunchyroll", platformPattern(`Crunchyroll`)},
	{"CATCHPLAY+", platformPattern(`CATCHPLAY\+?`)},
	{"Hami", platformPattern(`Hami(?:[ ._-]*Video)?`)},
	{"LINETV", platformPattern(`LINE[ ._-]*TV`)},
	{"AppleTV+", platformPattern(`Apple[ ._-]*TV\+?`)},
	{"Disney+", platformPattern(`Disney\+?|DisneyPlus`)},
	{"Paramount+", platformPattern(`Paramount\+?|ParamountPlus|PMSP\+?`)},
	{"MyVideo", platformPattern(`MyVideo`)},
	{"playWEB", platformPattern(`playWEB`)},
	{"Amazon Prime", platformPattern(`Amazon[ ._-]*Prime(?:[ ._-]*Video)?`)},
	{"PrimeVideo", platformPattern(`Prime[ ._-]*Video`)},
	{"Netflix", platformPattern(`Netflix`)},
	{"Amazon", platformPattern(`Amazon`)},
	{"iTunes", platformPattern(`iTunes`)},
	{"U-NEXT", platformPattern(`U[ ._-]*NEXT`)},
	{"YouTube", platformPattern(`YouTube`)},
	{"friDay", platformPattern(`FriDay|Friday`)},
	{"Bilibili", platformPattern(`Bilibili`)},
	{"TVING", platformPattern(`TVING`)},
	{"WOWOW", platformPattern(`WOWOW`)},
	{"Abema", platformPattern(`Abema`)},
	{"KKTV", platformPattern(`KKTV`)},
	{"Baha", platformPattern(`Baha`)},
	{"Hulu", platformPattern(`Hulu`)},
	{"Viu", platformPattern(`Viu`)},
	{"MAX", platformPattern(`HMAX`)},
	{"MAX", platformPattern(`HBO[ ._-]*Max`)},
	{"MAX", platformPatternExact(`MAX`)},
	{"iQIYI", platformPattern(`IQIYI`)},
	{"iQIYI", platformPatternExact(`IQ`)},
	{"Crunchyroll", platformPatternExact(`CR`)},
	{"Netflix", platformPatternExact(`NF`)},
	{"AppleTV+", platformPatternExact(`ATVP`)},
	{"Disney+", platformPatternExact(`DSNP`)},
	{"Amazon", platformPatternExact(`AMZN`)},
	{"iTunes", platformPatternExact(`iT`)},
	{"YouTube", platformPatternExact(`YT`)},
}

// 平台、压制组、生肉源、字幕组里常见的名字。
// 用来认出「[VCB-Studio]」「...AAC2.0-Amor压制组」这类不规则写法；
// 认不到时再退回文件名末尾的 -Group。
var knownReleaseGroups = []string{
	"7³ACG",
	"ADWeb",
	"ADE",
	"AnimeF@ADE",
	"AliPan",
	"Amor压制组",
	"ANK-Raws",
	"APEX",
	"Beatrice-Raws",
	"BitsTV",
	"Breeze@Sunny",
	"CtrlHD",
	"DDR",
	"Deadmau-RAWS",
	"DON",
	"EDITH",
	"EMTP-Raws",
	"EPSiLON",
	"EPiSILON",
	"Erai-raws",
	"FLUX",
	"FraMeSToR",
	"FRDS",
	"HDS",
	"dislike@HDsky",
	"HDsky",
	"HDCTV",
	"HDHIVE",
	"HDChina",
	"HDVideo",
	"HiveWeb",
	"HDSWEB",
	"iNT Team",
	"IrizaRaws",
	"Kagura",
	"LoliHouse",
	"Mo Cuishle",
	"Moozzi2",
	"MTeam",
	"MT",
	"MySilu",
	"Nest@ADWeb",
	"niizk",
	"NTb",
	"OurBits",
	"philosophy-raws",
	"Pure@HDSWEB",
	"DIY@HDSWEB",
	"yoyola@CHDBits",
	"Beans@CHDBits",
	"DreamRu@CHDBits",
	"KKYY@CHDBits",
	"Lee@CHDWEB",
	"CHD",
	"CHDBits",
	"CHDWEB",
	"RLWeb",
	"SAIO-Raws",
	"SADPANDA",
	"SGNB",
	"Skymoon-Raws",
	"Snow-Raws",
	"SPARKS",
	"SubsPlease",
	"Sunny",
	"SweetSub",
	"SWTYBLZ",
	"Suzuya-Raws",
	"tG1R0",
	"TSDM",
	"TTG",
	"U2",
	"DewDream",
	"UBits",
	"UBWEB",
	"UNTOUCHED",
	"VCB-Studio",
	"WiKi",
	"Xrip",
	"YingWEB",
	"Zero-Raws",
	"ZmWeb",
	"AI-Raws",
	"AKito秋人",
	"B站小鱼儿呼唤爱",
	"B站仮面ライダーX酱",
	"BaiduBBB",
	"hchcsen",
	"hydes",
	"mawen1250",
	"Xeon晚生",
	"一只出格君",
	"ANi",
	"APTX4869",
	"Arid",
	"Amor字幕组",
	"Breeze",
	"COKEMV",
	"DAY字幕组",
	"FSD字幕组",
	"FSD粉羽社",
	"GM-Team",
	"IMAX",
	"Kawaiika-Raws",
	"Knf",
	"MCE汉化组",
	"MingYSub",
	"NEO·QSW",
	"SilverBullet",
	"sxales",
	"VARYG",
	"WBX",
	"X酱",
	"YYQ字幕组",
	"爱恋字幕社",
	"白恋字幕组",
	"百冬练习组",
	"霸王龙压制组",
	"半糖字幕组",
	"波子汽水汉化组",
	"不当舔狗制作组",
	"擦枪字幕组",
	"澄空学园",
	"晨曦制作",
	"恶魔岛字幕组",
	"风车字幕组",
	"风之圣殿字幕组",
	"枫叶字幕组",
	"幻樱字幕组",
	"幻月字幕组",
	"幻之字幕组",
	"婚姻与健美字幕组",
	"极影字幕社",
	"极彩字幕组",
	"康复中心字幕组",
	"康复重症监护室字幕组",
	"酷漫字幕组",
	"冷番补完字幕组",
	"离谱Sub",
	"六四位元字幕組",
	"漫猫字幕社",
	"漫游字幕组",
	"咪梦字幕组",
	"喵萌奶茶屋",
	"梦蓝字幕组",
	"萌樱字幕组",
	"魔穗字幕组",
	"奶²",
	"涅槃字幕组",
	"千夏字幕组",
	"氢气烤肉架",
	"轻之国度字幕组",
	"熔岩动画",
	"S1百综字幕组",
	"生徒会字幕组",
	"霜庭云花Sub",
	"天香字幕社",
	"甜饼字幕组",
	"驯兽师联盟",
	"豌豆字幕组",
	"弯弯字幕组",
	"小玩剧字幕组",
	"星空字幕组",
	"雪飘工作室",
	"夜莺家族",
	"亿次研同好会",
	"亿万同人字幕组",
	"异域-11番小队",
	"银色子弹字幕组",
	"永恒译制",
	"悠哈璃羽字幕社",
	"圆环记录攻略组",
	"云歌字幕组",
	"织梦字幕组",
	"智械尚未危机制作",
	"诸神字幕组",
	"Prejudice-Studio",
	"AISR",
	"老K",
	"LGNB@oSpecialCN",
	"cXcY@FRDS",
	"TSG",
	"ZhuixinFan",
	"东京不够热字幕组",
	"TVBT",
	"大河字幕组",
	"MagicStar",
	"DOA",
	"TuoXie",
	"WF",
	"虹影字幕组",
	"SUBPIG",
	"应逃山猪",
	"那你来做做看啊字幕组",
	"Ne",
	"幻月&FSD字幕组",
}

var releaseGroupCanonical = func() map[string]string {
	out := make(map[string]string, len(knownReleaseGroups))
	for _, g := range knownReleaseGroups {
		out[strings.ToLower(g)] = g
	}
	return out
}()

// 一条大正则替代逐组遍历；长名字放前面，避免 ADWeb 抢在 Nest@ADWeb 前面。
// 只在连字符/下划线后的片段里找，避免把片名里的 Sunny 当成发布组。
var releaseGroupAnywhere = func() *regexp.Regexp {
	groups := append([]string(nil), knownReleaseGroups...)
	sort.SliceStable(groups, func(i, j int) bool { return len(groups[i]) > len(groups[j]) })
	parts := make([]string, len(groups))
	for i, g := range groups {
		parts[i] = regexp.QuoteMeta(g)
	}
	return regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z])(` + strings.Join(parts, "|") + `)(?:[^0-9A-Za-z]|$)`)
}()

// detectReleaseGroup 优先认已知发布组，再退回文件名末尾的 -Group。
func detectReleaseGroup(stem string) string {
	best, bestAt := "", len(stem)+1
	for i := 0; i < len(stem); i++ {
		if stem[i] != '-' && stem[i] != '_' {
			continue
		}
		loc := releaseGroupAnywhere.FindStringSubmatchIndex(stem[i+1:])
		if loc == nil {
			continue
		}
		abs := i + 1 + loc[2]
		cand := stem[i+1+loc[2] : i+1+loc[3]]
		// 多个候选时取文件里更靠前的那个；同一位置保留更长的名字。
		if abs < bestAt || (abs == bestAt && len(cand) > len(best)) {
			best, bestAt = cand, abs
		}
	}
	if best != "" {
		if g := knownGroup(best); g != "" {
			return g
		}
	}

	matches := reBracketTag.FindAllStringSubmatch(stem, -1)
	for _, loc := range matches {
		cand := loc[1]
		if cand == "" {
			cand = loc[2]
		}
		if g := knownGroup(cand); g != "" {
			return g
		}
	}
	if len(matches) > 0 {
		last := matches[len(matches)-1]
		cand := strings.TrimSpace(last[1])
		if cand == "" {
			cand = strings.TrimSpace(last[2])
		}
		if cand != "" && !isTechnicalTag(cand) {
			return cand
		}
	}
	if loc := reGroupTail.FindStringSubmatchIndex(stem); loc != nil {
		cand := stem[loc[2]:loc[3]]
		if hasTechnicalMarker(stem[:loc[0]]) && !isTechnicalTag(cand) {
			return cand
		}
	}
	return ""
}

var (
	reBracketTag = regexp.MustCompile(`\[([^\[\]]+)\]|【([^【】]+)】`)
	reGroupTail  = regexp.MustCompile(`-([A-Za-z0-9]+)$`)
)

func knownGroup(cand string) string {
	cand = strings.TrimSpace(strings.Trim(cand, "[]【】()（）"))
	if cand == "" {
		return ""
	}
	return releaseGroupCanonical[strings.ToLower(cand)]
}

func hasTechnicalMarker(s string) bool {
	return reRes.MatchString(s) || reSource.MatchString(s) || reCodec.MatchString(s) ||
		reAudio.MatchString(s) || reRange.MatchString(s) || reFPS.MatchString(s) ||
		reBitDepth.MatchString(s) || reYear.MatchString(s)
}

func isTechnicalTag(s string) bool {
	ls := strings.ToLower(strings.TrimSpace(s))
	if ls == "" {
		return true
	}
	switch {
	case reRes.MatchString(ls), reSource.MatchString(ls), reCodec.MatchString(ls),
		reAudio.MatchString(ls), reRange.MatchString(ls), reFPS.MatchString(ls),
		reBitDepth.MatchString(ls):
		return true
	}
	switch ls {
	case "中文字幕", "内封字幕", "简繁字幕", "简中", "繁中", "字幕", "国语", "粤语", "日语",
		"双语", "中英字幕", "特效字幕":
		return true
	}
	return false
}
