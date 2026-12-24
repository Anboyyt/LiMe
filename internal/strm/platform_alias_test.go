package strm

import "testing"

// 平台规则的字面量预筛不能漏掉真实平台标记；短别名保持原始大小写匹配。
func TestParsePlatformAliases(t *testing.T) {
	cases := map[string]string{
		"剧名.2024.S01E01.1080p.AMZN.WEB-DL.mkv":    "Amazon",
		"剧名.2024.S01E01.1080p.NF.WEB-DL.mkv":      "Netflix",
		"剧名.2024.S01E01.1080p.CR.WEB-DL.mkv":      "Crunchyroll",
		"剧名.2024.S01E01.1080p.ATVP.WEB-DL.mkv":    "AppleTV+",
		"剧名.2024.S01E01.1080p.DSNP.WEB-DL.mkv":    "Disney+",
		"剧名.2024.S01E01.1080p.PMSP.WEB-DL.mkv":    "Paramount+",
		"剧名.2024.S01E01.1080p.IQ.WEB-DL.mkv":      "iQIYI",
		"剧名.2024.S01E01.1080p.iT.WEB-DL.mkv":      "iTunes",
		"剧名.2024.S01E01.1080p.YT.WEB-DL.mkv":      "YouTube",
		"剧名.2024.S01E01.1080p.HBO Max.WEB-DL.mkv": "MAX",
	}
	for in, want := range cases {
		if got := Parse(in).Platform; got != want {
			t.Errorf("%s: Platform = %q, want %q", in, got, want)
		}
	}
	// 小写短别名不能当作平台（NF/CR 等只认原始写法）。
	if got := Parse("剧名.2024.S01E01.1080p.nf.web.mkv").Platform; got == "Netflix" {
		t.Errorf("lowercase nf should not match Netflix")
	}
}
