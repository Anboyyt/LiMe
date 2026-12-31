package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"lime/internal/store"
	"lime/internal/strm"
)

const sourceNameFormatKey = "source_name_format"

// sourceNameFieldOrder 是 UI 的字段顺序；用户只决定是否显示和先后。
var sourceNameFieldOrder = []string{
	"part", "range", "resolution", "fps", "size", "bitrate",
	"codec", "container", "source", "platform", "group",
}

var sourceNameFieldSet = func() map[string]bool {
	out := make(map[string]bool, len(sourceNameFieldOrder))
	for _, f := range sourceNameFieldOrder {
		out[f] = true
	}
	return out
}()

type sourceNameFormat struct {
	Fields    []string `json:"Fields"`
	Separator string   `json:"Separator"`
	Compact   bool     `json:"Compact"`
}

func defaultSourceNameFormat() sourceNameFormat {
	return sourceNameFormat{
		Fields:    []string{"part", "range", "resolution", "fps", "size", "bitrate", "platform", "group"},
		Separator: " · ",
	}
}

func sourceNamePresets() map[string]sourceNameFormat {
	return map[string]sourceNameFormat{
		"full":     defaultSourceNameFormat(),
		"standard": {Fields: []string{"resolution", "range", "bitrate", "platform", "group"}, Separator: " · "},
		"compact":  {Fields: []string{"resolution", "range", "bitrate", "platform", "group"}, Separator: " · ", Compact: true},
		"minimal":  {Fields: []string{"resolution", "platform", "group"}, Separator: " · ", Compact: true},
	}
}

func normalizeSourceNameFormat(f sourceNameFormat) sourceNameFormat {
	out := sourceNameFormat{
		Fields:    make([]string, 0, len(f.Fields)),
		Separator: f.Separator,
		Compact:   f.Compact,
	}
	seen := make(map[string]bool, len(f.Fields))
	for _, raw := range f.Fields {
		field := strings.ToLower(strings.TrimSpace(raw))
		if !sourceNameFieldSet[field] || seen[field] {
			continue
		}
		seen[field] = true
		out.Fields = append(out.Fields, field)
	}
	if len(out.Fields) == 0 {
		out.Fields = append([]string(nil), defaultSourceNameFormat().Fields...)
	}
	switch out.Separator {
	case " · ", " | ", " / ", " ":
	default:
		out.Separator = " · "
	}
	return out
}

func parseSourceNameFormat(raw string) sourceNameFormat {
	if strings.TrimSpace(raw) == "" {
		return defaultSourceNameFormat()
	}
	var f sourceNameFormat
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return defaultSourceNameFormat()
	}
	return normalizeSourceNameFormat(f)
}

func (h *Handler) nameFormat() sourceNameFormat {
	if p := h.sourceNameFormat.Load(); p != nil {
		return *p
	}
	return defaultSourceNameFormat()
}

func (h *Handler) loadSourceNameFormat() {
	raw, _ := h.db.GetSetting(context.Background(), sourceNameFormatKey)
	f := parseSourceNameFormat(raw)
	h.sourceNameFormat.Store(&f)
}

// sourceDisplayName 是测试和默认场景用的包装；线上走 Handler 的配置。
func sourceDisplayName(s *store.MediaSource, streams []*store.MediaStream, bitrate int64) string {
	return formatSourceName(defaultSourceNameFormat(), s, streams, bitrate)
}

func (h *Handler) sourceDisplayName(s *store.MediaSource, streams []*store.MediaStream, bitrate int64) string {
	return formatSourceName(h.nameFormat(), s, streams, bitrate)
}

func formatSourceName(f sourceNameFormat, s *store.MediaSource, streams []*store.MediaStream, bitrate int64) string {
	f = normalizeSourceNameFormat(f)
	info := sourceFileInfoFor(s.FileName)
	var video *store.MediaStream
	for _, st := range streams {
		if st.Type == "Video" && !isPictureStream(st) {
			video = st
			break
		}
	}

	values := make(map[string]string, len(sourceNameFieldOrder))
	if part := strm.PartOf(s.FileName); part > 0 {
		values["part"] = fmt.Sprintf("CD%d", part)
	}
	// 分辨率标签优先用文件名 / 版本名里的标称分辨率：片源裁掉黑边后
	// 探测高度会变小（例如 3840x1744、1920x874），直接套探测高度会把
	// 2160p 标成 1080p、1080p 标成 720p。只有标称分辨率缺失时才回退探测高度。
	height := info.height
	if height == 0 {
		height = heightFromText(s.VersionName)
	}
	videoRange := info.videoRange
	fps := info.fps
	codec := info.codec
	if video != nil {
		if height == 0 {
			height = video.Height
		}
		videoRange = video.VideoRange
		if videoRange == "" {
			videoRange = "SDR"
		}
		fps = video.FrameRate
		codec = video.Codec
	}
	if videoRange != "" {
		values["range"] = rangeLabel(videoRange)
	}
	if res := resolutionLabel(height); res != "" {
		values["resolution"] = res
	}
	if fps > 0 && fps < 1000 {
		values["fps"] = fmt.Sprintf("%.0ffps", fps)
	}
	if s.Size > 0 {
		values["size"] = formatSourceSize(s.Size, f.Compact)
	}
	if bitrate > 0 {
		values["bitrate"] = formatSourceBitrate(bitrate, f.Compact)
	}
	if codec != "" {
		values["codec"] = displayCodec(codec)
	}
	if c := strings.ToUpper(strings.TrimSpace(s.Container)); c != "" {
		values["container"] = c
	} else if info.container != "" {
		values["container"] = strings.ToUpper(info.container)
	}
	if info.source != "" {
		values["source"] = strings.ToUpper(info.source)
	}
	if info.platform != "" {
		values["platform"] = info.platform
	}
	if info.group != "" {
		values["group"] = info.group
	}

	// 没探测到视频流时沿用旧行为：文件名/版本名打底，只追加平台和发布组。
	// 否则未探测的片源只剩 "598MB · Netflix" 这种失去辨识度的名字。
	if video == nil {
		name := s.VersionName
		if name == "" {
			name = s.FileName
		}
		if name == "" {
			name = "Default"
		}
		suffix := make([]string, 0, 2)
		for _, field := range f.Fields {
			if field != "platform" && field != "group" {
				continue
			}
			v := values[field]
			if v == "" || (field == "group" && strings.EqualFold(v, values["platform"])) {
				continue
			}
			suffix = append(suffix, v)
		}
		if len(suffix) == 0 {
			return name
		}
		return name + f.Separator + strings.Join(suffix, f.Separator)
	}

	parts := make([]string, 0, len(f.Fields))
	for _, field := range f.Fields {
		v := values[field]
		if v == "" {
			continue
		}
		// 平台和发布组相同时只保留平台，避免 "Netflix · Netflix"。
		if field == "group" && strings.EqualFold(v, values["platform"]) {
			continue
		}
		parts = append(parts, v)
	}
	if len(parts) > 0 {
		return strings.Join(parts, f.Separator)
	}

	name := s.VersionName
	if name == "" {
		name = s.FileName
	}
	if name == "" {
		name = "Default"
	}
	return name
}

func formatSourceSize(size int64, compact bool) string {
	if size <= 0 {
		return ""
	}
	if compact {
		if size >= 1_000_000_000 {
			return fmt.Sprintf("%.1fG", float64(size)/1e9)
		}
		return fmt.Sprintf("%.0fM", float64(size)/1e6)
	}
	return humanSize(size)
}

func formatSourceBitrate(bitrate int64, compact bool) string {
	if bitrate <= 0 {
		return ""
	}
	if compact {
		return fmt.Sprintf("%.1fM", float64(bitrate)/1e6)
	}
	return fmt.Sprintf("%.1f Mbps", float64(bitrate)/1e6)
}

func displayCodec(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "h264", "avc":
		return "H.264"
	case "hevc", "h265":
		return "HEVC"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	default:
		return strings.ToUpper(strings.TrimSpace(codec))
	}
}

type sourceFileInfo struct {
	platform   string
	group      string
	source     string
	resolution string
	videoRange string
	codec      string
	container  string
	height     int
	fps        float64
}

var sourceFileCache = struct {
	sync.RWMutex
	m map[string]sourceFileInfo
}{m: make(map[string]sourceFileInfo)}

func sourceFileInfoFor(fileName string) sourceFileInfo {
	if fileName == "" {
		return sourceFileInfo{}
	}
	sourceFileCache.RLock()
	if v, ok := sourceFileCache.m[fileName]; ok {
		sourceFileCache.RUnlock()
		return v
	}
	sourceFileCache.RUnlock()

	m := strm.Parse(fileName)
	info := sourceFileInfo{
		platform:   m.Platform,
		group:      m.ReleaseGroup,
		source:     m.Source,
		resolution: m.Resolution,
		videoRange: m.VideoRange,
		codec:      m.VideoCodec,
		container:  m.Container,
		height:     m.Height,
		fps:        m.FrameRate,
	}
	sourceFileCache.Lock()
	if len(sourceFileCache.m) >= 50000 {
		sourceFileCache.m = make(map[string]sourceFileInfo)
	}
	sourceFileCache.m[fileName] = info
	sourceFileCache.Unlock()
	return info
}
