package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// logo 优先中文，其次英文，再次无语言版本。
func TestPickLogo(t *testing.T) {
	logos := []Image{
		{FilePath: "/en.png", ISO6391: "en"},
		{FilePath: "/none.png"},
		{FilePath: "/zh.png", ISO6391: "zh"},
	}
	if got := PickLogo(logos, "zh-CN"); got != "/zh.png" {
		t.Fatalf("zh logo = %q", got)
	}
	if got := PickLogo(logos, "ja-JP"); got != "/en.png" {
		t.Fatalf("fallback logo = %q, want en", got)
	}
	if got := PickLogo([]Image{{FilePath: "/only.png"}}, "zh-CN"); got != "/only.png" {
		t.Fatalf("only logo = %q", got)
	}
	if got := PickLogo(nil, "zh-CN"); got != "" {
		t.Fatalf("empty logos = %q", got)
	}
}

func TestImageExt(t *testing.T) {
	if imageExt("/abc.png") != ".png" || imageExt("/abc.PNG") != ".png" {
		t.Fatal("png should keep png extension")
	}
	if imageExt("/abc.svg") != ".svg" {
		t.Fatal("svg should keep svg extension")
	}
	if imageExt("/abc.jpg") != ".jpg" {
		t.Fatal("jpg should stay jpg")
	}
}

// 第一个 key 返回 429 时自动换下一个。
func TestClientRotatesKeysOn429(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("api_key")
		seen = append(seen, key)
		if key == "bad" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":42}`))
	}))
	defer srv.Close()

	c := New([]string{"bad", "good"}, "zh-CN", srv.URL, srv.URL, "", nil)
	var out struct {
		ID int `json:"id"`
	}
	if err := c.get(context.Background(), "/movie/1", url.Values{}, &out); err != nil {
		t.Fatalf("get: %v", err)
	}
	if out.ID != 42 {
		t.Fatalf("id = %d, want 42", out.ID)
	}
	if len(seen) != 2 {
		t.Fatalf("attempts = %d, want 2 (%v)", len(seen), seen)
	}
}

// 多 key 时按轮询顺序使用。
func TestClientRoundRobin(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query().Get("api_key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	defer srv.Close()

	c := New([]string{"k1", "k2"}, "zh-CN", srv.URL, srv.URL, "", nil)
	var out struct {
		ID int `json:"id"`
	}
	for i := 0; i < 2; i++ {
		if err := c.get(context.Background(), "/movie/1", url.Values{}, &out); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 || seen[0] == seen[1] {
		t.Fatalf("keys = %v, want alternating", seen)
	}
}

// 分级按 CN/HK/TW/US... 的顺序挑第一个非空值。
func TestCertificationPriority(t *testing.T) {
	m := &Movie{ReleaseDates: ReleaseDateList{Results: []CountryRelease{
		{ISO3166: "US", ReleaseDates: []ReleaseDate{{Certification: "PG-13"}}},
		{ISO3166: "HK", ReleaseDates: []ReleaseDate{{Certification: "IIA"}}},
		{ISO3166: "CN", ReleaseDates: []ReleaseDate{{Certification: ""}}},
	}}}
	if got := m.Certification(); got != "IIA" {
		t.Fatalf("certification = %q, want IIA", got)
	}
}

func TestContentRating(t *testing.T) {
	tv := &TV{ContentRatings: RatingList{Results: []CountryRating{
		{ISO3166: "US", Rating: "TV-MA"},
		{ISO3166: "JP", Rating: "R15+"},
	}}}
	if got := tv.ContentRating(); got != "TV-MA" {
		t.Fatalf("content rating = %q, want TV-MA", got)
	}
	if (&TV{}).ContentRating() != "" {
		t.Fatal("empty ratings should return empty")
	}
}

// 电影详情一次请求同时取 credits 和 release_dates，不再额外多发请求。
func TestMovieRequestsReleaseDates(t *testing.T) {
	var q url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"title":"Test","overview":"plot","release_dates":{"results":[{"iso_3166_1":"US","release_dates":[{"certification":"R"}]}]}}`))
	}))
	defer srv.Close()

	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)
	m, err := c.Movie(context.Background(), "1")
	if err != nil {
		t.Fatal(err)
	}
	if got := q.Get("append_to_response"); got != "credits,release_dates,images" {
		t.Fatalf("append_to_response = %q", got)
	}
	if got := q.Get("include_image_language"); got != "zh,en,null" {
		t.Fatalf("include_image_language = %q", got)
	}
	if got := m.Certification(); got != "R" {
		t.Fatalf("certification = %q, want R", got)
	}
}

// 主语言缺简介时用备用语言补空字段，已有标题不被覆盖。
func TestMovieFallbackLanguage(t *testing.T) {
	var langs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := r.URL.Query().Get("language")
		langs = append(langs, lang)
		w.Header().Set("Content-Type", "application/json")
		switch lang {
		case "zh-CN":
			_, _ = w.Write([]byte(`{"id":1,"title":"中国名","overview":""}`))
		case "zh-TW":
			_, _ = w.Write([]byte(`{"id":1,"title":"中國名","overview":"繁體簡介"}`))
		default:
			_, _ = w.Write([]byte(`{"id":1,"title":"English","overview":"plot"}`))
		}
	}))
	defer srv.Close()

	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)
	m, err := c.Movie(context.Background(), "1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "中国名" {
		t.Fatalf("title = %q, want 中国名", m.Title)
	}
	if m.Overview != "繁體簡介" {
		t.Fatalf("overview = %q, want 繁體簡介", m.Overview)
	}
	if len(langs) != 2 || langs[1] != "zh-TW" {
		t.Fatalf("languages = %v, want [zh-CN zh-TW]", langs)
	}
}

func TestSearch(t *testing.T) {
	var gotPath, gotQuery, gotYear string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("query")
		gotYear = r.URL.Query().Get("first_air_date_year")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":123,"name":"装備仔","original_name":"Sousou","first_air_date":"2024-10-02","overview":"x","poster_path":"/p.jpg","vote_average":7.4}]}`))
	}))
	defer srv.Close()

	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)
	results, err := c.Search(context.Background(), "tv", "装備仔", "2024")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if gotPath != "/search/tv" || gotQuery != "装備仔" || gotYear != "2024" {
		t.Fatalf("request = %s %q %q", gotPath, gotQuery, gotYear)
	}
	if len(results) != 1 || results[0].ID != 123 || results[0].Name != "装備仔" {
		t.Fatalf("results = %+v", results)
	}
	if got := c.ImageURL("/p.jpg", "w185"); got != srv.URL+"/w185/p.jpg" {
		t.Fatalf("image url = %q", got)
	}
}

func TestRedactAPIKey(t *testing.T) {
	err := redactAPIKey(errors.New(`Get "https://api.themoviedb.org/3/movie/1?api_key=secret-key&language=zh-CN": Proxy Authentication Required`))
	if strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("api key leaked: %s", err)
	}
	if !strings.Contains(err.Error(), "api_key=***") {
		t.Fatalf("api key not redacted: %s", err)
	}
	if redactAPIKey(nil) != nil {
		t.Fatal("nil should stay nil")
	}
}

func TestPickLanguageImage(t *testing.T) {
	images := []Image{
		{FilePath: "/en.jpg", ISO6391: "en", VoteAverage: 5.5, Width: 1000},
		{FilePath: "/none.jpg", ISO6391: "", VoteAverage: 5.9, Width: 1920},
		{FilePath: "/zh-low.jpg", ISO6391: "zh", VoteAverage: 5.0, Width: 1000},
		{FilePath: "/zh-high.jpg", ISO6391: "zh", VoteAverage: 5.6, Width: 2000},
	}
	if got := PickLanguageImage(images, "zh-CN"); got != "/zh-high.jpg" {
		t.Fatalf("zh image = %q, want /zh-high.jpg", got)
	}
	// 没有中文时优先无字图，而不是英文。
	if got := PickLanguageImage(images[:2], "zh-CN"); got != "/none.jpg" {
		t.Fatalf("no zh fallback = %q, want /none.jpg", got)
	}
	if got := PickLanguageImage(images[:1], "zh-CN"); got != "/en.jpg" {
		t.Fatalf("en fallback = %q, want /en.jpg", got)
	}
	// 同一语言内评分相同取分辨率更宽的。
	tie := []Image{
		{FilePath: "/a.jpg", ISO6391: "zh", VoteAverage: 5, Width: 1000},
		{FilePath: "/b.jpg", ISO6391: "zh", VoteAverage: 5, Width: 2000},
	}
	if got := PickLanguageImage(tie, "zh-CN"); got != "/b.jpg" {
		t.Fatalf("tie image = %q, want /b.jpg", got)
	}
	if got := PickLanguageImage(nil, "zh-CN"); got != "" {
		t.Fatalf("empty images = %q", got)
	}
}

func TestCollectionImageSet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collection/10/images" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if !strings.Contains(r.URL.Query().Get("include_image_language"), "zh") {
			t.Errorf("include_image_language = %q", r.URL.Query().Get("include_image_language"))
		}
		_, _ = w.Write([]byte(`{"id":10,
			"posters":[{"file_path":"/zh1.jpg","iso_639_1":"zh","vote_average":5.5,"width":2000}],
			"backdrops":[{"file_path":"/bd.jpg","iso_639_1":null,"vote_average":5.0,"width":1920}]}`))
	}))
	defer srv.Close()
	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)
	set, err := c.CollectionImageSet(context.Background(), "10")
	if err != nil {
		t.Fatal(err)
	}
	if got := PickLanguageImage(set.Posters, "zh-CN"); got != "/zh1.jpg" {
		t.Fatalf("poster = %q", got)
	}
	if got := PickLanguageImage(set.Backdrops, "zh-CN"); got != "/bd.jpg" {
		t.Fatalf("backdrop = %q", got)
	}
}
