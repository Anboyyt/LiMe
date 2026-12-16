package api

import (
	"strings"
	"testing"

	"lime/internal/store"
)

func TestCloudDisplayName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"115", "115网盘"},
		{"123", "123网盘"},
		{"guangya", "光鸭云盘"},
		{"GuangYa", "光鸭云盘"},
		{"光鸭", "光鸭云盘"},
		{"local", "本地"},
		{"aliyundrive", "阿里云盘"},
		{"quark", "夸克网盘"},
		{"baidu", "百度网盘"},
		{"xunlei", "迅雷云盘"},
		{"189", "天翼云盘"},
		{"uc", "UC网盘"},
		{"139", "中国移动云盘"},
		{"pikpak", "PikPak"},
		{"onedrive", "OneDrive"},
		{"gdrive", "Google Drive"},
		{"lanzou", "蓝奏云"},
		{"weiyun", "微云"},
		{"unknown-drive", "unknown-drive"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := cloudDisplayName(tc.in); got != tc.want {
			t.Errorf("cloudDisplayName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStallSourceLabelCloudName(t *testing.T) {
	h := newStallTestHandler(t)
	lib, err := h.db.UpsertLibrary("电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertItem(&store.Item{
		ID: "i1", LibraryID: lib.ID, Type: store.TypeMovie, Name: "测试片",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertMediaSource(&store.MediaSource{
		ID: "src1", ItemID: "i1", URL: "http://host/strm/guangya/drive?file_id=1",
		Cloud: "guangya", VersionName: "2160p", Container: "mkv",
	}); err != nil {
		t.Fatal(err)
	}
	label := h.sourceLabel("i1", "src1")
	for _, want := range []string{"光鸭云盘", "2160p", "MKV"} {
		if !strings.Contains(label, want) {
			t.Fatalf("sourceLabel = %q, want contains %q", label, want)
		}
	}
	if strings.Contains(label, "GUANGYA") {
		t.Fatalf("sourceLabel = %q, should not expose raw GUANGYA", label)
	}
}
