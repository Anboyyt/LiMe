package strm

import (
	"os"
	"path/filepath"
	"testing"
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
