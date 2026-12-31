package tmdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestNormalizePosterPref(t *testing.T) {
	good := map[string]string{
		"":            "",
		"   ":         "",
		" original ":  "original",
		"TEXTLESS":    "textless",
		"zh,en":       "zh,en",
		"zh-CN,ja":    "zh,ja",
		"cn":          "zh",
		"zh,zh,en":    "zh,en",
		"ja, zh , en": "ja,zh,en",
		"en,en,en,en": "en",
		"pt-BR,es-ES": "pt,es",
	}
	for in, want := range good {
		got, ok := NormalizePosterPref(in)
		if !ok || got != want {
			t.Errorf("NormalizePosterPref(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}
	bad := []string{"z", "abcd", "123", "zh!", "zh,ja,ko,fr", "en,", ",", "中文"}
	for _, in := range bad {
		if got, ok := NormalizePosterPref(in); ok {
			t.Errorf("NormalizePosterPref(%q) accepted as %q", in, got)
		}
	}
}

func TestParsePosterPref(t *testing.T) {
	if p := ParsePosterPref(""); p.Mode != "codes" || len(p.Codes) != 2 || p.Codes[0] != "zh" || p.Codes[1] != "en" {
		t.Fatalf("default pref = %+v", p)
	}
	if p := ParsePosterPref("original"); p.Mode != "original" || len(p.Codes) != 0 {
		t.Fatalf("original pref = %+v", p)
	}
	if p := ParsePosterPref("textless"); p.Mode != "textless" {
		t.Fatalf("textless pref = %+v", p)
	}
	if p := ParsePosterPref("ja,zh"); p.Mode != "codes" || len(p.Codes) != 2 || p.Codes[0] != "ja" || p.Codes[1] != "zh" {
		t.Fatalf("codes pref = %+v", p)
	}
}

func TestPosterDetailOptions(t *testing.T) {
	opt := PosterDetailOptions("original")
	if !opt.AllImages || opt.ImageLanguages != "" {
		t.Fatalf("original opts = %+v", opt)
	}
	opt = PosterDetailOptions("textless")
	if !opt.AllImages || opt.ImageLanguages != "" {
		t.Fatalf("textless opts = %+v", opt)
	}
	opt = PosterDetailOptions("ja,zh")
	if opt.AllImages {
		t.Fatalf("codes opts should filter images: %+v", opt)
	}
	if want := "ja,zh,en,null"; opt.ImageLanguages != want {
		t.Fatalf("codes include_image_language = %q, want %q", opt.ImageLanguages, want)
	}
	opt = PosterDetailOptions("zh,en")
	if want := "zh,en,null"; opt.ImageLanguages != want {
		t.Fatalf("zh,en include_image_language = %q, want %q", opt.ImageLanguages, want)
	}
	opt = PosterDetailOptions("en")
	if want := "en,null"; opt.ImageLanguages != want {
		t.Fatalf("en include_image_language = %q, want %q", opt.ImageLanguages, want)
	}
}

func TestPickPoster(t *testing.T) {
	images := []Image{
		{FilePath: "/zh1.jpg", ISO6391: "zh", VoteAverage: 5, Width: 500},
		{FilePath: "/zh2.jpg", ISO6391: "zh", VoteAverage: 5, Width: 1000},
		{FilePath: "/ja.jpg", ISO6391: "ja", VoteAverage: 4, Width: 500},
		{FilePath: "/none.jpg", ISO6391: "", VoteAverage: 3, Width: 500},
		{FilePath: "/en.jpg", ISO6391: "en", VoteAverage: 6, Width: 500},
		{FilePath: "/fr.jpg", ISO6391: "fr", VoteAverage: 9, Width: 500},
	}
	cases := []struct {
		name string
		orig string
		pref string
		want string
	}{
		{"codes first", "ja", "ja,zh", "/ja.jpg"},
		{"codes second", "ja", "ko,zh", "/zh2.jpg"},
		{"codes later", "ja", "ko,fr", "/fr.jpg"},
		{"codes fallback textless", "ja", "ko", "/none.jpg"},
		{"original", "ja", "original", "/ja.jpg"},
		{"original to textless", "de", "original", "/none.jpg"},
		{"textless first", "ja", "textless", "/none.jpg"},
		{"tie wider wins", "ja", "zh", "/zh2.jpg"},
		{"empty list", "ja", "zh", ""},
	}
	for _, tc := range cases {
		imgs := images
		if tc.name == "empty list" {
			imgs = nil
		}
		if got := PickPoster(imgs, tc.orig, tc.pref); got != tc.want {
			t.Errorf("%s: PickPoster = %q, want %q", tc.name, got, tc.want)
		}
	}

	// 无字优先：没有无字图时退回原语言，不直接拿中文。
	noTextless := []Image{
		{FilePath: "/zh.jpg", ISO6391: "zh", VoteAverage: 9},
		{FilePath: "/ja.jpg", ISO6391: "ja", VoteAverage: 1},
	}
	if got := PickPoster(noTextless, "ja", "textless"); got != "/ja.jpg" {
		t.Fatalf("textless fallback = %q, want orig ja", got)
	}
	// 指定语言全缺时回退链：无字 → 原语言 → 英文 → 任意。
	noZh := []Image{
		{FilePath: "/ja.jpg", ISO6391: "ja", VoteAverage: 9},
		{FilePath: "/en.jpg", ISO6391: "en", VoteAverage: 1},
	}
	if got := PickPoster(noZh, "ja", "zh"); got != "/ja.jpg" {
		t.Fatalf("codes orig fallback = %q, want ja", got)
	}
	onlyFr := []Image{{FilePath: "/fr.jpg", ISO6391: "fr", VoteAverage: 1}}
	if got := PickPoster(onlyFr, "ja", "zh"); got != "/fr.jpg" {
		t.Fatalf("codes any fallback = %q, want fr", got)
	}
}

func TestPickPosterFromInfo(t *testing.T) {
	info := &PosterInfo{
		PosterPath:       "/fallback.jpg",
		OriginalLanguage: "ja",
		Images: ImageSet{Posters: []Image{
			{FilePath: "/ja.jpg", ISO6391: "ja", VoteAverage: 2},
		}},
	}
	if got := PickPosterFromInfo(info, "original"); got != "/ja.jpg" {
		t.Fatalf("PickPosterFromInfo = %q", got)
	}
	info.Images.Posters = nil
	if got := PickPosterFromInfo(info, "original"); got != "/fallback.jpg" {
		t.Fatalf("PickPosterFromInfo fallback = %q", got)
	}
	if got := PickPosterFromInfo(nil, "original"); got != "" {
		t.Fatalf("PickPosterFromInfo(nil) = %q", got)
	}
}

// MovieWith/TVWith 要同时把元数据语言传成 language，并按海报偏好决定是否带
// include_image_language：「原语言」请求全量图片，「指定语言」只请求目标语言。
func TestMovieWithLanguageAndPosterImages(t *testing.T) {
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/movie/7":
			_, _ = w.Write([]byte(`{"id":7,"title":"タイトル","overview":"概要","poster_path":"/fallback.jpg",
				"original_language":"ja","images":{"posters":[
					{"file_path":"/ja.jpg","iso_639_1":"ja","vote_average":5,"width":500},
					{"file_path":"/zh.jpg","iso_639_1":"zh","vote_average":9,"width":500}
				]}}`))
		case "/tv/9":
			_, _ = w.Write([]byte(`{"id":9,"name":"ドラマ","overview":"あらすじ","poster_path":"",
				"original_language":"ja","images":{"posters":[
					{"file_path":"/tv-ja.jpg","iso_639_1":"ja","vote_average":5,"width":500}
				]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New([]string{"key"}, "zh-CN", srv.URL, srv.URL, "", nil)

	// 原语言海报 + 日文元数据：不带 include_image_language，取全部语言图片。
	m, err := c.MovieWith(context.Background(), "7", DetailOptions{Language: "ja-JP", AllImages: true})
	if err != nil {
		t.Fatalf("MovieWith: %v", err)
	}
	if m.Title != "タイトル" || m.OriginalLanguage != "ja" {
		t.Fatalf("movie = %+v", m)
	}
	if got := PickPosterFromInfo(&PosterInfo{PosterPath: m.PosterPath, OriginalLanguage: m.OriginalLanguage, Images: m.Images}, "original"); got != "/ja.jpg" {
		t.Fatalf("picked poster = %q, want /ja.jpg", got)
	}
	if len(queries) != 1 {
		t.Fatalf("requests = %d, want 1", len(queries))
	}
	if got := queries[0].Get("language"); got != "ja-JP" {
		t.Fatalf("language = %q, want ja-JP", got)
	}
	if _, has := queries[0]["include_image_language"]; has {
		t.Fatalf("AllImages should omit include_image_language: %v", queries[0])
	}

	// 指定语言：带 include_image_language，语言顺序按偏好 + 英文 + 无字。
	queries = nil
	opt := PosterDetailOptions("ja,zh")
	opt.Language = "zh-CN"
	tv, err := c.TVWith(context.Background(), "9", opt)
	if err != nil {
		t.Fatalf("TVWith: %v", err)
	}
	if tv.Name != "ドラマ" || len(tv.Images.Posters) != 1 {
		t.Fatalf("tv = %+v", tv)
	}
	if got := queries[0].Get("include_image_language"); got != "ja,zh,en,null" {
		t.Fatalf("include_image_language = %q", got)
	}
	if got := queries[0].Get("language"); got != "zh-CN" {
		t.Fatalf("tv language = %q", got)
	}
}
