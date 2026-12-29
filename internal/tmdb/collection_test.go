package tmdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMovieCollectionAndCollectionDetails(t *testing.T) {
	var collectionLangs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/movie/55":
			_, _ = w.Write([]byte(`{"id":55,"title":"电影","belongs_to_collection":{"id":10,"name":"系列","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}}`))
		case "/movie/56":
			_, _ = w.Write([]byte(`{"id":56,"title":"独立电影","belongs_to_collection":null}`))
		case "/collection/10":
			lang := r.URL.Query().Get("language")
			collectionLangs = append(collectionLangs, lang)
			if lang == "zh-CN" {
				// 中文有名字但缺简介，应触发备用语言补齐。
				_, _ = w.Write([]byte(`{"id":10,"name":"系列","overview":"","poster_path":"/cp.jpg","backdrop_path":"/cb.jpg","parts":[{"id":55,"title":"电影","release_date":"2001-01-01","poster_path":"/mp.jpg"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":10,"name":"Series","overview":"English overview","poster_path":"/cp.jpg"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)

	ref, err := c.MovieCollection(context.Background(), "55")
	if err != nil {
		t.Fatalf("MovieCollection: %v", err)
	}
	if ref == nil || ref.ID != 10 || ref.Name != "系列" || ref.PosterPath != "/p.jpg" || ref.BackdropPath != "/b.jpg" {
		t.Fatalf("ref = %+v", ref)
	}
	// 独立影片（belongs_to_collection 为 null）返回 nil, nil，不当作错误。
	if ref, err := c.MovieCollection(context.Background(), "56"); err != nil || ref != nil {
		t.Fatalf("standalone ref = %+v, err = %v", ref, err)
	}

	col, err := c.Collection(context.Background(), "10")
	if err != nil {
		t.Fatalf("Collection: %v", err)
	}
	if col.Name != "系列" {
		t.Fatalf("name = %q, want 系列 (primary language kept)", col.Name)
	}
	if col.Overview != "English overview" {
		t.Fatalf("overview = %q, want fallback English overview", col.Overview)
	}
	if col.PosterPath != "/cp.jpg" || col.BackdropPath != "/cb.jpg" || len(col.Parts) != 1 || col.Parts[0].ID != 55 {
		t.Fatalf("collection = %+v", col)
	}
	// 第一次用主语言，缺简介后再用备用语言请求一次。
	if len(collectionLangs) != 2 || collectionLangs[0] != "zh-CN" {
		t.Fatalf("collection languages = %v", collectionLangs)
	}

	// 主语言字段齐全时不发备用请求。
	collectionLangs = nil
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		collectionLangs = append(collectionLangs, r.URL.Query().Get("language"))
		_, _ = w.Write([]byte(`{"id":20,"name":"完整","overview":"简介","poster_path":"/x.jpg"}`))
	}))
	defer srv2.Close()
	c2 := New([]string{"k"}, "zh-CN", srv2.URL, srv2.URL, "", nil)
	if col, err := c2.Collection(context.Background(), "20"); err != nil || col.Name != "完整" || col.Overview != "简介" {
		t.Fatalf("complete collection = %+v, err = %v", col, err)
	}
	if len(collectionLangs) != 1 {
		t.Fatalf("should not request fallback language, got %v", collectionLangs)
	}
}
