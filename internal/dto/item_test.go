package dto

import (
	"encoding/json"
	"testing"
)

// jellyfin-sdk-kotlin 的 MediaSourceInfo 把一批字段定义为无默认值的必填，
// 少了任何一个，Flow / 官方 Android 等 Kotlin SDK 客户端会整段反序列化失败
// （Deserialization failed）。这里守住 JSON 里必须有这些键。
func TestMediaSourceRequiredFields(t *testing.T) {
	raw, err := json.Marshal(MediaSourceDto{})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	required := []string{
		"Protocol", "Type", "IsRemote",
		"ReadAtNativeFramerate", "IgnoreDts", "IgnoreIndex", "GenPtsInput",
		"SupportsTranscoding", "SupportsDirectStream", "SupportsDirectPlay",
		"IsInfiniteStream", "RequiresOpening", "RequiresClosing", "RequiresLooping",
		"SupportsProbing", "TranscodingSubProtocol", "HasSegments",
	}
	for _, k := range required {
		if _, ok := m[k]; !ok {
			t.Errorf("MediaSourceDto missing required field %q", k)
		}
	}
}

func TestMediaStreamRequiredFields(t *testing.T) {
	raw, err := json.Marshal(MediaStreamDto{})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	required := []string{
		"Type", "Index", "IsInterlaced", "IsDefault", "IsForced",
		"IsHearingImpaired", "IsOriginal", "IsExternal",
		"IsTextSubtitleStream", "SupportsExternalStream",
	}
	for _, k := range required {
		if _, ok := m[k]; !ok {
			t.Errorf("MediaStreamDto missing required field %q", k)
		}
	}
	// DeliveryMethod 是枚举，只能出现合法值；空值必须省略而不是输出 ""。
	if v, ok := m["DeliveryMethod"]; ok {
		t.Errorf("empty DeliveryMethod should be omitted, got %v", v)
	}
}
