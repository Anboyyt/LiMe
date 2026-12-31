package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"lime/internal/dto"
	"lime/internal/store"
)

const (
	// 进度心跳单次最多计 90 秒、停止事件最多计 10 分钟：位置差过大通常是拖动进度条，
	// 不能当成「看了这么久」。
	watchStepMaxTicks = int64(90 * 10_000_000)
	watchStopMaxTicks = int64(600 * 10_000_000)
	// 年度报告最多返回的喜好条目 / 类型 / 年代数量。
	reportTopItems   = 8
	reportTopGenres  = 8
	reportTopDecades = 6
)

// recordWatchTime 把一次进度上报折算成观看时长写入统计表。
// 必须在 SavePlaybackProgress 之前调用：要从库里读上一次的位置做差。
func (h *Handler) recordWatchTime(ctx context.Context, userID, itemID, sessionID string, event playbackEvent, position int64, played bool) {
	var seconds int64
	if event != playbackStart && position > 0 {
		if prev, found, err := h.db.PlaybackSessionPosition(ctx, sessionID); err == nil && found {
			delta := position - prev
			limit := watchStepMaxTicks
			if event == playbackStop {
				limit = watchStopMaxTicks
			}
			if delta > 0 && delta <= limit {
				seconds = delta / 10_000_000
			}
		}
	}
	newPlay := false
	if played {
		if states, err := h.db.Playstates(ctx, userID, []string{itemID}); err == nil {
			ps, ok := states[itemID]
			newPlay = !ok || !ps.Played
		}
	}
	if seconds == 0 && !newPlay {
		return
	}
	if err := h.db.AddWatchTime(ctx, store.WatchIncrement{
		UserID: userID, ItemID: itemID, Seconds: seconds, Played: newPlay,
	}); err != nil {
		h.log.Debug("watch time not recorded", "user", userID, "item", itemID, "err", err)
	}
}

type reportItem struct {
	Item     *dto.BaseItemDto `json:"Item"`
	Seconds  int64            `json:"Seconds"`
	Plays    int64            `json:"Plays"`
	Episodes int              `json:"Episodes"`
}

type reportBucket struct {
	Name    string `json:"Name"`
	Seconds int64  `json:"Seconds"`
}

type reportBadge struct {
	Key    string `json:"Key"`
	Name   string `json:"Name"`
	Desc   string `json:"Desc"`
	Detail string `json:"Detail"`
	Earned bool   `json:"Earned"`
}

// watchReport 是年度观影报告的响应体。
type watchReport struct {
	Year          int              `json:"Year"`
	TotalSeconds  int64            `json:"TotalSeconds"`
	DaysWatched   int              `json:"DaysWatched"`
	Plays         int64            `json:"Plays"`
	LongestStreak int              `json:"LongestStreak"`
	CurrentStreak int              `json:"CurrentStreak"`
	NightSeconds  int64            `json:"NightSeconds"`
	Daily         []store.WatchDay `json:"Daily"`
	Hours         [24]int64        `json:"Hours"`
	TopItems      []reportItem     `json:"TopItems"`
	Genres        []reportBucket   `json:"Genres"`
	Decades       []reportBucket   `json:"Decades"`
	Badges        []reportBadge    `json:"Badges"`
}

// webWatchReport 是 GET /web/api/report：当前用户某一年的观影报告。
func (h *Handler) webWatchReport(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	year := time.Now().Year()
	if v := strings.TrimSpace(r.URL.Query().Get("year")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 2000 && n <= 2100 {
			year = n
		}
	}
	ctx := r.Context()
	from := fmt.Sprintf("%d-01-01", year)
	to := fmt.Sprintf("%d-12-31", year)
	days, err := h.db.WatchDays(ctx, user.ID, from, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load watch days failed")
		return
	}
	hours, err := h.db.WatchHours(ctx, user.ID, year)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load watch hours failed")
		return
	}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local).Unix()
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.Local).Unix()
	stats, err := h.db.WatchItemStats(ctx, user.ID, yearStart)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load watch items failed")
		return
	}
	inYear := make([]*store.WatchItemStat, 0, len(stats))
	for _, s := range stats {
		if s.LastAt < yearEnd {
			inYear = append(inYear, s)
		}
	}
	rep := buildWatchReport(year, days, hours, inYear)
	rep.TopItems = h.reportTopItems(r, user, inYear)
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSON(w, http.StatusOK, rep)
}

// reportTopItems 给观看时长最高的若干部条目补上完整 DTO（海报、年份等），
// 前端直接复用卡片渲染。
func (h *Handler) reportTopItems(r *http.Request, user *store.User, stats []*store.WatchItemStat) []reportItem {
	out := make([]reportItem, 0, reportTopItems)
	if len(stats) == 0 {
		return out
	}
	n := min(len(stats), reportTopItems)
	ids := make([]string, 0, n)
	for _, s := range stats[:n] {
		ids = append(ids, s.ItemID)
	}
	byID, err := h.db.ItemsByIDs(r.Context(), ids)
	if err != nil {
		return out
	}
	items := make([]*store.Item, 0, n)
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			items = append(items, it)
		}
	}
	dtos := h.itemsToDto(r, user, items)
	byDto := make(map[string]*dto.BaseItemDto, len(dtos))
	for _, d := range dtos {
		byDto[d.Id] = d
	}
	for _, s := range stats[:n] {
		d, ok := byDto[s.ItemID]
		if !ok {
			continue
		}
		out = append(out, reportItem{Item: d, Seconds: s.Seconds, Plays: s.Plays, Episodes: s.Episodes})
	}
	return out
}

// buildWatchReport 做纯计算：汇总、连续天数、时段、类型/年代分布与徽章。
func buildWatchReport(year int, days []store.WatchDay, hours [24]int64, stats []*store.WatchItemStat) watchReport {
	rep := watchReport{Year: year, Daily: days, Hours: hours}
	for _, d := range days {
		rep.TotalSeconds += d.Seconds
		rep.Plays += d.Plays
		if d.Seconds > 0 || d.Plays > 0 {
			rep.DaysWatched++
		}
	}
	rep.LongestStreak, rep.CurrentStreak = watchStreaks(days, time.Now())
	for h := 0; h < 6; h++ {
		rep.NightSeconds += hours[h]
	}
	rep.Genres, rep.Decades = watchPreferences(stats)
	episodes := 0
	for _, s := range stats {
		episodes += s.Episodes
	}
	rep.Badges = watchBadges(rep, len(rep.Genres), episodes)
	return rep
}

// watchStreaks 计算最长连续观看天数和当前连续天数（截至今天或昨天）。
func watchStreaks(days []store.WatchDay, now time.Time) (longest, current int) {
	var prev time.Time
	run := 0
	lastDay := time.Time{}
	for _, d := range days {
		if d.Seconds <= 0 && d.Plays <= 0 {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02", d.Day, time.Local)
		if err != nil {
			continue
		}
		if !prev.IsZero() && t.Equal(prev.AddDate(0, 0, 1)) {
			run++
		} else {
			run = 1
		}
		if run > longest {
			longest = run
		}
		prev = t
		lastDay = t
	}
	if lastDay.IsZero() {
		return longest, 0
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if lastDay.Equal(today) || lastDay.Equal(today.AddDate(0, 0, -1)) {
		return longest, run
	}
	return longest, 0
}

// watchPreferences 按类型与年代汇总观看秒数（取前几名）。
func watchPreferences(stats []*store.WatchItemStat) (genres, decades []reportBucket) {
	byGenre := make(map[string]int64)
	byDecade := make(map[string]int64)
	for _, s := range stats {
		if s.Seconds <= 0 {
			continue
		}
		var gs []string
		if s.Genres != "" {
			_ = json.Unmarshal([]byte(s.Genres), &gs)
		}
		for _, g := range gs {
			g = strings.TrimSpace(g)
			if g != "" {
				byGenre[g] += s.Seconds
			}
		}
		if s.Year > 0 {
			byDecade[fmt.Sprintf("%ds", (s.Year/10)*10)] += s.Seconds
		}
	}
	return topBuckets(byGenre, reportTopGenres), topBuckets(byDecade, reportTopDecades)
}

func topBuckets(m map[string]int64, limit int) []reportBucket {
	out := make([]reportBucket, 0, len(m))
	for k, v := range m {
		out = append(out, reportBucket{Name: k, Seconds: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seconds != out[j].Seconds {
			return out[i].Seconds > out[j].Seconds
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// watchBadges 按报告数据算徽章，全部返回（未达成的带进度描述）。
func watchBadges(rep watchReport, genreCount, episodes int) []reportBadge {
	hoursWatched := rep.TotalSeconds / 3600
	nightShare := 0.0
	if rep.TotalSeconds > 0 {
		nightShare = float64(rep.NightSeconds) / float64(rep.TotalSeconds)
	}
	b := func(key, name, desc, detail string, earned bool) reportBadge {
		return reportBadge{Key: key, Name: name, Desc: desc, Detail: detail, Earned: earned}
	}
	return []reportBadge{
		b("first", "启程", "完成第一次观看", fmt.Sprintf("累计观看 %d 小时", hoursWatched), rep.TotalSeconds > 0),
		b("century", "百部达成", "看完 100 部电影或剧集", fmt.Sprintf("%d / 100 部", rep.Plays), rep.Plays >= 100),
		b("streak", "连看一周", "连续 7 天打开 LiMe", fmt.Sprintf("最长连续 %d 天", rep.LongestStreak), rep.LongestStreak >= 7),
		b("night", "夜猫子", "凌晨 0–6 点观看占比超两成", fmt.Sprintf("占比 %d%%", int(nightShare*100)), rep.NightSeconds >= 3600*5 && nightShare >= 0.2),
		b("genres", "类型收集家", "观看过 10 种不同类型", fmt.Sprintf("%d / 10 种", genreCount), genreCount >= 10),
		b("binge", "追剧狂魔", "看完 100 集剧集", fmt.Sprintf("%d / 100 集", episodes), episodes >= 100),
	}
}
