package api

import (
	"net/http"
	"strings"

	"lime/internal/dovi"
	"lime/internal/store"
)

// videoRangeInfo 是一个视频轨道对外输出的动态范围字段集合。
type videoRangeInfo struct {
	Range     string // MediaStream.VideoRange
	RangeType string // MediaStream.VideoRangeType
	DoViTitle string // MediaStream.VideoDoViTitle
	IsDoVi    bool
}

// resolveVideoRange 统一合成接口上的动态范围字段。
//   - st 是库里的轨道记录；src 可为 nil，用于从文件名/版本名补全杜比视界线索。
//   - embyCompat=true 时 VideoRange 采用 Emby 口径：杜比视界统一写 "DOVI"，
//     而不是 Jellyfin 的基准层（HDR / SDR）；VideoRangeType 仍给 Jellyfin 细分值。
//
// 所有返回 MediaStream 的接口都走这里，避免不同入口各拼一套字段。
func resolveVideoRange(st *store.MediaStream, src *store.MediaSource, embyCompat bool) videoRangeInfo {
	if st == nil {
		return videoRangeInfo{}
	}
	rng, typ := videoColorRange(st)
	title := videoDoViTitle(st)
	isDV := dovi.IsDoViRange(st.VideoRange) || st.DvProfile > 0 || strings.HasPrefix(typ, "DOVI")
	if isDV && st.DvProfile <= 0 && src != nil {
		// 占位轨 / 旧记录缺 DOVI 配置记录：用文件名里明确写出的 profile 补标题。
		if hint := dovi.ParseNameHint(src.FileName, src.VersionName); hint.DoVi && hint.Profile > 0 {
			title = dovi.Title(hint.Profile, hint.Compat)
		}
	}
	if embyCompat && isDV {
		rng = "DOVI"
	}
	return videoRangeInfo{Range: rng, RangeType: typ, DoViTitle: title, IsDoVi: isDV}
}

// videoRangeEmby 决定本次请求是否按 Emby 口径输出 VideoRange：
// /emby 前缀、Emby 客户端 UA，或面板打开了「全部客户端输出 DOVI」
// （给只读 VideoRange、又不走 /emby 的旧播放器兜底）。
func (h *Handler) videoRangeEmby(r *http.Request) bool {
	if h == nil {
		return false
	}
	if h.doviRangeAll.Load() {
		return true
	}
	if r == nil {
		return false
	}
	return isEmbyCompat(r) || isEmbyClient(r)
}

// isDoViPlaceholder 判断片源是不是「文件名写着杜比视界、还没探测出轨道」的占位片源。
// 这类片源详情页优先探测并多等一会儿，避免客户端把占位轨缓存成 HDR。
func isDoViPlaceholder(s *store.MediaSource) bool {
	if s == nil || s.ProbeStatus == "done" {
		return false
	}
	return dovi.ParseNameHint(s.FileName, s.VersionName).DoVi
}

// videoColorRange 对齐 Jellyfin MediaStream.GetVideoColorRange：
// 返回 (VideoRange, VideoRangeType)，杜比视界按 profile / 兼容性区分
// DOVI / DOVIWithHDR10 / DOVIWithSDR / DOVIWithHLG / DOVIWithEL 等。
func videoColorRange(st *store.MediaStream) (string, string) {
	r := strings.ToUpper(strings.TrimSpace(st.VideoRange))
	if !dovi.IsDoViRange(r) {
		switch r {
		case "SDR":
			return "SDR", "SDR"
		case "HDR", "HDR10", "HDR10+", "HDR10PLUS":
			if st.Hdr10PlusPresent || r == "HDR10+" || r == "HDR10PLUS" {
				return "HDR", "HDR10Plus"
			}
			return "HDR", "HDR10"
		case "HLG":
			return "HDR", "HLG"
		case "":
			return "", ""
		}
		// 未知值不能原样透传，否则 Kotlin SDK 的枚举反序列化会直接失败。
		return "", ""
	}

	isPq := strings.EqualFold(st.ColorTransfer, "smpte2084")
	isHlg := strings.EqualFold(st.ColorTransfer, "arib-std-b67")
	// 基准层：PQ / HLG 是 HDR；明确写 bt709 之类才算 SDR；
	// 占位轨没有 ColorTransfer，杜比视界本身是 HDR，不能默认成 SDR。
	base := "HDR"
	if ct := strings.TrimSpace(st.ColorTransfer); ct != "" && !isPq && !isHlg && !strings.EqualFold(ct, "unknown") {
		base = "SDR"
	}

	prof := st.DvProfile
	if prof <= 0 {
		// 没有 DOVI 配置记录（旧记录 / 文件名占位 / 探测无 DOVI）：兼容层无法判断，
		// 统一输出通用 DOVI，不凭 PQ 猜成 DOVIWithHDR10（P5 同样是 PQ 母带）。
		return base, "DOVI"
	}

	compat := st.DvBlSignalCompatibilityID
	var rng, typ string
	switch prof {
	case 5:
		rng, typ = "HDR", "DOVI"
	case 8:
		switch compat {
		case 1:
			rng, typ = "HDR", "DOVIWithHDR10"
		case 4:
			rng, typ = "HDR", "DOVIWithHLG"
		case 2:
			rng, typ = "SDR", "DOVIWithSDR"
		default:
			rng, typ = base, "DOVIInvalid"
		}
	case 7:
		rng, typ = "HDR", "DOVIWithEL"
	case 10:
		switch compat {
		case 0:
			rng, typ = "HDR", "DOVI"
		case 1:
			rng, typ = "HDR", "DOVIWithHDR10"
		case 2:
			rng, typ = "SDR", "DOVIWithSDR"
		case 4:
			rng, typ = "HDR", "DOVIWithHLG"
		default:
			rng, typ = base, "DOVIInvalid"
		}
	default:
		rng, typ = "HDR", "DOVI"
	}

	// 和 Jellyfin 一样校验母带色彩是否和声明的兼容层一致；文件没写色彩信息时跳过。
	expected := ""
	switch typ {
	case "DOVIWithHDR10", "DOVIWithEL":
		expected = "smpte2084"
	case "DOVIWithHLG":
		expected = "arib-std-b67"
	}
	if expected != "" && st.ColorTransfer != "" {
		if !strings.EqualFold(st.ColorTransfer, expected) ||
			(st.ColorSpace != "" && !strings.EqualFold(st.ColorSpace, "bt2020nc")) ||
			(st.ColorPrimaries != "" && !strings.EqualFold(st.ColorPrimaries, "bt2020")) {
			rng, typ = base, "DOVIInvalid"
		}
	}

	if st.Hdr10PlusPresent {
		switch typ {
		case "DOVIWithHDR10":
			rng, typ = "HDR", "DOVIWithHDR10Plus"
		case "DOVIWithEL":
			rng, typ = "HDR", "DOVIWithELHDR10Plus"
		}
	}
	return rng, typ
}

// videoDoViTitle 对齐 Jellyfin 的 VideoDoViTitle，例如 "Dolby Vision Profile 8.1 (HDR10)"。
//
// 有 DOVI 配置记录时严格按 Jellyfin 规则（rpu/bl 标志 + profile）；
// 没有记录（占位轨 / 旧记录 / 文件名推断）时给出 "Dolby Vision" 或
// "Dolby Vision Profile 5" 这样的标题，让只读标题的客户端也能识别杜比视界。
func videoDoViTitle(st *store.MediaStream) string {
	// 三个 PresentFlag 全为 0 说明库里没有 DOVI 配置记录。
	hasRecord := st.RpuPresentFlag != 0 || st.ElPresentFlag != 0 || st.BlPresentFlag != 0
	if !hasRecord {
		if prof := st.DvProfile; prof > 0 && dovi.KnownProfile(prof) {
			return dovi.Title(prof, st.DvBlSignalCompatibilityID)
		}
		if dovi.IsDoViRange(st.VideoRange) {
			return dovi.Title(0, 0)
		}
		return ""
	}
	if st.RpuPresentFlag != 1 || st.BlPresentFlag != 1 {
		return ""
	}
	if !dovi.KnownProfile(st.DvProfile) {
		return ""
	}
	return dovi.Title(st.DvProfile, st.DvBlSignalCompatibilityID)
}
