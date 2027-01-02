package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lime/internal/store"
)

// 玩法层（v1.25）接口测试：抽片机 / 追剧日历 / 观影年报 / AI 找片 / 分享页 /
// 一起看 / PWA / 设置项。多数断言只验证对外契约，不锁死内部实现。

func seedFunLibrary(t *testing.T, env *testEnv) *store.Library {
	t.Helper()
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/fun-movie", "movies")
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func seedFunMovies(t *testing.T, env *testEnv, libID string) {
	t.Helper()
	ctx := context.Background()
	items := []*store.Item{
		{ID: "m-hit", LibraryID: libID, ParentID: libID, Type: store.TypeMovie, Name: "星际穿越",
			SortName: "a", Genres: `["科幻","冒险"]`, ProductionYear: 2014, CommunityRating: 8.6,
			Overview: "穿越虫洞寻找新家园。"},
		{ID: "m-low", LibraryID: libID, ParentID: libID, Type: store.TypeMovie, Name: "普通电影",
			SortName: "b", Genres: `["剧情"]`, ProductionYear: 2022, CommunityRating: 5.1},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
}

func decodeJSONMap(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode json: %v; body=%s", err, body)
	}
	return out
}

func TestWebRandomEndpoint(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}

	rr := f.do(http.MethodGet, "/web/api/random?libraryId="+lib.ID+"&type=movie&genre=%E7%A7%91%E5%B9%BB&minRating=8&limit=5", nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got := decodeJSONMap(t, rr.Body.Bytes())
	items, _ := got["Items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v, want only m-hit", items)
	}
	first, _ := items[0].(map[string]any)
	if first["Id"] != "m-hit" {
		t.Fatalf("first id = %v, want m-hit", first["Id"])
	}

	// exclude 排除已抽到的条目；limit 默认 9。
	rr = f.do(http.MethodGet, "/web/api/random?libraryId="+lib.ID+"&exclude=m-hit,m-low", nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("exclude status = %d", rr.Code)
	}
	if items, _ := decodeJSONMap(t, rr.Body.Bytes())["Items"].([]any); len(items) != 0 {
		t.Fatalf("excluded items = %v, want none", items)
	}

	// 未知媒体库只是抽不到片子（未配置库权限时所有库可见）；未登录 401。
	if rr := f.do(http.MethodGet, "/web/api/random?libraryId=nope", nil, tok); rr.Code != http.StatusOK {
		t.Fatalf("unknown library status = %d, want 200", rr.Code)
	} else if items, _ := decodeJSONMap(t, rr.Body.Bytes())["Items"].([]any); len(items) != 0 {
		t.Fatalf("unknown library items = %v, want none", items)
	}
	if rr := f.do(http.MethodGet, "/web/api/random", nil, ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", rr.Code)
	}
}

func TestWebRandomRespectsParentalRating(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	items := []*store.Item{
		{ID: "rk1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "儿童片", SortName: "a", OfficialRating: "PG"},
		{ID: "rk2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "未分级动画", SortName: "b"},
		{ID: "rk3", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "惊悚片", SortName: "c", OfficialRating: "R"},
		{ID: "rk4", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "限制级", SortName: "d", OfficialRating: "NC-17"},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		// UpsertItem 不直接写 rating_score，分级由刮削完成后的更新写入。
		if it.OfficialRating != "" {
			if err := env.db.UpdateItemRating(ctx, it.ID, it.OfficialRating); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := env.db.SetUserMaxRating(ctx, user.ID, 2); err != nil {
		t.Fatal(err)
	}
	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodGet, "/web/api/random?libraryId="+lib.ID+"&type=movie&limit=9", nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	list, _ := decodeJSONMap(t, rr.Body.Bytes())["Items"].([]any)
	if len(list) != 2 {
		t.Fatalf("visible items = %v, want rk1 + rk2（受限账号也应抽满可见候选）", list)
	}
	for _, raw := range list {
		id, _ := raw.(map[string]any)["Id"].(string)
		if id != "rk1" && id != "rk2" {
			t.Fatalf("restricted item leaked: %s", id)
		}
	}
}

func TestWebCalendarAndICS(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib, err := env.db.UpsertLibrary(ctx, "剧集", "/strm/fun-tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "漫长季节", SortName: "a"},
		{ID: "s2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "已完结剧", SortName: "b"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 1, ParentIndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 2, ParentIndexNumber: 1},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
	for _, id := range []string{"s1", "s2"} {
		if err := env.db.SetFavorite(ctx, user.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
	if err := env.db.UpsertSeriesAir(ctx, &store.SeriesAir{
		ItemID: "s1", Status: "Returning Series",
		NextAirDate: "2099-01-05", NextSeason: 1, NextEpisode: 3, NextName: "第三集",
		LastAirDate: recent, LastSeason: 1, LastEpisode: 2, LastName: "第二集",
		UpdatedAt: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodGet, "/web/api/calendar", nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("calendar status = %d, body = %s", rr.Code, rr.Body.String())
	}
	data := decodeJSONMap(t, rr.Body.Bytes())
	entries, _ := data["Entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	first, _ := entries[0].(map[string]any)
	if first["SeriesId"] != "s1" || first["NextAirDate"] != "2099-01-05" {
		t.Fatalf("first entry = %v, want s1 2099-01-05", first)
	}
	if first["Arrived"] != true || first["Fresh"] != true || first["NextArrived"] != false {
		t.Fatalf("flags = arrived:%v fresh:%v next:%v", first["Arrived"], first["Fresh"], first["NextArrived"])
	}

	rr = f.do(http.MethodGet, "/web/api/calendar.ics?api_key="+url.QueryEscape(tok), nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("ics status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "text/calendar") {
		t.Fatalf("content-type = %q", ct)
	}
	ics := rr.Body.String()
	for _, want := range []string{
		"BEGIN:VCALENDAR", "BEGIN:VEVENT", "DTSTART;VALUE=DATE:20990105",
		"SUMMARY:《漫长季节》S01E03 第三集", "END:VCALENDAR",
	} {
		if !strings.Contains(ics, want) {
			t.Errorf("ics missing %q\n%s", want, ics)
		}
	}
	if strings.Count(ics, "BEGIN:VEVENT") != 1 {
		t.Errorf("ics events = %d, want 1 (only series with NextAirDate)", strings.Count(ics, "BEGIN:VEVENT"))
	}
}

func TestWatchReportEndpoint(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	now := time.Now()
	if err := env.db.AddWatchTime(ctx, store.WatchIncrement{UserID: user.ID, ItemID: "m-hit", Seconds: 3600, Played: true, At: now}); err != nil {
		t.Fatal(err)
	}
	// 另一年的数据不应混进今年的报告。
	if err := env.db.AddWatchTime(ctx, store.WatchIncrement{UserID: user.ID, ItemID: "m-low", Seconds: 7200, At: now.AddDate(-1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	// 同一部片去年也看过：今年报告的条目时长 / 类型偏好只能算今年的 3600 秒。
	if err := env.db.AddWatchTime(ctx, store.WatchIncrement{UserID: user.ID, ItemID: "m-hit", Seconds: 5000, At: now.AddDate(-1, 0, 0)}); err != nil {
		t.Fatal(err)
	}

	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodGet, fmt.Sprintf("/web/api/report?year=%d", now.Year()), nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("report status = %d, body = %s", rr.Code, rr.Body.String())
	}
	rep := decodeJSONMap(t, rr.Body.Bytes())
	if int(rep["Year"].(float64)) != now.Year() {
		t.Fatalf("year = %v", rep["Year"])
	}
	if int64(rep["TotalSeconds"].(float64)) != 3600 || int(rep["Plays"].(float64)) != 1 {
		t.Fatalf("total = %v plays = %v, want 3600 / 1", rep["TotalSeconds"], rep["Plays"])
	}
	top, _ := rep["TopItems"].([]any)
	if len(top) != 1 {
		t.Fatalf("top items = %v, want 1", top)
	}
	if item, _ := top[0].(map[string]any)["Item"].(map[string]any); item == nil || item["Id"] != "m-hit" {
		t.Fatalf("top item = %v", top[0])
	}
	if sec := int64(top[0].(map[string]any)["Seconds"].(float64)); sec != 3600 {
		t.Fatalf("top item seconds = %d, want 3600 (only this year's watch)", sec)
	}
	genres, _ := rep["Genres"].([]any)
	if len(genres) != 2 {
		t.Fatalf("genres = %v, want 2 buckets", genres)
	}
	foundSciFi := false
	for _, g := range genres {
		bucket, _ := g.(map[string]any)
		if bucket["Name"] == "科幻" && int64(bucket["Seconds"].(float64)) == 3600 {
			foundSciFi = true
		}
	}
	if !foundSciFi {
		t.Fatalf("genres = %v, want 科幻 3600", genres)
	}
	badges, _ := rep["Badges"].([]any)
	if len(badges) == 0 || badges[0].(map[string]any)["Earned"] != true {
		t.Fatalf("badges = %v, want first earned", badges)
	}
	// 非法年份回退到当前年份。
	rr = f.do(http.MethodGet, "/web/api/report?year=1900", nil, tok)
	if rr.Code != http.StatusOK || int(decodeJSONMap(t, rr.Body.Bytes())["Year"].(float64)) != now.Year() {
		t.Fatalf("invalid year fallback status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestRecordWatchTimeGuards(t *testing.T) {
	env, user, _ := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	if err := env.db.UpsertPlaybackSession(ctx, &store.PlaybackSession{
		ID: "sess", UserID: user.ID, ItemID: "m-hit", PositionTicks: 100 * 10_000_000,
	}); err != nil {
		t.Fatal(err)
	}

	// 正常心跳：位置差 60 秒，计入。
	env.api.recordWatchTime(ctx, user.ID, "m-hit", "sess", playbackProgress, 160*10_000_000, false)
	// 拖动进度：位置差 840 秒，超过单步上限，不计。
	env.api.recordWatchTime(ctx, user.ID, "m-hit", "sess", playbackProgress, 1000*10_000_000, false)
	// 开始事件不按位置差计时。
	env.api.recordWatchTime(ctx, user.ID, "m-hit", "sess", playbackStart, 2000*10_000_000, false)
	// 第一次标记看完：只记一次看完。
	env.api.recordWatchTime(ctx, user.ID, "m-hit", "sess", playbackStop, 0, true)

	today := time.Now().Format("2006-01-02")
	days, err := env.db.WatchDays(ctx, user.ID, today, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || days[0].Seconds != 60 || days[0].Plays != 1 {
		t.Fatalf("days = %+v, want 60s and 1 play", days)
	}
}

func TestAISettingsPersistAndMask(t *testing.T) {
	f := newUserFixture(t)
	rr := f.do(http.MethodPut, "/web/api/settings", map[string]any{
		"AISearchEnabled": true, "AISearchBaseURL": "https://api.example.com/v1/",
		"AISearchModel": "test-model", "AISearchAPIKey": "sk-ai-secret-1234",
	}, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("put status = %d, body = %s", rr.Code, rr.Body.String())
	}
	rr = f.do(http.MethodGet, "/web/api/settings", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("get status = %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "sk-ai-secret-1234") {
		t.Fatal("settings response leaks AI key")
	}
	got := decodeJSONMap(t, rr.Body.Bytes())
	if got["AISearchEnabled"] != true || got["AISearchBaseURL"] != "https://api.example.com/v1" ||
		got["AISearchModel"] != "test-model" || got["AISearchAPIKeySet"] != true {
		t.Fatalf("settings view = %v", got)
	}
	// 回显占位符不能覆盖真实 key。
	rr = f.do(http.MethodPut, "/web/api/settings", map[string]any{
		"AISearchModel": "next-model", "AISearchAPIKey": maskedSecret,
	}, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("put masked status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if key, _ := f.env.db.GetSetting(context.Background(), "ai_search_api_key"); key != "sk-ai-secret-1234" {
		t.Fatalf("stored key = %q, want preserved", key)
	}
	// 非法地址被拒绝。
	rr = f.do(http.MethodPut, "/web/api/settings", map[string]any{"AISearchBaseURL": "ftp://x"}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad url status = %d, want 400", rr.Code)
	}
}

func TestParseAIFilter(t *testing.T) {
	f := parseAIFilter("好的：\n```json\n" +
		`{"keywords":["太空","太空",""],"type":"电影","genres":["科幻","科幻"],` +
		`"year_from":2025,"year_to":2000,"min_rating":12,"person":"诺兰"}` + "\n```")
	if f.Type != store.TypeMovie || len(f.Keywords) != 1 || f.Keywords[0] != "太空" ||
		len(f.Genres) != 1 || f.Genres[0] != "科幻" || f.YearFrom != 2000 || f.YearTo != 2025 ||
		f.MinRating != 10 || f.Person != "诺兰" {
		t.Fatalf("filter = %+v", f)
	}
	if tv := parseAIFilter(`{"type":"tv"}`); tv.Type != store.TypeSeries {
		t.Fatalf("tv type = %q", tv.Type)
	}
	if bad := parseAIFilter("not json"); len(bad.Keywords) != 0 || bad.Type != "" || bad.MinRating != 0 {
		t.Fatalf("bad filter = %+v", bad)
	}
}

func TestSanitizeAIGenres(t *testing.T) {
	f := &aiSearchFilter{Genres: []string{"科幻片", "不存在", "动作", "动作", "Drama"}}
	sanitizeAIGenres(f, []string{"科幻", "动作", "剧情"})
	if len(f.Genres) != 2 || f.Genres[0] != "科幻" || f.Genres[1] != "动作" {
		t.Fatalf("sanitized genres = %v, want [科幻 动作]", f.Genres)
	}
	// 片库没有任何类型时不动原始结果。
	g := &aiSearchFilter{Genres: []string{"科幻"}}
	sanitizeAIGenres(g, nil)
	if len(g.Genres) != 1 || g.Genres[0] != "科幻" {
		t.Fatalf("nil real genres = %v, want unchanged", g.Genres)
	}
}

func TestWebAISearchFlow(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}

	// 未配置时明确拒绝。
	rr := f.do(http.MethodPost, "/web/api/ai/search", map[string]any{"Query": "找一部科幻片"}, tok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unconfigured status = %d, want 400", rr.Code)
	}

	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-ai-test" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		content := `{"keywords":["星际穿越"],"type":"Movie","genres":["科幻"],"min_rating":8}`
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + mustJSONString(content) + `}}]}`))
	}))
	defer stub.Close()

	for key, val := range map[string]string{
		"ai_search_enabled": "1", "ai_search_base_url": stub.URL,
		"ai_search_api_key": "sk-ai-test", "ai_search_model": "test-model",
	} {
		if err := env.db.SetSetting(ctx, key, val); err != nil {
			t.Fatal(err)
		}
	}
	rr = f.do(http.MethodPost, "/web/api/ai/search", map[string]any{"Query": "找一部诺兰的科幻片"}, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("ai search status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got := decodeJSONMap(t, rr.Body.Bytes())
	filter, _ := got["Filter"].(map[string]any)
	if filter == nil || filter["type"] != "Movie" || filter["min_rating"].(float64) != 8 {
		t.Fatalf("filter = %v", got["Filter"])
	}
	items, _ := got["Items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["Id"] != "m-hit" {
		t.Fatalf("items = %v, want m-hit only", items)
	}

	// 模型回一段纯文本（不是 JSON 对象）时必须明确报错，不能当成「没有条件」
	// 然后把整库按评分最高的片子返回，让用户误以为这些就是匹配结果。
	badStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"抱歉，我只能帮你找片"}}]}`))
	}))
	defer badStub.Close()
	if err := env.db.SetSetting(ctx, "ai_search_base_url", badStub.URL); err != nil {
		t.Fatal(err)
	}
	rr = f.do(http.MethodPost, "/web/api/ai/search", map[string]any{"Query": "讲个笑话"}, tok)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("non-json model output status = %d, want 502; body = %s", rr.Code, rr.Body.String())
	}
}

func mustJSONString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestSharePageSignature(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}

	rr := f.do(http.MethodPost, "/web/api/share/m-hit", nil, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("share status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got := decodeJSONMap(t, rr.Body.Bytes())
	path, _ := got["Path"].(string)
	if !strings.HasPrefix(path, "/share/m-hit?k=") {
		t.Fatalf("share path = %q", path)
	}

	// 无需登录即可打开分享页，含转义后的 OG 元信息。
	rr = f.do(http.MethodGet, path, nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("share page status = %d, body = %s", rr.Code, rr.Body.String())
	}
	page := rr.Body.String()
	for _, want := range []string{`property="og:title"`, "星际穿越 (2014)", "穿越虫洞寻找新家园", "/#/item/m-hit"} {
		if !strings.Contains(page, want) {
			t.Errorf("share page missing %q", want)
		}
	}
	// 带签名的私人分享页不应被搜索引擎收录，也不能让 Referer 把签名带出去。
	if got := rr.Header().Get("X-Robots-Tag"); !strings.Contains(got, "noindex") {
		t.Errorf("X-Robots-Tag = %q, want noindex", got)
	}
	if got := rr.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	// 签名错 / 缺失一律 403；生成分享链接本身需要登录。
	if rr := f.do(http.MethodGet, "/share/m-hit?k=bad", nil, ""); rr.Code != http.StatusForbidden {
		t.Fatalf("bad sig status = %d, want 403", rr.Code)
	}
	if rr := f.do(http.MethodGet, "/share/m-hit", nil, ""); rr.Code != http.StatusForbidden {
		t.Fatalf("missing sig status = %d, want 403", rr.Code)
	}
	if rr := f.do(http.MethodPost, "/web/api/share/m-hit", nil, ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauth share status = %d, want 401", rr.Code)
	}
}

func TestBuildCalendarICSFolding(t *testing.T) {
	name := strings.Repeat("漫长季节", 12) // 48 个汉字，SUMMARY 行远超 75 字节
	ics := buildCalendarICS([]calendarEntry{{
		SeriesID: "s1", Name: name, NextAirDate: "2099-01-05", NextSeason: 1, NextEpisode: 3, NextName: "第三集",
	}}, time.Unix(0, 0).UTC())
	for _, line := range strings.Split(strings.TrimSuffix(ics, "\r\n"), "\r\n") {
		if len(line) > 75 {
			t.Errorf("line exceeds 75 octets (%d): %q", len(line), line)
		}
	}
	// 客户端会先把 "CRLF + 空格" 还原成一行再解析。
	unfolded := strings.ReplaceAll(ics, "\r\n ", "")
	if want := "SUMMARY:《" + name + "》S01E03 第三集"; !strings.Contains(unfolded, want) {
		t.Errorf("unfolded ics missing %q\n%s", want, unfolded)
	}
	for _, want := range []string{"X-PUBLISHED-TTL:PT12H", "REFRESH-INTERVAL;VALUE=DURATION:PT12H", "DTSTART;VALUE=DATE:20990105"} {
		if !strings.Contains(unfolded, want) {
			t.Errorf("ics missing %q", want)
		}
	}
}

func TestTogetherHTTPAndWebSocket(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}

	// 剧集（非单集）不能开房间。
	if err := env.db.UpsertItem(ctx, &store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧"}); err != nil {
		t.Fatal(err)
	}
	if rr := f.do(http.MethodPost, "/web/api/together/rooms", map[string]any{"itemId": "s1"}, tok); rr.Code != http.StatusNotFound {
		t.Fatalf("series room status = %d, want 404", rr.Code)
	}
	rr := f.do(http.MethodPost, "/web/api/together/rooms", map[string]any{"itemId": "m-hit"}, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("create room status = %d, body = %s", rr.Code, rr.Body.String())
	}
	room := decodeJSONMap(t, rr.Body.Bytes())
	code, _ := room["Code"].(string)
	if len(code) != togetherCodeLen || room["ItemId"] != "m-hit" || room["HostName"] != user.Name {
		t.Fatalf("room = %v", room)
	}
	rr = f.do(http.MethodGet, "/web/api/together/rooms/"+code, nil, tok)
	if rr.Code != http.StatusOK || decodeJSONMap(t, rr.Body.Bytes())["hostId"] != user.ID {
		t.Fatalf("get room status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr := f.do(http.MethodGet, "/web/api/together/rooms/ZZZZZ", nil, tok); rr.Code != http.StatusNotFound {
		t.Fatalf("missing room status = %d, want 404", rr.Code)
	}

	srv := httptest.NewServer(env.handler)
	defer srv.Close()
	hostConn := dialWSTest(t, srv.URL, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(tok))
	defer hostConn.close()
	state := hostConn.readEvent(t)
	if state["type"] != "state" || state["hostId"] != user.ID {
		t.Fatalf("initial state = %v", state)
	}

	// 第二位用户加入，两人都收到新状态。
	hash, _ := store.HashPassword("pw")
	bob, err := env.db.CreateUser(ctx, "bob", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	bobTok, err := env.db.CreateToken(ctx, bob.ID, "bob-dev")
	if err != nil {
		t.Fatal(err)
	}
	guestConn := dialWSTest(t, srv.URL, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(bobTok))
	defer guestConn.close()
	if st := guestConn.readEvent(t); st["type"] != "state" || len(st["members"].([]any)) != 2 {
		t.Fatalf("join state = %v", st)
	}
	hostConn.readEvent(t)

	// 成员无权改播放状态，但可以聊天（控制字符被清洗）。
	guestConn.sendJSON(t, map[string]any{"type": "sync", "playing": true, "positionTicks": 500})
	guestConn.sendJSON(t, map[string]any{"type": "chat", "text": "  你好\n 世界  "})
	chat := guestConn.readEvent(t)
	if chat["type"] != "chat" || chat["text"] != "你好 世界" || chat["userId"] != bob.ID {
		t.Fatalf("chat = %v", chat)
	}
	if got := hostConn.readEvent(t); got["type"] != "chat" {
		t.Fatalf("host chat = %v", got)
	}

	// 主持人同步播放，双方收到 playing=true 的状态。
	hostConn.sendJSON(t, map[string]any{"type": "sync", "playing": true, "positionTicks": 12_000_000})
	for _, c := range []*wsTestConn{hostConn, guestConn} {
		st := c.readEvent(t)
		if st["type"] != "state" || st["playing"] != true || st["hostId"] != user.ID {
			t.Fatalf("sync state = %v", st)
		}
	}

	// 主持人断开：成员接管主持人，房间还在。
	hostConn.close()
	st := guestConn.readEvent(t)
	if st["type"] != "state" || st["hostId"] != bob.ID || len(st["members"].([]any)) != 1 {
		t.Fatalf("after host left = %v", st)
	}
	guestConn.close()
}

func TestTogetherChatHistoryAndAccess(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	ctx := context.Background()
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodPost, "/web/api/together/rooms", map[string]any{"itemId": "m-hit"}, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("create room status = %d, body = %s", rr.Code, rr.Body.String())
	}
	code := decodeJSONMap(t, rr.Body.Bytes())["Code"].(string)

	srv := httptest.NewServer(env.handler)
	defer srv.Close()
	host := dialWSTest(t, srv.URL, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(tok))
	defer host.close()
	if st := host.readEvent(t); st["type"] != "state" {
		t.Fatalf("host state = %v", st)
	}
	host.sendJSON(t, map[string]any{"type": "chat", "text": "第一条消息"})
	if m := host.readEvent(t); m["type"] != "chat" || m["text"] != "第一条消息" {
		t.Fatalf("host chat = %v", m)
	}

	// 新成员加入：先收到房间状态，再补发最近的聊天记录。
	hash, _ := store.HashPassword("pw")
	bob, err := env.db.CreateUser(ctx, "bob-history", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	bobTok, err := env.db.CreateToken(ctx, bob.ID, "bob-history-dev")
	if err != nil {
		t.Fatal(err)
	}
	guest := dialWSTest(t, srv.URL, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(bobTok))
	defer guest.close()
	if st := guest.readEvent(t); st["type"] != "state" {
		t.Fatalf("guest state = %v", st)
	}
	if m := guest.readEvent(t); m["type"] != "chat" || m["text"] != "第一条消息" || m["userId"] != user.ID {
		t.Fatalf("history chat = %v", m)
	}
	if st := host.readEvent(t); st["type"] != "state" || len(st["members"].([]any)) != 2 {
		t.Fatalf("host broadcast after join = %v", st)
	}

	// 没有该媒体库权限的用户：房间信息按不存在处理，WebSocket 直接 403。
	carol, err := env.db.CreateUser(ctx, "carol-nolib", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	otherLib, err := env.db.UpsertLibrary(ctx, "其他", "/strm/fun-other", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetLibraryAccess(ctx, carol.ID, []string{otherLib.ID}); err != nil {
		t.Fatal(err)
	}
	carolTok, err := env.db.CreateToken(ctx, carol.ID, "carol-dev")
	if err != nil {
		t.Fatal(err)
	}
	if rr := f.do(http.MethodGet, "/web/api/together/rooms/"+code, nil, carolTok); rr.Code != http.StatusNotFound {
		t.Fatalf("no-access room info status = %d, want 404", rr.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(carolTok), nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	denyRR := httptest.NewRecorder()
	env.handler.ServeHTTP(denyRR, req)
	if denyRR.Code != http.StatusForbidden {
		t.Fatalf("no-access ws status = %d, want 403; body=%s", denyRR.Code, denyRR.Body.String())
	}
}

func TestTogetherChatRateLimit(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib := seedFunLibrary(t, env)
	seedFunMovies(t, env, lib.ID)
	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodPost, "/web/api/together/rooms", map[string]any{"itemId": "m-hit"}, tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("create room status = %d, body = %s", rr.Code, rr.Body.String())
	}
	code := decodeJSONMap(t, rr.Body.Bytes())["Code"].(string)
	srv := httptest.NewServer(env.handler)
	defer srv.Close()
	host := dialWSTest(t, srv.URL, "/web/api/together/ws?room="+code+"&token="+url.QueryEscape(tok))
	defer host.close()
	if st := host.readEvent(t); st["type"] != "state" {
		t.Fatalf("host state = %v", st)
	}
	for i := 1; i <= togetherChatBurst+2; i++ {
		host.sendJSON(t, map[string]any{"type": "chat", "text": fmt.Sprintf("消息%d", i)})
	}
	for i := 1; i <= togetherChatBurst; i++ {
		m := host.readEvent(t)
		if m["type"] != "chat" || m["text"] != fmt.Sprintf("消息%d", i) {
			t.Fatalf("chat %d = %v", i, m)
		}
	}
	// 超过时间窗配额的刷屏消息直接丢弃，不再广播。
	if extra, ok := host.tryReadEvent(400 * time.Millisecond); ok {
		t.Fatalf("flood message should be dropped, got %v", extra)
	}
}

type wsTestConn struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
}

func dialWSTest(t *testing.T, base, path string) *wsTestConn {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("ws handshake status = %q, err = %v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	return &wsTestConn{t: t, conn: conn, br: br}
}

func (c *wsTestConn) close() { _ = c.conn.Close() }

func (c *wsTestConn) readEvent(t *testing.T) map[string]any {
	t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	opcode, payload, err := readWSFrame(c.br)
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	if opcode != 0x1 {
		t.Fatalf("opcode = %x, want text", opcode)
	}
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("ws json: %v; payload=%s", err, payload)
	}
	return out
}

// tryReadEvent 在给定时间内尝试读一条事件；超时或无数据返回 false，
// 用于断言「不该再收到消息」。
func (c *wsTestConn) tryReadEvent(d time.Duration) (map[string]any, bool) {
	_ = c.conn.SetReadDeadline(time.Now().Add(d))
	opcode, payload, err := readWSFrame(c.br)
	if err != nil || opcode != 0x1 {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, false
	}
	return out, true
}

func (c *wsTestConn) sendJSON(t *testing.T, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	mask := [4]byte{1, 2, 3, 4}
	frame := []byte{0x81}
	switch n := len(raw); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n < 1<<16:
		frame = append(frame, 0x80|126, byte(n>>8), byte(n))
	default:
		frame = append(frame, 0x80|127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	frame = append(frame, mask[:]...)
	for i, b := range raw {
		frame = append(frame, b^mask[i%4])
	}
	if _, err := c.conn.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func TestPWAManifestAndServiceWorker(t *testing.T) {
	h := newTestHandler(t)

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("manifest content-type = %q", ct)
	}
	man := decodeJSONMap(t, rr.Body.Bytes())
	if man["name"] != "LiMe 私人放映室" || man["short_name"] != "LiMe" || man["display"] != "standalone" || man["start_url"] != "/" {
		t.Fatalf("manifest = %v", man)
	}
	if icons, _ := man["icons"].([]any); len(icons) != 2 {
		t.Fatalf("icons = %v", man["icons"])
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("sw status = %d", rr.Code)
	}
	if rr.Header().Get("Service-Worker-Allowed") != "/" || rr.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw headers = %v", rr.Header())
	}
	if !strings.Contains(rr.Body.String(), "skipWaiting") {
		t.Fatalf("sw body unexpected: %s", rr.Body.String())
	}
}

func TestAISearchBadUpstream(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	ctx := context.Background()
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer stub.Close()
	for key, val := range map[string]string{
		"ai_search_enabled": "1", "ai_search_base_url": stub.URL,
		"ai_search_api_key": "sk-x", "ai_search_model": "m",
	} {
		if err := env.db.SetSetting(ctx, key, val); err != nil {
			t.Fatal(err)
		}
	}
	f := &userFixture{env: env, bobTok: tok}
	rr := f.do(http.MethodPost, "/web/api/ai/search", map[string]any{"Query": "科幻片"}, tok)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("bad upstream status = %d, want 502; body=%s", rr.Code, rr.Body.String())
	}
	// 空描述也拒绝。
	if rr := f.do(http.MethodPost, "/web/api/ai/search", map[string]any{"Query": "  "}, tok); rr.Code != http.StatusBadRequest {
		t.Fatalf("empty query status = %d, want 400", rr.Code)
	}
}
