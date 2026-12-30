package strm

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestFindSubtitles(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("movie.strm")
	write("movie.ass")
	write("movie.chs.srt")
	write("movie.en.vtt")
	write("other.ass")

	subs := FindSubtitles(filepath.Join(dir, "movie.strm"))
	if len(subs) != 3 {
		t.Fatalf("subtitles = %+v", subs)
	}
	if subs[0].Format != "ass" || subs[1].Format != "srt" || subs[2].Format != "vtt" {
		t.Fatalf("order = %+v", subs)
	}
	if subs[0].Language != "" || subs[1].Language != "chi" || subs[2].Language != "eng" {
		t.Fatalf("languages = %+v", subs)
	}
}

// 同一目录的多个片源共用一次目录读取，TTL 过期后才重新扫描。
func TestFindSubtitlesCachesDirScan(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"ep1.strm":    "x",
		"ep1.chs.srt": "x",
		"ep2.strm":    "x",
		"ep2.eng.ass": "x",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	orig := subtitleReadDir
	var calls atomic.Int32
	subtitleReadDir = func(name string) ([]os.DirEntry, error) {
		calls.Add(1)
		return orig(name)
	}
	defer func() { subtitleReadDir = orig }()

	first := FindSubtitles(filepath.Join(dir, "ep1.strm"))
	second := FindSubtitles(filepath.Join(dir, "ep2.strm"))
	if len(first) != 1 || first[0].Format != "srt" || len(second) != 1 || second[0].Format != "ass" {
		t.Fatalf("subtitles = %+v / %+v", first, second)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("dir scans = %d, want 1", got)
	}

	// 手动让缓存过期，下一次查询应重新读目录。
	subtitleDirMu.Lock()
	e := subtitleDirCache[dir]
	e.at = time.Now().Add(-2 * subtitleDirCacheTTL)
	subtitleDirCache[dir] = e
	subtitleDirMu.Unlock()
	if subs := FindSubtitles(filepath.Join(dir, "ep1.strm")); len(subs) != 1 {
		t.Fatalf("subtitles after ttl = %+v", subs)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("dir scans after ttl = %d, want 2", got)
	}
}

// 片名里带“中文字幕”时，不能把法语/德语等有语言后缀的外挂字幕也猜成中文。
func TestFindSubtitlesSuffixDoesNotFallbackToTitle(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("电影 中文字幕.strm")
	write("电影 中文字幕.chs.srt")
	write("电影 中文字幕.004.fre.srt")

	subs := FindSubtitles(filepath.Join(dir, "电影 中文字幕.strm"))
	got := map[string]string{}
	for _, s := range subs {
		got[s.Format+":"+s.Title] = s.Language
	}
	if got["srt:chs"] != "chi" {
		t.Fatalf("chs language = %q, want chi", got["srt:chs"])
	}
	if v, ok := got["srt:004.fre"]; !ok || v != "" {
		t.Fatalf("fre language = %q (present=%v), want empty", v, ok)
	}
}
