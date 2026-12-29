package strm

import "testing"

func TestParsePathBareYearFlag(t *testing.T) {
	m, ok := ParsePath("2024/某番 第01话.strm")
	if !ok || m.Year != 2024 || !m.YearFromDir {
		t.Fatalf("bare year: ok=%v year=%d fromDir=%v", ok, m.Year, m.YearFromDir)
	}
	m2, _ := ParsePath("某番 (2020) {tmdb-1}/Season 1/x.strm")
	if m2.Year != 2020 || m2.YearFromDir {
		t.Fatalf("title folder year should not be YearFromDir: %+v", m2)
	}
}

func TestParsePath(t *testing.T) {
	cases := []struct {
		name       string
		rel        string
		wantOK     bool
		wantTitle  string
		wantYear   int
		wantSeason int
		wantTmdb   string
	}{
		{
			name:      "电影目录",
			rel:       "逐爱天堂 Angel (2007) {tmdb-11801}/逐爱天堂 Angel (2007) {tmdb-11801} - 1080p 25fps SDR AAC2.0/逐爱天堂.Angel.2007.1080p.25fps.SDR.H.265.8bit.AAC2.0.strm",
			wantOK:    true,
			wantTitle: "逐爱天堂 Angel",
			wantYear:  2007,
			wantTmdb:  "11801",
		},
		{
			name:       "剧集目录带季",
			rel:        "二炮手 (2014) {tmdb-95750}/Season 1 - 1080p SDR/二炮手.2014.S01E03.1080p.25fps.SDR.H.264.8bit.AAC2.0.strm",
			wantOK:     true,
			wantTitle:  "二炮手",
			wantYear:   2014,
			wantSeason: 1,
			wantTmdb:   "95750",
		},
		{
			name:       "多季",
			rel:        "汪汪的太空任务 Dogs in Space (2021) {tmdb-136752}/Season 2 - 1080p HDR10/x.strm",
			wantOK:     true,
			wantTitle:  "汪汪的太空任务 Dogs in Space",
			wantYear:   2021,
			wantSeason: 2,
			wantTmdb:   "136752",
		},
		{
			// 网盘侧对超长目录名截断后追加 _8位hex 唯一后缀，不能进标题。
			name:       "目录名带唯一后缀",
			rel:        "被放逐的作弊赋予魔术师享受随心所欲的第二人生。_83b8d1ba (2026) {tmdb-313346}/Season 1 - 1080p WEB-DL SDR/x.2026.S01E01.1080p.strm",
			wantOK:     true,
			wantTitle:  "被放逐的作弊赋予魔术师享受随心所欲的第二人生。",
			wantYear:   2026,
			wantSeason: 1,
			wantTmdb:   "313346",
		},
		{
			// 合法片名里的下划线要保留，只剥结尾的 hash。
			name:      "合法下划线片名",
			rel:       "豺狼计划 Cry_Wolf (2005) {tmdb-10012}/Cry_Wolf.2005.1080p.strm",
			wantOK:    true,
			wantTitle: "豺狼计划 Cry_Wolf",
			wantYear:  2005,
			wantTmdb:  "10012",
		},
		{
			name:     "裸年份目录",
			rel:      "2024/某番 第01话.strm",
			wantOK:   true,
			wantYear: 2024,
		},
		{
			name:      "年份区间目录不识别",
			rel:       "1969-1989/file.strm",
			wantOK:    false,
			wantTitle: "",
		},
		{
			name:      "无规整目录",
			rel:       "杂项目录/file.strm",
			wantOK:    false,
			wantTitle: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParsePath(tc.rel)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			checkStr(t, "Title", got.Title, tc.wantTitle)
			checkInt(t, "Year", got.Year, tc.wantYear)
			checkInt(t, "Season", got.Season, tc.wantSeason)
			checkStr(t, "TmdbID", got.TmdbID, tc.wantTmdb)
		})
	}
}

// 本地元数据库常见目录：标题 (年份) {tmdbid-xxx} + 资源站整季目录。
func TestParsePathTMDBIDAndReleaseSeasonFolder(t *testing.T) {
	rel := "有家室的男人 (2019) {tmdbid-93352}/有家室的男人.The.Family.Man.S02.2021.Complete.1080p.Amazon.WEB-DL.AVC.DDP.5.1-DBTV/The.Family.Man.S02E01.2021.1080p.Amazon.WEB-DL.AVC.DDP.5.1-DBTV.strm"
	m, ok := ParsePath(rel)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if m.Title != "有家室的男人" || m.Year != 2019 || m.TmdbID != "93352" {
		t.Fatalf("meta = %+v", m)
	}
	if m.Season != 2 || !m.SeasonExplicit {
		t.Fatalf("season = %d explicit=%v, want 2/true", m.Season, m.SeasonExplicit)
	}

	// 季目录里的文件名没有季集信息时，也能从整季目录名拿到季号。
	m2, ok := ParsePath("有家室的男人 (2019) {tmdbid-93352}/有家室的男人.The.Family.Man.S03.2025.Complete.1080p/x.strm")
	if !ok || m2.Season != 3 || !m2.SeasonExplicit {
		t.Fatalf("release folder season: ok=%v meta=%+v", ok, m2)
	}

	// 标题目录里的 S01 是片名的一部分，不能当成季号。
	m3, ok := ParsePath("The S01 Show (2020) {tmdbid-1}/Season 1/The.S01.Show.S01E01.strm")
	if !ok || m3.Title != "The S01 Show" || m3.Season != 1 || !m3.SeasonExplicit {
		t.Fatalf("title with Sxx: ok=%v meta=%+v", ok, m3)
	}
}

// 特别篇目录必须显式给出 Season 0，不能退化成“没有季信息”，
// 否则扫描器会把特篇归到第 1 季。
func TestParsePathSpecials(t *testing.T) {
	specials := []string{
		"某番 (2020) {tmdb-1}/Specials/S00E01.strm",
		"某番 (2020) {tmdb-1}/Specials - 1080p/x.strm",
		"某番 (2020) {tmdb-1}/SP/x.strm",
		"某番 (2020) {tmdb-1}/特别篇/x.strm",
		"某番 (2020) {tmdb-1}/特别节目/x.strm",
		"某番 (2020) {tmdb-1}/Season 0/x.strm",
	}
	for _, rel := range specials {
		m, ok := ParsePath(rel)
		if !ok {
			t.Errorf("%s: ok = false, want true", rel)
			continue
		}
		if m.Season != 0 || !m.SeasonExplicit {
			t.Errorf("%s: Season = %d explicit = %v, want 0/true", rel, m.Season, m.SeasonExplicit)
		}
	}

	// 普通季目录仍然是显式季号，不受特篇逻辑影响。
	m, ok := ParsePath("某番 (2020) {tmdb-1}/Season 1/x.strm")
	if !ok || m.Season != 1 || !m.SeasonExplicit {
		t.Fatalf("Season 1: ok=%v season=%d explicit=%v", ok, m.Season, m.SeasonExplicit)
	}
}

// TMDB 标记兼容多种外框/大小写/连接符；只有带标记的目录才识别。
func TestParsePathTmdbTagFormats(t *testing.T) {
	cases := []struct {
		name      string
		rel       string
		wantTmdb  string
		wantTitle string
		wantYear  int
	}{
		{"花括号", "某剧 (2020) {tmdb-123}/x.strm", "123", "某剧", 2020},
		{"花括号 tmdbid", "某剧 (2020) {tmdbid=456}/x.strm", "456", "某剧", 2020},
		{"方括号", "某剧 (2020) [tmdb-789]/x.strm", "789", "某剧", 2020},
		{"方括号大写", "某剧 (2020) [TMDBID=42]/x.strm", "42", "某剧", 2020},
		{"中文方括号", "某剧 (2020) 【TMDB=7】/x.strm", "7", "某剧", 2020},
		{"标记在标题前", "[tmdb-123] 某剧 (2020)/x.strm", "123", "某剧", 2020},
		{"标记在标题中间", "某剧 [tmdb-123] (2020)/x.strm", "123", "某剧", 2020},
		{"仅标记目录", "[tmdb-123]/Season 1/x.strm", "123", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := ParsePath(tc.rel)
			if !ok {
				t.Fatalf("ok = false, want true (%+v)", m)
			}
			checkStr(t, "TmdbID", m.TmdbID, tc.wantTmdb)
			checkStr(t, "Title", m.Title, tc.wantTitle)
			checkInt(t, "Year", m.Year, tc.wantYear)
		})
	}

	// 没有标记就不识别：文件名里的标记不采用，目录没标记则 TmdbID 为空。
	m, ok := ParsePath("某剧 (2020)/某剧 [tmdb-999].strm")
	if !ok {
		t.Fatalf("ok = false, want true")
	}
	checkStr(t, "TmdbID", m.TmdbID, "")
	checkStr(t, "Title", m.Title, "某剧")
	checkInt(t, "Year", m.Year, 2020)

	// 不完整的写法不识别。
	for _, rel := range []string{
		"某剧 (2020) tmdb-123/x.strm",
		"某剧 (2020) {tmdbid-abc}/x.strm",
		"某剧 (2020) {tmdb123}/x.strm",
	} {
		m, _ := ParsePath(rel)
		if m.TmdbID != "" {
			t.Errorf("%s: TmdbID = %q, want empty", rel, m.TmdbID)
		}
	}
}
