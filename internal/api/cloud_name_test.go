package api

import (
	"context"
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
	lib, err := h.db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertItem(context.Background(), &store.Item{
		ID: "i1", LibraryID: lib.ID, Type: store.TypeMovie, Name: "测试片",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertMediaSource(context.Background(), &store.MediaSource{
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

func TestPlaybackMessageCloudLine(t *testing.T) {
	h := newStallTestHandler(t)
	lib, err := h.db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertItem(context.Background(), &store.Item{
		ID: "i1", LibraryID: lib.ID, Type: store.TypeMovie, Name: "测试片",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src115", ItemID: "i1", URL: "http://host/strm/115/drive?file_id=1",
		Cloud: "115", VersionName: "2160p",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "srcgy", ItemID: "i1", URL: "http://host/strm/guangya/drive?file_id=2",
		Cloud: "guangya", VersionName: "1080p",
	}); err != nil {
		t.Fatal(err)
	}

	it := &store.Item{ID: "i1", Type: store.TypeMovie, Name: "测试片"}
	msg := h.formatPlaybackMessage("start", &store.User{Name: "Lime"}, authInfo{Device: "电视"}, it, "srcgy", 0)
	if !strings.Contains(msg, "☁️ 光鸭云盘") {
		t.Fatalf("message missing guangya cloud line: %q", msg)
	}
	// 未带 MediaSourceId 时回退默认片源（sources[0]）。
	msg = h.formatPlaybackMessage("start", &store.User{Name: "Lime"}, authInfo{Device: "电视"}, it, "", 0)
	if !strings.Contains(msg, "☁️ ") {
		t.Fatalf("message missing fallback cloud line: %q", msg)
	}
}
