package library

import (
	"testing"

	"lime/internal/strm"
)

func TestMergeMetaAudioChannels(t *testing.T) {
	// .strm 名字只有 AAC，真实文件名有 AAC2.0：声道要补上
	got := mergeMeta(
		strm.Metadata{AudioCodec: "aac"},
		strm.Metadata{AudioCodec: "aac", Channels: 2},
	)
	if got.AudioCodec != "aac" || got.Channels != 2 {
		t.Fatalf("got %s/%d, want aac/2", got.AudioCodec, got.Channels)
	}

	// 编码不同时保留先解析到的，不拿另一个覆盖
	got = mergeMeta(
		strm.Metadata{AudioCodec: "ac3", Channels: 6},
		strm.Metadata{AudioCodec: "aac", Channels: 2},
	)
	if got.AudioCodec != "ac3" || got.Channels != 6 {
		t.Fatalf("got %s/%d, want ac3/6", got.AudioCodec, got.Channels)
	}

	// 一边完全没解析出音频时取另一边
	got = mergeMeta(
		strm.Metadata{},
		strm.Metadata{AudioCodec: "eac3", Channels: 6},
	)
	if got.AudioCodec != "eac3" || got.Channels != 6 {
		t.Fatalf("got %s/%d, want eac3/6", got.AudioCodec, got.Channels)
	}
}

func TestMergeMetaSpecialsSeason(t *testing.T) {
	// 目录明确 Season 0（特别篇），不能被另一份解析结果的默认季号冲掉。
	got := mergeMeta(
		strm.Metadata{Season: 0, SeasonExplicit: true},
		strm.Metadata{Season: 1},
	)
	if got.Season != 0 || !got.SeasonExplicit {
		t.Fatalf("specials: season=%d explicit=%v, want 0/true", got.Season, got.SeasonExplicit)
	}

	// 文件名给出的显式季号要补进没有季信息的解析结果。
	got = mergeMeta(
		strm.Metadata{},
		strm.Metadata{Season: 2, SeasonExplicit: true},
	)
	if got.Season != 2 || !got.SeasonExplicit {
		t.Fatalf("explicit season: season=%d explicit=%v, want 2/true", got.Season, got.SeasonExplicit)
	}
}
