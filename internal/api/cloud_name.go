package api

import "strings"

// cloudDisplayName 把 STRM 路径里的网盘标识转成适合通知里展示的名称。
// PanSave 当前生成的标识是 115 / 123 / guangya；其余常见网盘标识一并兼容，
// 认不出来的原样返回，避免显示成空白。
func cloudDisplayName(cloud string) string {
	raw := strings.TrimSpace(cloud)
	switch strings.ToLower(raw) {
	case "115":
		return "115网盘"
	case "123":
		return "123网盘"
	case "guangya", "光鸭", "guangyapan", "gy":
		return "光鸭云盘"
	case "local", "本地":
		return "本地"
	case "aliyun", "aliyundrive", "alipan", "ali":
		return "阿里云盘"
	case "quark":
		return "夸克网盘"
	case "baidu", "baidupan", "bdpan":
		return "百度网盘"
	case "xunlei", "thunder":
		return "迅雷云盘"
	case "tianyi", "189", "cloud189", "ctyun":
		return "天翼云盘"
	case "uc":
		return "UC网盘"
	case "139", "yun139", "cmcc":
		return "中国移动云盘"
	case "pikpak":
		return "PikPak"
	case "onedrive":
		return "OneDrive"
	case "google", "gdrive":
		return "Google Drive"
	case "lanzou", "lanzoucloud":
		return "蓝奏云"
	case "weiyun":
		return "微云"
	default:
		return raw
	}
}
