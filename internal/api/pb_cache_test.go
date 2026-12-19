package api

import "testing"

// 进度变化后只淘汰该用户该条目的 PlaybackInfo 缓存，不误伤其他用户/条目。
func TestPlaybackInfoCacheInvalidate(t *testing.T) {
	h := &Handler{}
	h.playbackInfoCachePut("u1|dev1|item1|", "u1", "item1", []byte("a"))
	h.playbackInfoCachePut("u1|dev2|item1|", "u1", "item1", []byte("b"))
	h.playbackInfoCachePut("u2|dev1|item1|", "u2", "item1", []byte("c"))
	h.playbackInfoCachePut("u1|dev1|item2|", "u1", "item2", []byte("d"))

	h.playbackInfoCacheInvalidate("u1", "item1")

	if _, ok := h.playbackInfoCacheGet("u1|dev1|item1|"); ok {
		t.Fatal("u1/item1 dev1 should be evicted")
	}
	if _, ok := h.playbackInfoCacheGet("u1|dev2|item1|"); ok {
		t.Fatal("u1/item1 dev2 should be evicted")
	}
	if _, ok := h.playbackInfoCacheGet("u2|dev1|item1|"); !ok {
		t.Fatal("u2/item1 should remain cached")
	}
	if _, ok := h.playbackInfoCacheGet("u1|dev1|item2|"); !ok {
		t.Fatal("u1/item2 should remain cached")
	}
}
