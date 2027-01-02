package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lime/internal/dto"
	"lime/internal/store"
)

// calendarFreshWindow 内刚播出的一集算「新到货」，追剧日历页会高亮。
const (
	calendarFreshWindow  = 14 * 24 * time.Hour
	calendarRefreshAfter = 12 * time.Hour
	calendarRefreshMax   = 30
)

// calendarEntry 是追剧日历里的一部剧。
type calendarEntry struct {
	SeriesID    string           `json:"SeriesId"`
	Name        string           `json:"Name"`
	Status      string           `json:"Status"`
	NextAirDate string           `json:"NextAirDate"`
	NextSeason  int              `json:"NextSeason"`
	NextEpisode int              `json:"NextEpisode"`
	NextName    string           `json:"NextName"`
	LastAirDate string           `json:"LastAirDate"`
	LastSeason  int              `json:"LastSeason"`
	LastEpisode int              `json:"LastEpisode"`
	LastName    string           `json:"LastName"`
	Arrived     bool             `json:"Arrived"`     // TMDB 最新播出的一集本地已有
	Fresh       bool             `json:"Fresh"`       // 最新一集是近两周播出的（到货提醒）
	NextArrived bool             `json:"NextArrived"` // 下一集已经提前入库
	Item        *dto.BaseItemDto `json:"Item"`
}

// webCalendar 返回当前用户「在追」剧集的更新日历。
// GET /web/api/calendar
func (h *Handler) webCalendar(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	entries, refreshing, err := h.calendarEntries(r, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load calendar failed")
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"Entries":    entries,
		"Refreshing": refreshing,
		"Today":      time.Now().Format("2006-01-02"),
	})
}

// calendarEntries 汇总在追剧集的播出信息；对过期或缺失的剧集触发后台刷新。
func (h *Handler) calendarEntries(r *http.Request, user *store.User) ([]calendarEntry, bool, error) {
	ctx := r.Context()
	followed, err := h.db.FollowedSeries(ctx, user.ID, 100)
	if err != nil {
		return nil, false, err
	}
	entries := make([]calendarEntry, 0, len(followed))
	if len(followed) == 0 {
		return entries, false, nil
	}
	ids := make([]string, 0, len(followed))
	for _, it := range followed {
		ids = append(ids, it.ID)
	}
	airs, err := h.db.SeriesAirForItems(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	refreshing := h.startCalendarRefresh(calendarStaleSeries(followed, airs))

	dtos := h.itemsToDto(r, user, followed)
	byID := make(map[string]*dto.BaseItemDto, len(dtos))
	for _, d := range dtos {
		byID[d.Id] = d
	}
	// 先收集需要判断「是否已入库」的单集，一次批量查询代替逐部逐集的 N+1。
	refs := make([]store.EpisodeRef, 0, len(followed)*2)
	for _, it := range followed {
		a := airs[it.ID]
		if a == nil {
			continue
		}
		if a.LastEpisode > 0 {
			refs = append(refs, store.EpisodeRef{SeriesID: it.ID, Season: a.LastSeason, Episode: a.LastEpisode})
		}
		if a.NextEpisode > 0 {
			refs = append(refs, store.EpisodeRef{SeriesID: it.ID, Season: a.NextSeason, Episode: a.NextEpisode})
		}
	}
	exists, err := h.db.EpisodeExistence(ctx, refs)
	if err != nil {
		return nil, false, err
	}
	now := time.Now()
	for _, it := range followed {
		e := calendarEntry{SeriesID: it.ID, Name: it.Name, Status: it.SeriesStatus, Item: byID[it.ID]}
		if a := airs[it.ID]; a != nil {
			if a.Status != "" {
				e.Status = a.Status
			}
			e.NextAirDate, e.NextSeason, e.NextEpisode, e.NextName = a.NextAirDate, a.NextSeason, a.NextEpisode, a.NextName
			e.LastAirDate, e.LastSeason, e.LastEpisode, e.LastName = a.LastAirDate, a.LastSeason, a.LastEpisode, a.LastName
			if a.LastEpisode > 0 && exists[store.EpisodeRef{SeriesID: it.ID, Season: a.LastSeason, Episode: a.LastEpisode}] {
				e.Arrived = true
				if t, err := time.ParseInLocation("2006-01-02", a.LastAirDate, time.Local); err == nil &&
					now.Sub(t) >= 0 && now.Sub(t) <= calendarFreshWindow {
					e.Fresh = true
				}
			}
			if a.NextEpisode > 0 {
				e.NextArrived = exists[store.EpisodeRef{SeriesID: it.ID, Season: a.NextSeason, Episode: a.NextEpisode}]
			}
		}
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ni, nj := entries[i].NextAirDate, entries[j].NextAirDate
		if (ni != "") != (nj != "") {
			return ni != ""
		}
		if ni != nj {
			return ni < nj
		}
		return entries[i].LastAirDate > entries[j].LastAirDate
	})
	return entries, refreshing, nil
}

// calendarStaleSeries 挑出播出信息缺失或超过 12 小时没更新的在追剧集。
func calendarStaleSeries(followed []*store.Item, airs map[string]*store.SeriesAir) []*store.Item {
	cutoff := time.Now().Add(-calendarRefreshAfter).Unix()
	stale := make([]*store.Item, 0, 8)
	for _, it := range followed {
		if it.TmdbID == "" {
			continue
		}
		a := airs[it.ID]
		if a == nil || a.UpdatedAt < cutoff {
			stale = append(stale, it)
			if len(stale) >= calendarRefreshMax {
				break
			}
		}
	}
	return stale
}

// startCalendarRefresh 后台轻量刷新这些剧集的播出信息；返回是否正在刷新。
// 同一时间只跑一轮，避免打开日历页反复打 TMDB。
func (h *Handler) startCalendarRefresh(stale []*store.Item) bool {
	if len(stale) == 0 || h.scraper == nil || !h.scraper.Enabled() {
		return false
	}
	h.calendarMu.Lock()
	if h.calendarRunning {
		h.calendarMu.Unlock()
		return true
	}
	h.calendarRunning = true
	h.calendarMu.Unlock()

	base := h.ctx
	if base == nil {
		base = context.Background()
	}
	go func() {
		defer func() {
			h.calendarMu.Lock()
			h.calendarRunning = false
			h.calendarMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(base, 60*time.Second)
		defer cancel()
		sem := make(chan struct{}, 2)
		var wg sync.WaitGroup
		for _, it := range stale {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(it *store.Item) {
				defer wg.Done()
				defer func() { <-sem }()
				if err := h.scraper.RefreshSeriesAir(ctx, it.ID, it.TmdbID); err != nil {
					h.log.Debug("calendar refresh failed", "series", it.ID, "err", err)
				}
			}(it)
		}
		wg.Wait()
	}()
	return true
}

// webCalendarICS 把在追剧集的下一集导出成 iCalendar 订阅源。
// 手机日历订阅时用 ?api_key=<用户 token 或 API Key> 鉴权。
func (h *Handler) webCalendarICS(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	entries, _, err := h.calendarEntries(r, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load calendar failed")
		return
	}
	body := buildCalendarICS(entries, time.Now().UTC())
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="lime-calendar.ics"`)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write([]byte(body))
}

// buildCalendarICS 生成 RFC 5545 的全天事件（每部剧的下一集一个 VEVENT）。
func buildCalendarICS(entries []calendarEntry, now time.Time) string {
	var b strings.Builder
	icsLine := func(line string) {
		b.WriteString(icsFold(line))
		b.WriteString("\r\n")
	}
	icsLine("BEGIN:VCALENDAR")
	icsLine("VERSION:2.0")
	icsLine("PRODID:-//LiMe//TV Calendar//ZH")
	icsLine("CALSCALE:GREGORIAN")
	icsLine("METHOD:PUBLISH")
	icsLine("X-WR-CALNAME:LiMe 追剧日历")
	// 告诉日历客户端多久回来刷新一次；和服务端播出信息的 12 小时节流保持一致。
	icsLine("X-PUBLISHED-TTL:PT12H")
	icsLine("REFRESH-INTERVAL;VALUE=DURATION:PT12H")
	stamp := now.Format("20060102T150405Z")
	for _, e := range entries {
		if e.NextAirDate == "" || e.NextEpisode <= 0 {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", e.NextAirDate, time.Local)
		if err != nil {
			continue
		}
		summary := fmt.Sprintf("《%s》S%02dE%02d", e.Name, e.NextSeason, e.NextEpisode)
		if e.NextName != "" {
			summary += " " + e.NextName
		}
		icsLine("BEGIN:VEVENT")
		icsLine("UID:lime-" + e.SeriesID + fmt.Sprintf("-s%de%d-%s", e.NextSeason, e.NextEpisode, day.Format("20060102")) + "@lime")
		icsLine("DTSTAMP:" + stamp)
		icsLine("DTSTART;VALUE=DATE:" + day.Format("20060102"))
		icsLine("DTEND;VALUE=DATE:" + day.AddDate(0, 0, 1).Format("20060102"))
		icsLine("SUMMARY:" + icsEscape(summary))
		icsLine("END:VEVENT")
	}
	icsLine("END:VCALENDAR")
	return b.String()
}

// icsFold 按 RFC 5545 把超过 75 字节的行折成多行（续行以一个空格开头），
// 折行不会切开 UTF-8 字符。较长的中文片名不折行时部分日历客户端会截断。
func icsFold(line string) string {
	const limit = 75
	if len(line) <= limit {
		return line
	}
	var b strings.Builder
	cur := 0
	first := true
	for _, r := range line {
		lim := limit
		if !first {
			lim = limit - 1 // 续行开头的空格占 1 字节
		}
		n := utf8.RuneLen(r)
		if cur > 0 && cur+n > lim {
			b.WriteString("\r\n ")
			first = false
			cur = 0
		}
		b.WriteRune(r)
		cur += n
	}
	return b.String()
}

func icsEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "")
	return r.Replace(s)
}
