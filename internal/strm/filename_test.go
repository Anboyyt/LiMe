package strm

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  Metadata
	}{
		{
			name:  "123 网盘样本",
			input: "恶作剧之吻.2005.S01E01.1080p.30fps.WEB-DL.SDR.H.264.8bit.DDP2.0.mkv",
			want: Metadata{
				Title: "恶作剧之吻", Year: 2005, Season: 1, Episode: 1, IsEpisode: true,
				Resolution: "1080p", Width: 1920, Height: 1080,
				VideoCodec: "h264", AudioCodec: "eac3", Channels: 2, BitDepth: 8,
				FrameRate: 30, VideoRange: "SDR", Source: "WEB-DL", Container: "mkv",
			},
		},
		{
			name:  "115 网盘样本",
			input: "21天重养自己.2026.S01E01.2160p.25fps.WEB-DL.SDR.H.265.8bit.AAC2.0-HHWEB.mp4",
			want: Metadata{
				Title: "21天重养自己", Year: 2026, Season: 1, Episode: 1, IsEpisode: true,
				Resolution: "2160p", Width: 3840, Height: 2160,
				VideoCodec: "hevc", AudioCodec: "aac", Channels: 2, BitDepth: 8,
				FrameRate: 25, VideoRange: "SDR", Source: "WEB-DL", Container: "mp4",
				ReleaseGroup: "HHWEB",
			},
		},
		{
			name:  "平台 + 组名",
			input: "女神配对计划.2025.S02E11.1080p.WEB-DL.SDR.25fps.MyTVSuper.H.264.AAC2.0-ADWeb.mp4",
			want: Metadata{
				Title: "女神配对计划", Year: 2025, Season: 2, Episode: 11, IsEpisode: true,
				Resolution: "1080p", Width: 1920, Height: 1080,
				VideoCodec: "h264", AudioCodec: "aac", Channels: 2,
				FrameRate: 25, VideoRange: "SDR", Source: "WEB-DL", Platform: "MyTVSuper",
				ReleaseGroup: "ADWeb", Container: "mp4",
			},
		},
		{
			name:  "friDay + MWeb",
			input: "姐姐对我来说是女人.2025.S02E01.1080p.30fps.friDay.WEB-DL.SDR.H.264.8bit.AAC2.0.内封字幕.中文字幕-MWeb.mkv",
			want: Metadata{
				Title: "姐姐对我来说是女人", Year: 2025, Season: 2, Episode: 1, IsEpisode: true,
				Resolution: "1080p", Width: 1920, Height: 1080,
				VideoCodec: "h264", AudioCodec: "aac", Channels: 2, BitDepth: 8,
				FrameRate: 30, VideoRange: "SDR", Source: "WEB-DL", Platform: "friDay",
				ReleaseGroup: "MWeb", Container: "mkv",
			},
		},
		{
			name:  "电影 + 5.1",
			input: "沙丘2.2024.2160p.WEB-DL.H265.DDP5.1.mkv",
			want: Metadata{
				Title: "沙丘2", Year: 2024, Resolution: "2160p", Width: 3840, Height: 2160,
				VideoCodec: "hevc", AudioCodec: "eac3", Channels: 6, Container: "mkv",
				Source: "WEB-DL",
			},
		},
		{
			name:  "标题带点 + x264",
			input: "Mr.Robot.2015.S02E03.1080p.BluRay.x264.AC3.5.1.mkv",
			want: Metadata{
				Title: "Mr Robot", Year: 2015, Season: 2, Episode: 3, IsEpisode: true,
				Resolution: "1080p", Width: 1920, Height: 1080,
				VideoCodec: "h264", AudioCodec: "ac3", Channels: 6,
				Container: "mkv", Source: "BLURAY",
			},
		},
		{
			name:  "标题带连字符",
			input: "Spider-Man.No.Way.Home.2021.1080p.WEB-DL.AAC2.0.mp4",
			want: Metadata{
				Title: "Spider-Man No Way Home", Year: 2021, Resolution: "1080p",
				Width: 1920, Height: 1080,
				AudioCodec: "aac", Channels: 2, Container: "mp4", Source: "WEB-DL",
			},
		},
		{
			name:  "DD5.1 多音轨",
			input: "侧耳倾听.耳をすませば.1995.1080p.24fps.SDR.H.264.8bit.DD5.1.3Audios.内封字幕.中文字幕.mkv",
			want: Metadata{
				Title: "侧耳倾听 耳をすませば", Year: 1995, Resolution: "1080p",
				Width: 1920, Height: 1080, VideoCodec: "h264",
				AudioCodec: "ac3", Channels: 6, BitDepth: 8, FrameRate: 24,
				VideoRange: "SDR", Container: "mkv",
			},
		},
		{
			name:  "DD+ 5.1",
			input: "沙丘2.2024.2160p.WEB-DL.H265.DD+5.1.mkv",
			want: Metadata{
				Title: "沙丘2", Year: 2024, Resolution: "2160p", Width: 3840, Height: 2160,
				VideoCodec: "hevc", AudioCodec: "eac3", Channels: 6, Container: "mkv",
				Source: "WEB-DL",
			},
		},
		{
			name:  "DTS-HD MA 7.1",
			input: "电影.2024.1080p.BluRay.DTS-HD.MA.7.1.mkv",
			want: Metadata{
				Title: "电影", Year: 2024, Resolution: "1080p", Width: 1920, Height: 1080,
				AudioCodec: "dts", Channels: 8, Container: "mkv", Source: "BLURAY",
			},
		},
		{
			name:  "TrueHD Atmos",
			input: "电影.2024.2160p.BluRay.TrueHD.7.1.Atmos.mkv",
			want: Metadata{
				Title: "电影", Year: 2024, Resolution: "2160p", Width: 3840, Height: 2160,
				AudioCodec: "truehd", Channels: 8, Container: "mkv", Source: "BLURAY",
			},
		},
		{
			name:  "OPUS 5.1",
			input: "动画.2024.1080p.WEB-DL.OPUS5.1.mkv",
			want: Metadata{
				Title: "动画", Year: 2024, Resolution: "1080p", Width: 1920, Height: 1080,
				AudioCodec: "opus", Channels: 6, Container: "mkv", Source: "WEB-DL",
			},
		},
		{
			name:  "MP3 2.0",
			input: "老片.1999.DVD.MP3.2.0.avi",
			want: Metadata{
				Title: "老片", Year: 1999,
				AudioCodec: "mp3", Channels: 2, Container: "avi",
			},
		},
		{
			name:  "AAC2.0 带发布组",
			input: "一斩苍穹.2026.S01E12.2160p.25fps.HQ.WEB-DL.Dovi.P5.H.265.10bit.AAC2.0-Ocat.mkv",
			want: Metadata{
				Title: "一斩苍穹", Year: 2026, Season: 1, Episode: 12, IsEpisode: true,
				Resolution: "2160p", Width: 3840, Height: 2160,
				VideoCodec: "hevc", AudioCodec: "aac", Channels: 2, BitDepth: 10,
				FrameRate: 25, VideoRange: "DoVi", Source: "WEB-DL", Container: "mkv",
				ReleaseGroup: "Ocat",
			},
		},
		{
			name:  "开头厂牌标记",
			input: "[DISCOVERY×Milky] 彼女×彼女×彼女 ～三姉妹とのドキドキ共同生活～ 第01話",
			want: Metadata{
				Title:   "彼女×彼女×彼女 ～三姉妹とのドキドキ共同生活～",
				Episode: 1, IsEpisode: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Parse(tc.input)

			checkStr(t, "Title", got.Title, tc.want.Title)
			checkInt(t, "Year", got.Year, tc.want.Year)
			checkInt(t, "Season", got.Season, tc.want.Season)
			checkInt(t, "Episode", got.Episode, tc.want.Episode)
			checkBool(t, "IsEpisode", got.IsEpisode, tc.want.IsEpisode)
			checkStr(t, "Resolution", got.Resolution, tc.want.Resolution)
			checkInt(t, "Width", got.Width, tc.want.Width)
			checkInt(t, "Height", got.Height, tc.want.Height)
			checkStr(t, "VideoCodec", got.VideoCodec, tc.want.VideoCodec)
			checkStr(t, "AudioCodec", got.AudioCodec, tc.want.AudioCodec)
			checkInt(t, "Channels", got.Channels, tc.want.Channels)
			checkInt(t, "BitDepth", got.BitDepth, tc.want.BitDepth)
			checkStr(t, "VideoRange", got.VideoRange, tc.want.VideoRange)
			checkStr(t, "Source", got.Source, tc.want.Source)
			checkStr(t, "Platform", got.Platform, tc.want.Platform)
			checkStr(t, "Container", got.Container, tc.want.Container)
			if tc.want.FrameRate > 0 && got.FrameRate != tc.want.FrameRate {
				t.Errorf("FrameRate = %v, want %v", got.FrameRate, tc.want.FrameRate)
			}
			if tc.want.ReleaseGroup != "" {
				checkStr(t, "ReleaseGroup", got.ReleaseGroup, tc.want.ReleaseGroup)
			}
		})
	}
}

// media_patterns.yaml 里的平台写法很多带空格、连字符和加号，必须能识别。
func TestParsePlatformPatterns(t *testing.T) {
	cases := map[string]string{
		"剧名.2024.S01E01.1080p.B-Global.WEB-DL.mkv":           "B-Global",
		"剧名.2024.S01E01.1080p.Hami Video.WEB-DL.mkv":         "Hami",
		"剧名.2024.S01E01.1080p.LINE TV.WEB-DL.mkv":            "LINETV",
		"剧名.2024.S01E01.2160p.AppleTV+.WEB-DL.mkv":           "AppleTV+",
		"剧名.2024.S01E01.2160p.Disney+.WEB-DL.mkv":            "Disney+",
		"剧名.2024.S01E01.1080p.Paramount+.WEB-DL.mkv":         "Paramount+",
		"剧名.2024.S01E01.1080p.playWEB.WEB-DL.mkv":            "playWEB",
		"剧名.2024.S01E01.1080p.YouTube.WEB-DL.mkv":            "YouTube",
		"剧名.2024.S01E01.1080p.TVING.WEB-DL.mkv":              "TVING",
		"剧名.2024.S01E01.2160p.HMAX.WEB-DL.mkv":               "MAX",
		"剧名.2024.S01E01.1080p.IQiyi.WEB-DL.mkv":              "iQIYI",
		"剧名.2024.S01E01.2160p.Amazon Prime Video.WEB-DL.mkv": "Amazon Prime",
		"剧名.2024.S01E01.1080p.U-NEXT.WEB-DL.mkv":             "U-NEXT",
		"剧名.2024.S01E01.1080p.MyTVSuper.WEB-DL.mkv":          "MyTVSuper",
		"剧名.2024.S01E01.1080p.Crunchyroll.WEB-DL.mkv":        "Crunchyroll",
		"剧名.2024.S01E01.1080p.CatchPlay.WEB-DL.mkv":          "CATCHPLAY+",
		"剧名.2024.S01E01.1080p.MyVideo.WEB-DL.mkv":            "MyVideo",
		"剧名.2024.S01E01.1080p.Netflix.WEB-DL.mkv":            "Netflix",
		"剧名.2024.S01E01.1080p.Amazon.WEB-DL.mkv":             "Amazon",
		"剧名.2024.S01E01.1080p.iTunes.WEB-DL.mkv":             "iTunes",
		"剧名.2024.S01E01.1080p.Bilibili.WEB-DL.mkv":           "Bilibili",
		"剧名.2024.S01E01.1080p.WOWOW.WEB-DL.mkv":              "WOWOW",
		"剧名.2024.S01E01.1080p.Abema.WEB-DL.mkv":              "Abema",
		"剧名.2024.S01E01.1080p.KKTV.WEB-DL.mkv":               "KKTV",
		"剧名.2024.S01E01.1080p.Baha.WEB-DL.mkv":               "Baha",
		"剧名.2024.S01E01.1080p.Hulu.WEB-DL.mkv":               "Hulu",
		"剧名.2024.S01E01.1080p.Viu.WEB-DL.mkv":                "Viu",
		"剧名.2024.S01E01.1080p.FriDay.WEB-DL.mkv":             "friDay",
	}
	for in, want := range cases {
		if got := Parse(in).Platform; got != want {
			t.Errorf("%s: Platform = %q, want %q", in, got, want)
		}
	}

	// MAX 只认大写平台标记，不能把片名 Mad Max 当成平台。
	if got := Parse("Mad.Max.2015.1080p.BluRay.x264.mkv").Platform; got != "" {
		t.Errorf("Mad Max Platform = %q, want empty", got)
	}
}

// 发布组可能带空格、@、中英文混排，也可能在方括号里。
func TestParseReleaseGroupPatterns(t *testing.T) {
	cases := map[string]string{
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-Amor压制组.mkv":                           "Amor压制组",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-7³ACG.mkv":                             "7³ACG",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-Mo Cuishle.mkv":                        "Mo Cuishle",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-Nest@ADWeb.mkv":                        "Nest@ADWeb",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-Pure@HDSWEB.mkv":                       "Pure@HDSWEB",
		"[VCB-Studio] 剧名 2024 1080p.mkv":                                           "VCB-Studio",
		"[VCB] 剧名 2024 [1080p][x264][AAC].mkv":                                     "VCB",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-MWeb.mkv":                              "MWeb",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-HHWEB.mkv":                             "HHWEB",
		"若能与你共乘海浪之上.2019.1080p.内封字幕.中文字幕-Nekomoe.kissaten&VCB-Studio. .HDHIVE.mkv": "VCB-Studio",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-DBD-Raws.mkv":                          "DBD-Raws",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-nowys.liubin.mkv":                      "NowYS",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-Grym@BTNET.mkv":                        "Grym@BTNET",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-QHstudIo.mkv":                          "QHstudIo",
		"剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-bit-QHstudIo.mkv":                      "QHstudIo",
	}
	for in, want := range cases {
		if got := Parse(in).ReleaseGroup; got != want {
			t.Errorf("%s: ReleaseGroup = %q, want %q", in, got, want)
		}
	}

	// 没有技术标记时，标题末尾的连字符不能当发布组。
	if got := Parse("Spider-Man").ReleaseGroup; got != "" {
		t.Errorf("Spider-Man ReleaseGroup = %q, want empty", got)
	}

	// 技术尾巴不能被当成组名。
	for _, in := range []string{
		"剧名.2024.S01E01.1080p.Blu-ray.REMUX.SDR.H.264.8bit.DTS-HD.MA5.1.2Audios.mkv",
		"剧名.2013.S01E01.1080i.25fps.HDTV.SDR.MPEG-2.8bit.DD5.1.ts",
		"剧名.2024.1080p.WEB-DL.AAC2.0-1988.mp4",
		"剧名.2024.1080p.WEB-DL.AAC2.0-中文字幕.mkv",
	} {
		if got := Parse(in).ReleaseGroup; got != "" {
			t.Errorf("%s: ReleaseGroup = %q, want empty", in, got)
		}
	}
}

// 配置表里的每个发布组/字幕组都要能从末尾识别，避免只覆盖了常见样本。
func TestAllKnownReleaseGroups(t *testing.T) {
	for _, group := range knownReleaseGroups {
		in := "剧名.2024.S01E01.1080p.WEB-DL.AAC2.0-" + group + ".mkv"
		if got := Parse(in).ReleaseGroup; got != group {
			t.Errorf("%q: ReleaseGroup = %q, want %q", group, got, group)
		}
	}
}

func checkStr(t *testing.T, field, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", field, got, want)
	}
}

func checkInt(t *testing.T, field string, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d, want %d", field, got, want)
	}
}

// 分盘后缀要从标题里剥掉，只留序号；否则条目名会变成 FC2-4972410-cd2。
func TestParsePartSuffix(t *testing.T) {
	cases := []struct {
		in    string
		part  int
		title string
	}{
		{"FC2-4972410-cd2", 2, "FC2-4972410"},
		{"MIRD-275-cd4", 4, "MIRD-275"},
		{"FC2-3954834-C-cd2", 2, "FC2-3954834-C"},
		{"SONE-266-CD-1", 1, "SONE-266"},
		{"普通电影.mp4", 0, "普通电影"},
	}
	for _, c := range cases {
		m := Parse(c.in)
		if m.Part != c.part {
			t.Errorf("%s: Part = %d, want %d", c.in, m.Part, c.part)
		}
		if m.Title != c.title {
			t.Errorf("%s: Title = %q, want %q", c.in, m.Title, c.title)
		}
	}
	if got := PartOf("FC2-4821696-cd1.mp4"); got != 1 {
		t.Errorf("PartOf(cd1.mp4) = %d, want 1", got)
	}
	if got := PartOf("movie.mkv"); got != 0 {
		t.Errorf("PartOf(movie.mkv) = %d, want 0", got)
	}
}

// 番号识别：整个名字以「字母前缀-数字」开头才算，普通片名 + 年份不能误判。
func TestCodeExtraction(t *testing.T) {
	cases := map[string]string{
		"SONE-266.strm":        "SONE-266",
		"FC2-4972410-cd2.mp4":  "FC2-4972410",
		"START-582-C.strm":     "START-582",
		"MIRD-275-cd4.mkv":     "MIRD-275",
		"YUJ-057/whatever.mkv": "YUJ-057", // 文件名不是番号时看父目录
		"The.Matrix.1999.mkv":  "",
		"Some-Movie-1999.mkv":  "",
		"普通电影.mp4":             "",
	}
	for in, want := range cases {
		if got := Code(in); got != want {
			t.Errorf("Code(%q) = %q, want %q", in, got, want)
		}
	}
}

// SeasonExplicit 区分「文件名/目录明确写了季号」和「只是默认的 0」。
// S00E01 是显式的特别篇，不能和没有季信息的普通单集混为一谈。
func TestParseSeasonExplicit(t *testing.T) {
	cases := []struct {
		in       string
		season   int
		explicit bool
	}{
		{"剧名.S00E03.mkv", 0, true},
		{"剧名.S02E03.mkv", 2, true},
		{"剧名.2x03.mkv", 2, true},
		{"剧名.第3集.mkv", 0, false},
		{"普通电影.2024.mkv", 0, false},
	}
	for _, c := range cases {
		m := Parse(c.in)
		if m.Season != c.season || m.SeasonExplicit != c.explicit {
			t.Errorf("%s: Season = %d explicit = %v, want %d/%v",
				c.in, m.Season, m.SeasonExplicit, c.season, c.explicit)
		}
	}
}

func checkBool(t *testing.T, field string, got, want bool) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}

// 网盘侧给超长文件名截断后追加 _8位hex 唯一后缀，标题要把后缀剥掉；
// 合法片名里的下划线（Cry_Wolf）不受影响。
func TestParseStripsUniqueSuffix(t *testing.T) {
	m := Parse("被放逐的作弊赋予魔术师享受随心所欲的第二人生。_3b72cad9.2026.S01E01.1080p.24fps.Crunchyroll.WEB-DL.SDR.H.264.8bit.AAC2.0.内封字幕-NEST.strm")
	if m.Title != "被放逐的作弊赋予魔术师享受随心所欲的第二人生。" {
		t.Errorf("Title = %q", m.Title)
	}
	if m.Year != 2026 || m.Season != 1 || m.Episode != 1 || !m.IsEpisode {
		t.Errorf("season/episode = S%dE%d (%v), year %d", m.Season, m.Episode, m.IsEpisode, m.Year)
	}

	// 没有季集/年份标记时，结尾后缀同样要剥掉。
	if got := Parse("某部电影_83b8d1ba.strm").Title; got != "某部电影" {
		t.Errorf("no-marker Title = %q", got)
	}

	if got := Parse("Cry_Wolf.2005.1080p.BluRay.x264.mkv").Title; got != "Cry Wolf" {
		t.Errorf("Cry_Wolf Title = %q, want %q", got, "Cry Wolf")
	}
}
