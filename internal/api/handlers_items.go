package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lime/internal/dto"
	"lime/internal/probe"
	"lime/internal/store"
	"lime/internal/strm"
)

// imageTag 是图片缓存标记，客户端会拼在图片 URL 的 tag 参数里。
// 本地图片（local:）要把 mtime/size 一起算进去，否则用户替换 poster.jpg 后
// 路径没变、tag 没变，客户端会一直显示旧图。
// local: 路径每次都 os.Stat 在 HDD 上很慢（一页几十个条目），这里加短 TTL
// 进程内缓存；TTL 窗口内替换图片最多延迟 10 秒生效。
var imageTagCache = struct {
	sync.Mutex
	entries map[string]imageTagEntry
}{}

type imageTagEntry struct {
	tag string
	exp time.Time
}

const imageTagCacheTTL = 10 * time.Second
const imageTagCacheMax = 4096

// imageTagNow 可在测试里替换，用来验证 TTL 过期。
var imageTagNow = time.Now

func hashImageTagKey(key string) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
}

// invalidateImageTagCache 清空缓存（测试或图片变更后可按需调用）。
func invalidateImageTagCache() {
	imageTagCache.Lock()
	imageTagCache.entries = nil
	imageTagCache.Unlock()
}

func imageTag(path string) string {
	if path == "" {
		return ""
	}
	if !strings.HasPrefix(path, "local:") {
		return hashImageTagKey(path)
	}
	now := imageTagNow()
	imageTagCache.Lock()
	if e, ok := imageTagCache.entries[path]; ok && now.Before(e.exp) {
		tag := e.tag
		imageTagCache.Unlock()
		return tag
	}
	imageTagCache.Unlock()

	key := path
	if st, err := os.Stat(strings.TrimPrefix(path, "local:")); err == nil {
		key = fmt.Sprintf("%s|%d|%d", path, st.ModTime().UnixNano(), st.Size())
	}
	tag := hashImageTagKey(key)

	imageTagCache.Lock()
	if imageTagCache.entries == nil {
		imageTagCache.entries = make(map[string]imageTagEntry, 64)
	}
	if len(imageTagCache.entries) >= imageTagCacheMax {
		for k, e := range imageTagCache.entries {
			if !now.Before(e.exp) {
				delete(imageTagCache.entries, k)
			}
		}
		if len(imageTagCache.entries) >= imageTagCacheMax {
			imageTagCache.entries = make(map[string]imageTagEntry, 64)
		}
	}
	imageTagCache.entries[path] = imageTagEntry{tag: tag, exp: now.Add(imageTagCacheTTL)}
	imageTagCache.Unlock()
	return tag
}

// sortNameOf 返回给客户端的排序名：中文标题用拼音键，老数据回退原排序名。
// 客户端（Sen / VidHub）本地排序也按这个字段，所以必须给拼音而不是汉字。
func sortNameOf(it *store.Item) string {
	if it.SortKey != "" {
		return it.SortKey
	}
	return it.SortName
}

// normalizeDateTime 把日期统一成 Jellyfin 的完整 ISO 8601 时间。
// 库里的 PremiereDate 来自 TMDB，只有 YYYY-MM-DD；Infuse 8.x 解码 Items
// 时按 DateTime 严格解析，date-only 会让整个响应失败（页面报「未知服务器响应」）。
// 解析不了的值直接丢掉，避免把非法时间再发给客户端。
func normalizeDateTime(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04:05Z0700",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			// 与 Jellyfin (.NET DateTime) 一致：7 位小数 + Z。
			return t.UTC().Format("2006-01-02T15:04:05.0000000Z")
		}
	}
	return ""
}

func imageTags(path string) map[string]string {
	if path == "" {
		return map[string]string{}
	}
	return map[string]string{"Primary": imageTag(path)}
}

func backdropTags(path string) []string {
	if path == "" {
		return []string{}
	}
	return []string{imageTag(path)}
}

// buildUserData 把 playstates 转成客户端认的 UserData。
func buildUserData(itemID string, runTimeTicks int64, ps *store.Playstate) *dto.UserItemDataDto {
	ud := &dto.UserItemDataDto{
		Key:    itemID,
		ItemId: itemID,
	}
	if ps == nil {
		return ud
	}

	ud.PlaybackPositionTicks = ps.PositionTicks
	ud.Played = ps.Played
	ud.IsFavorite = ps.IsFavorite

	if ps.Played {
		ud.PlayCount = 1
		ud.LastPlayedDate = ps.UpdatedAt.UTC().Format(time.RFC3339Nano)
		return ud
	}
	// 有进度但没看完：给客户端画进度条。时长未知时不填，避免算出离谱百分比。
	if ps.PositionTicks > 0 && runTimeTicks > 0 {
		pct := float64(ps.PositionTicks) / float64(runTimeTicks) * 100
		if pct > 100 {
			pct = 100
		}
		ud.PlayedPercentage = &pct
	}
	return ud
}

// displayName 去掉名称末尾的外文原名，只保留中文标题。
// 例如「借东西的小人阿莉埃蒂 借りぐらしのアリエッティ」→「借东西的小人阿莉埃蒂」。
func displayName(name, original string) string {
	name = strings.TrimSpace(name)
	original = strings.TrimSpace(original)
	if name == "" || original == "" || original == name {
		return name
	}
	if !strings.HasSuffix(name, original) {
		return name
	}
	prefix := strings.TrimSpace(strings.TrimSuffix(name, original))
	prefix = strings.TrimRight(prefix, " /-·|_:：")
	if prefix == "" {
		return name
	}
	return prefix
}

// providerIds 是 Jellyfin 客户端识别外部元数据源的标准字段，
// 很多客户端读它而不是顶层的 TmdbId。
func providerIds(tmdb string) map[string]string {
	if tmdb == "" {
		return nil
	}
	return map[string]string{"Tmdb": tmdb}
}

// itemFields 是请求里的 Fields 参数（Jellyfin 语义：只返回点名要的重字段）。
// nil 表示客户端没传 Fields，保持历史行为返回全部字段。
type itemFields map[string]bool

func parseItemFields(r *http.Request) itemFields {
	q := r.URL.Query()
	// 有些客户端把 Fields 拆成多个同名参数（Fields=Overview&Fields=People），
	// 只读第一个会漏字段，这里全部合并；逗号分隔的写法也一并支持。
	raws := q["Fields"]
	if len(raws) == 0 {
		raws = q["fields"]
	}
	set := itemFields{}
	for _, raw := range raws {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				set[strings.ToLower(p)] = true
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func (f itemFields) has(name string) bool {
	if f == nil {
		return true
	}
	return f[strings.ToLower(name)]
}

// jellyfinSeriesStatus 把 TMDB 的剧集状态映射成 Jellyfin 的 Status 值。
// 只有 Ended / Canceled 算完结，其余（Returning Series / In Production 等）
// 按连载中处理；空值不输出，避免客户端自行猜测。
func jellyfinSeriesStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "ended", "canceled", "cancelled":
		return "Ended"
	default:
		return "Continuing"
	}
}

func (h *Handler) itemToDto(it *store.Item, ps *store.Playstate, fields ...itemFields) *dto.BaseItemDto {
	var f itemFields
	if len(fields) > 0 {
		f = fields[0]
	}
	return h.itemToDtoWithTag(it, ps, f, imageTag)
}

// itemToDtoWithTag 允许列表转换复用同一次请求内的图片 tag 缓存：
// 同一张剧集海报会在几十上百集里重复出现，local: 海报能省下大量 os.Stat。
func (h *Handler) itemToDtoWithTag(it *store.Item, ps *store.Playstate, f itemFields, tagOf func(string) string) *dto.BaseItemDto {
	tags := make(map[string]string, 2)
	if it.ImagePath != "" {
		tags["Primary"] = tagOf(it.ImagePath)
	}
	if it.LogoPath != "" {
		tags["Logo"] = tagOf(it.LogoPath)
	}
	backdrops := []string{}
	if it.BackdropPath != "" {
		backdrops = []string{tagOf(it.BackdropPath)}
	}
	d := &dto.BaseItemDto{
		Name:              displayName(it.Name, it.OriginalTitle),
		ServerId:          h.serverID,
		Id:                it.ID,
		SortName:          sortNameOf(it),
		OriginalTitle:     it.OriginalTitle,
		ProductionYear:    it.ProductionYear,
		PremiereDate:      normalizeDateTime(it.PremiereDate),
		TmdbId:            it.TmdbID,
		ProviderIds:       providerIds(it.TmdbID),
		RunTimeTicks:      it.RunTimeTicks,
		ImageTags:         tags,
		PrimaryImageTag:   tags["Primary"],
		BackdropImageTags: backdrops,
		ImageBlurHashes:   map[string]any{},
		LocationType:      "Remote",
		Type:              it.Type,
		ParentId:          it.ParentID,
		SeriesId:          it.SeriesID,
		SeasonId:          it.SeasonID,
		IsFolder:          it.Type == store.TypeSeries || it.Type == store.TypeSeason,
		OfficialRating:    it.OfficialRating,
		Status:            jellyfinSeriesStatus(it.SeriesStatus),
		Genres:            parseGenres(it.Genres),
		People:            []dto.PersonDto{},
		UserData:          buildUserData(it.ID, it.RunTimeTicks, ps),
		DateCreated:       it.CreatedAt.UTC().Format(time.RFC3339Nano),
		DateModified:      itemModifiedAt(it),
		DateLastSaved:     itemModifiedAt(it),
	}

	// Overview 是 Jellyfin 的默认字段，客户端会无条件读取（Flow 首页大图靠它
	// 判断/渲染精选条目），不能按 Fields 裁剪；只有 People 这类重字段才按需返回。
	d.Overview = it.Overview
	if f.has("People") {
		d.People = parsePeople(it.People)
	}

	if tags["Primary"] != "" && it.Type != store.TypeEpisode {
		// 海报统一按 2:3 处理，部分客户端据此排版。单集不在这里写死：
		// 单集封面可能是 16:9 剧照或继承的剧集背景图，在 itemsToDto 里按实际
		// 图片重算（见 applyEpisodeArtwork）。
		d.PrimaryImageAspectRatio = 2.0 / 3.0
	}
	// 横版缩略图（Emby Thumb）：电影/剧集/单集/季的 16:9 图直接用背景图。
	if len(backdrops) > 0 && backdrops[0] != "" {
		tags["Thumb"] = backdrops[0]
		d.ThumbImageTag = backdrops[0]
		d.ThumbImageItemId = it.ID
	}

	if it.Type == store.TypeMovie || it.Type == store.TypeEpisode ||
		it.Type == store.TypeSeries || it.Type == store.TypeSeason {
		d.MediaType = "Video"
	}

	if it.IndexNumber > 0 {
		v := it.IndexNumber
		d.IndexNumber = &v
	}
	if it.ParentIndexNumber > 0 {
		v := it.ParentIndexNumber
		d.ParentIndexNumber = &v
	}
	if it.CommunityRating > 0 {
		v := it.CommunityRating
		d.CommunityRating = &v
	}
	return d
}

// itemModifiedAt 给 Emby 的 DateModified/DateLastSaved 用。
// updated_at 是扫描/刮削最后写入时间；单集元数据批量写回不更新 updated_at，
// 取 scraped_at 的较大值，刮削补上海报/背景图后客户端缓存才会失效重取；
// 探测成功只写 media_sources/media_streams，取 probed_at 才能让客户端
// 从文件名解析的基础轨道刷新成探测出的完整轨道。
func itemModifiedAt(it *store.Item) string {
	t := it.UpdatedAt
	if it.ScrapedAt > 0 {
		if s := time.Unix(it.ScrapedAt, 0); s.After(t) {
			t = s
		}
	}
	if it.ProbedAt > 0 {
		if p := time.Unix(it.ProbedAt, 0); p.After(t) {
			t = p
		}
	}
	if t.IsZero() {
		t = it.CreatedAt
	}
	if t.IsZero() {
		return dto.MinDateTime
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// chaptersForItem 把 media_segments 转成 Emby 的章节标记。
// SenPlayer 只认这个：IntroStart / IntroEnd / CreditsStart。
func (h *Handler) chaptersForItem(ctx context.Context, it *store.Item) []dto.ChapterInfoDto {
	if it.Type != store.TypeEpisode && it.Type != store.TypeMovie {
		return nil
	}
	segs, err := h.db.MediaSegmentsForItem(ctx, it.ID, nil)
	if err != nil {
		return nil
	}
	segs = applySegmentRule(it.ID, segs, h.segmentRule(it.LibraryID), it.RunTimeTicks)
	return segmentsToChapters(segs)
}

// segmentsToChapters 是纯转换，列表接口批量查到片段后直接复用。
func segmentsToChapters(segs []store.MediaSegment) []dto.ChapterInfoDto {
	if len(segs) == 0 {
		return nil
	}
	out := make([]dto.ChapterInfoDto, 0, len(segs)*2)
	for _, s := range segs {
		switch s.Type {
		case store.SegmentIntro:
			out = append(out,
				dto.ChapterInfoDto{StartPositionTicks: s.StartTicks, Name: "Intro", MarkerType: "IntroStart"},
				dto.ChapterInfoDto{StartPositionTicks: s.EndTicks, Name: "Intro End", MarkerType: "IntroEnd"},
			)
		case store.SegmentOutro:
			out = append(out, dto.ChapterInfoDto{
				StartPositionTicks: s.StartTicks, Name: "Credits", MarkerType: "CreditsStart",
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartPositionTicks < out[j].StartPositionTicks })
	return out
}

// clampListLimit 给列表端点兜底：0/负数取默认值，超大值截到 MaxItems。
// /Items 有自己的上限逻辑，这里给 Episodes / Latest 这类同样直传 Limit 的端点用，
// 避免 Limit=0 时 SQL 不带 LIMIT 把整库读进内存。
func (h *Handler) clampListLimit(v, def int) int {
	if v <= 0 {
		v = def
	}
	max := h.cfg.MaxItems
	if max <= 0 {
		max = 20000
	}
	if v > max {
		v = max
	}
	return v
}

// maxListStreamSources 限制列表响应里带轨道的片源数量。
// 大列表（>500 个片源）不带轨道，避免 payload 和 SQL 变量数失控。
const maxListStreamSources = 500

// 超过 300 条的超大列表（如整部千集剧的 Episodes）进一步收紧到 100 个片源带轨道，
// 正常按季列表（≤100 集）和普通列表不受影响。
const (
	maxListStreamsCutoff      = 300
	maxListStreamSourcesLarge = 100
)

// maxExternalSubtitlesPerSource 单个片源最多返回多少条外挂字幕：同目录字幕
// 文件异常多时（多语言/多版本堆叠）截断，避免详情与列表响应被撑大。
const maxExternalSubtitlesPerSource = 16

// maxListSubtitleDirs 列表响应最多为多少个不同目录扫描外挂字幕。
// 剧集通常集中在少数几个季目录；电影库网格每部一个目录，超过预算就整页
// 不扫，交给详情 /Items/{id} 补齐，避免一页触发上百次目录读取。
const maxListSubtitleDirs = 32

// listAllowsExternalSubtitles 判断这批列表片源是否值得扫外挂字幕。
// 片源分布在超过 maxListSubtitleDirs 个目录时整页跳过，保证列表响应时间可控。
func listAllowsExternalSubtitles(sourcesByItem map[string][]*store.MediaSource) bool {
	if len(sourcesByItem) == 0 {
		return false
	}
	dirs := make(map[string]struct{}, 8)
	for _, srcs := range sourcesByItem {
		for _, s := range srcs {
			p := strings.TrimSpace(s.StrmPath)
			if p == "" {
				continue
			}
			dirs[filepath.Dir(p)] = struct{}{}
			if len(dirs) > maxListSubtitleDirs {
				return false
			}
		}
	}
	return len(dirs) > 0
}

// listMediaSources 给列表响应生成片源信息。字段与详情保持一致（含轨道、
// 外挂字幕、默认字幕索引）。
//
// 客户端（SenPlayer 等）打开集详情时直接拿 Episodes 列表里这条渲染「媒体信息」，
// 只给空 MediaStreams 或漏掉外挂字幕，剧集页的媒体信息就缺视频/音频/字幕参数。
// 外挂字幕按目录扫描（同目录只读一次 + 60 秒 TTL 缓存），目录过多时由
// externalSubs 关闭，避免拖慢列表。
//
// Path/DirectStreamUrl 必须是客户端能直接请求的 URL。VidHub 会优先读
// DirectStreamUrl（拿不到就自己拼地址，起播前多探测几轮），这里以前回的是
// 服务器本地 .strm 路径，播放器拿到没法用。
func (h *Handler) listMediaSources(r *http.Request, pref store.SourcePreference, it *store.Item, srcs []*store.MediaSource, streamsBy map[string][]*store.MediaStream, externalSubs bool) []dto.MediaSourceDto {
	srcs = h.orderSourcesWith(pref, srcs, streamsBy)
	out := make([]dto.MediaSourceDto, 0, len(srcs))
	for _, s := range srcs {
		bitrate := sourceBitrate(s, it.RunTimeTicks)
		ms, defaultAudio, defaultSubtitle := h.mediaStreamDtos(r, it.ID, s, streamsBy[s.ID], bitrate, externalSubs)
		pathURL := h.sourcePath(r, it.ID, s.ID, s.URL)
		directURL := h.mediaStreamURL(r, it.ID, s.ID)
		// MediaPathStrm 下直接给 CDN 直链会绕开 PanSave，同播就失效了。
		if !h.mediaPathStrm(r) {
			if u := directURLFor(r.Context(), s.ID); u != "" {
				directURL = u
			}
		}
		out = append(out, dto.MediaSourceDto{
			Protocol:                   "Http",
			Id:                         s.ID,
			Path:                       pathURL,
			DirectStreamUrl:            directURL,
			Type:                       "Default",
			Name:                       h.sourceDisplayName(s, streamsBy[s.ID], bitrate),
			Container:                  s.Container,
			Size:                       s.Size,
			Bitrate:                    bitrate,
			IsRemote:                   true,
			SupportsDirectPlay:         true,
			SupportsDirectStream:       true,
			SupportsTranscoding:        false,
			RunTimeTicks:               it.RunTimeTicks,
			MediaStreams:               ms,
			DefaultAudioStreamIndex:    defaultAudio,
			DefaultSubtitleStreamIndex: defaultSubtitle,
			SupportsProbing:            true,
			TranscodingSubProtocol:     "http",
		})
	}
	return out
}

// streamsForSources 一次批量取出本页所有片源的轨道；limit<=0 用默认上限。
// 按列表顺序取前 limit 个片源：以前遍历 map 顺序随机，千集剧可能前几集
// 恰好没带轨道，客户端详情页的媒体信息就空着。
func (h *Handler) streamsForSources(ctx context.Context, items []*store.Item, sourcesByItem map[string][]*store.MediaSource, limit int) map[string][]*store.MediaStream {
	if limit <= 0 {
		limit = maxListStreamSources
	}
	ids := make([]string, 0, limit)
	seen := make(map[string]bool, limit)
	for _, it := range items {
		for _, s := range sourcesByItem[it.ID] {
			if len(ids) >= limit {
				break
			}
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			ids = append(ids, s.ID)
		}
		if len(ids) >= limit {
			break
		}
	}
	if len(ids) == 0 {
		return nil
	}
	m, err := h.db.MediaStreamsBySources(ctx, ids)
	if err != nil {
		h.log.Warn("load media streams", "err", err)
		return nil
	}
	return m
}

func parseGenres(raw string) []string {
	out := []string{}
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func parsePeople(raw string) []dto.PersonDto {
	out := []dto.PersonDto{}
	if raw == "" {
		return out
	}
	var rows []struct {
		Name     string `json:"Name"`
		Role     string `json:"Role"`
		Type     string `json:"Type"`
		ImageTag string `json:"ImageTag"`
	}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return out
	}
	for _, p := range rows {
		if p.Name == "" {
			continue
		}
		typ := p.Type
		if typ == "" {
			typ = "Actor"
		}
		imageTags := map[string]string{}
		if p.ImageTag != "" {
			imageTags["Primary"] = p.ImageTag
		}
		out = append(out, dto.PersonDto{
			Name:            p.Name,
			Id:              store.PersonID(p.Name),
			Role:            p.Role,
			Type:            typ,
			ImageTags:       imageTags,
			PrimaryImageTag: imageTags["Primary"],
		})
	}
	return out
}

// itemsToDto 批量转换，一次查完本页所有条目的播放状态，避免 N+1。
func (h *Handler) itemsToDto(r *http.Request, user *store.User, items []*store.Item, fields ...itemFields) []*dto.BaseItemDto {
	out := make([]*dto.BaseItemDto, 0, len(items))
	if len(items) == 0 {
		return out
	}
	var f itemFields
	if len(fields) > 0 {
		f = fields[0]
	}
	// 一次列表请求内反复用到的播放地址前缀/设备 ID 只算一次。
	r = withStreamRenderCache(r)
	userID := ""
	if user != nil {
		userID = user.ID
	}

	pref := h.sourcePreferenceFor(userID)
	tagCache := make(map[string]string, len(items)*2)
	tagOf := func(path string) string {
		if path == "" {
			return ""
		}
		if tag, ok := tagCache[path]; ok {
			return tag
		}
		tag := imageTag(path)
		tagCache[path] = tag
		return tag
	}

	ids := make([]string, 0, len(items))
	libByID := make(map[string]string, len(items))
	runtimeByID := make(map[string]int64, len(items))
	var seriesIDs, seasonIDs, episodeParentIDs []string
	for _, it := range items {
		ids = append(ids, it.ID)
		libByID[it.ID] = it.LibraryID
		runtimeByID[it.ID] = it.RunTimeTicks
		switch it.Type {
		case store.TypeSeries:
			seriesIDs = append(seriesIDs, it.ID)
		case store.TypeSeason:
			seasonIDs = append(seasonIDs, it.ID)
			// 季没有自己的图时继承剧集海报/背景图，父剧集一并批量查出来。
			if it.SeriesID != "" {
				episodeParentIDs = appendUnique(episodeParentIDs, it.SeriesID)
			} else if it.ParentID != "" {
				episodeParentIDs = appendUnique(episodeParentIDs, it.ParentID)
			}
		case store.TypeEpisode:
			// 部分客户端（网易爆米花等）按 SeriesName/SeasonName 分组渲染集列表。
			// 整部千集剧的集都指向同两个父项，去重后再批量查，避免 2000 个重复 ID。
			if it.SeriesID != "" {
				episodeParentIDs = appendUnique(episodeParentIDs, it.SeriesID)
			}
			if it.SeasonID != "" {
				episodeParentIDs = appendUnique(episodeParentIDs, it.SeasonID)
			}
		}
	}

	states, err := h.db.Playstates(r.Context(), user.ID, ids)
	if err != nil {
		h.log.Warn("load playstates", "user", user.ID, "err", err)
		states = nil
	}

	var seriesProgress, seasonProgress map[string]store.WatchProgress
	if len(seriesIDs) > 0 {
		seriesProgress, err = h.db.WatchProgress(r.Context(), user.ID, "series_id", seriesIDs)
		if err != nil {
			h.log.Warn("load series progress", "err", err)
		}
	}
	if len(seasonIDs) > 0 {
		seasonProgress, err = h.db.WatchProgress(r.Context(), user.ID, "season_id", seasonIDs)
		if err != nil {
			h.log.Warn("load season progress", "err", err)
		}
	}

	// ChildCount / RecursiveItemCount 是 Jellyfin 的标准字段，缺了会让
	// 部分客户端认为季是空的不渲染集列表。
	seasonCounts, seriesSeasons, seriesEpisodes, err := h.db.ItemChildren(r.Context(), seriesIDs, seasonIDs)
	if err != nil {
		h.log.Warn("load child counts", "err", err)
	}

	var parentItems map[string]*store.Item
	if len(episodeParentIDs) > 0 {
		var err error
		parentItems, err = h.db.ItemsByIDs(r.Context(), episodeParentIDs)
		if err != nil {
			h.log.Warn("load episode parents", "err", err)
		}
	}

	// 片源信息：部分客户端（网易爆米花）靠 MediaSources / MediaSourceCount
	// 判断条目能否播放，缺了会把集卡片渲染成空骨架。
	sourcesByItem := preloadedSources(r.Context())
	if sourcesByItem == nil {
		var err error
		sourcesByItem, err = h.db.MediaSourcesByItems(r.Context(), ids)
		if err != nil {
			h.log.Warn("load media sources", "err", err)
		}
	}
	var streamsBy map[string][]*store.MediaStream
	if len(sourcesByItem) > 0 {
		streamLimit := maxListStreamSources
		if len(items) > maxListStreamsCutoff {
			streamLimit = maxListStreamSourcesLarge
		}
		streamsBy = h.streamsForSources(r.Context(), items, sourcesByItem, streamLimit)
	}
	// 外挂字幕按目录数设预算：季目录通常只有几个，扫描有缓存；片源分散在
	// 太多目录（电影库网格等）时整页跳过，详情页仍会补上。
	scanExternalSubs := listAllowsExternalSubtitles(sourcesByItem)

	// Fields=Chapters：整页一次查完，避免一页几百条 SQL。
	var chaptersByItem map[string][]dto.ChapterInfoDto
	if f.has("Chapters") {
		if segsByItem, err := h.db.MediaSegmentsByItems(r.Context(), ids); err != nil {
			h.log.Warn("load media segments", "err", err)
		} else {
			chaptersByItem = make(map[string][]dto.ChapterInfoDto, len(segsByItem))
			for id, segs := range segsByItem {
				segs = applySegmentRule(id, segs, h.segmentRule(libByID[id]), runtimeByID[id])
				chaptersByItem[id] = segmentsToChapters(segs)
			}
		}
	}

	// 父项兜底查询：老库里的单集可能没写 SeriesID/SeasonID（早期扫描器
	// 的字段），但 Season 记录里有 SeriesID。按需补查一次并缓存，避免
	// 整页几百条集各查一遍。
	var extraParents map[string]*store.Item
	getParent := func(id string) *store.Item {
		if id == "" {
			return nil
		}
		if p := parentItems[id]; p != nil {
			return p
		}
		if p, ok := extraParents[id]; ok {
			return p
		}
		p, err := h.db.GetItem(r.Context(), id)
		if err != nil {
			p = nil
		}
		if extraParents == nil {
			extraParents = make(map[string]*store.Item)
		}
		extraParents[id] = p
		return p
	}

	for _, it := range items {
		var ps *store.Playstate
		if s, ok := states[it.ID]; ok {
			ps = &s
		}
		d := h.itemToDtoWithTag(it, ps, f, tagOf)
		if f.has("Chapters") {
			d.Chapters = chaptersByItem[it.ID]
		}

		// 剧集/季本身没有进度，用下属集的未看数量撑起角标。
		switch it.Type {
		case store.TypeSeries:
			applyAggregate(d.UserData, seriesProgress[it.ID])
			if n, ok := seriesSeasons[it.ID]; ok {
				d.ChildCount = &n
			}
			if n, ok := seriesEpisodes[it.ID]; ok {
				d.RecursiveItemCount = &n
			}
		case store.TypeSeason:
			applyAggregate(d.UserData, seasonProgress[it.ID])
			if n, ok := seasonCounts[it.ID]; ok {
				// 季的 ChildCount 是集数；有客户端统一读 RecursiveItemCount
				// 判断季内集数，顺手补上，避免它把季当成空文件夹。
				d.ChildCount = &n
				d.RecursiveItemCount = &n
			}
			// 季没有自己的图时继承剧集海报与背景图（与单集同口径），
			// 否则客户端看不到季封面 / 横版图。
			if series := seasonParent(it, getParent); series != nil {
				inheritSeriesArtwork(d, series, tagOf)
			}
		case store.TypeEpisode:
			season := getParent(it.SeasonID)
			if season == nil {
				season = getParent(it.ParentID)
			}
			series := getParent(it.SeriesID)
			// 单集没写 SeriesID 时用所属季反推剧集；否则 SeriesName 缺失，
			// 客户端会把名字显示成字面量 "null.S01E01"。
			if series == nil && season != nil {
				series = getParent(season.SeriesID)
				if series == nil {
					series = getParent(season.ParentID)
				}
			}
			if series != nil {
				d.SeriesName = series.Name
				if d.SeriesId == "" {
					d.SeriesId = series.ID
				}
				applyEpisodeArtwork(d, it, series, tagOf)
			} else if it.ImagePath != "" {
				// 找不到剧集记录时保持单集自己的图，按 16:9 剧照处理。
				d.PrimaryImageAspectRatio = aspectLandscape
				if tag := d.ImageTags["Primary"]; tag != "" {
					d.ImageTags["Thumb"] = tag
					d.ThumbImageTag = tag
					d.ThumbImageItemId = it.ID
				}
			}
			if season != nil {
				d.SeasonName = season.Name
				if d.SeasonId == "" {
					d.SeasonId = season.ID
				}
			}
			if srcs := sourcesByItem[it.ID]; len(srcs) > 0 {
				d.MediaSourceCount = len(srcs)
				d.MediaSources = h.listMediaSources(r, pref, it, srcs, streamsBy, scanExternalSubs)
			}
		case store.TypeMovie:
			if srcs := sourcesByItem[it.ID]; len(srcs) > 0 {
				d.MediaSourceCount = len(srcs)
				d.MediaSources = h.listMediaSources(r, pref, it, srcs, streamsBy, scanExternalSubs)
			}
		}
		// 三处口径保持一致：用户策略、条目 CanDownload、下载端点。
		d.CanDownload = h.downloadEnabled() && user != nil && user.AllowDownload && d.MediaSourceCount > 0
		out = append(out, d)
	}
	h.fillPeopleImages(r.Context(), out)
	return out
}

// aspectLandscape 是单集/季 16:9 封面（剧照 / 剧集背景图）的宽高比。
const aspectLandscape = 16.0 / 9.0

// seasonParent 返回季所属的剧集；兼容早期只写 ParentID 不写 SeriesID 的库。
func seasonParent(it *store.Item, getParent func(string) *store.Item) *store.Item {
	if it.SeriesID != "" {
		if s := getParent(it.SeriesID); s != nil {
			return s
		}
	}
	if it.ParentID != "" {
		return getParent(it.ParentID)
	}
	return nil
}

// inheritSeriesArtwork 给没有自己图片的季继承剧集海报、背景图和 16:9 缩略图。
// 只补空缺，不覆盖条目自己的图。
func inheritSeriesArtwork(d *dto.BaseItemDto, series *store.Item, tagOf func(string) string) {
	posterTag := tagOf(series.ImagePath)
	backdropTag := tagOf(series.BackdropPath)
	if d.ImageTags["Primary"] == "" && posterTag != "" {
		d.ImageTags["Primary"] = posterTag
		d.PrimaryImageTag = posterTag
		d.PrimaryImageAspectRatio = 2.0 / 3.0
	}
	if backdropTag != "" {
		if len(d.BackdropImageTags) == 0 {
			d.BackdropImageTags = []string{backdropTag}
		}
		d.ParentBackdropItemId = series.ID
		d.ParentBackdropImageTags = []string{backdropTag}
		if d.ImageTags["Thumb"] == "" {
			d.ImageTags["Thumb"] = backdropTag
			d.ThumbImageTag = backdropTag
			d.ThumbImageItemId = series.ID
		}
	}
}

// applyEpisodeArtwork 设置单集的封面字段。Jellyfin 标准里单集的 Primary 是
// 16:9 剧照，客户端（SenPlayer 等）的继续观看横版卡片和单集列表都取 Primary：
//   - 单集有自己的剧照（image_path 与剧集海报不同）→ Primary/Thumb 用剧照
//   - 没有剧照（默认「单集封面继承剧集海报」）→ Primary/Thumb 用剧集背景图（16:9），
//     竖版海报只通过 SeriesPrimaryImageTag 给剧集卡片用
//   - 剧集连背景图也没有 → 才退回剧集竖版海报（2:3）
func applyEpisodeArtwork(d *dto.BaseItemDto, it *store.Item, series *store.Item, tagOf func(string) string) {
	posterTag := tagOf(series.ImagePath)
	backdropTag := tagOf(series.BackdropPath)
	if posterTag != "" {
		d.SeriesPrimaryImageTag = posterTag
		d.SeriesPrimaryImageItemId = series.ID
	}
	if backdropTag != "" {
		if len(d.BackdropImageTags) == 0 {
			d.BackdropImageTags = []string{backdropTag}
		}
		d.ParentBackdropItemId = series.ID
		d.ParentBackdropImageTags = []string{backdropTag}
	}
	ownStill := it.ImagePath != "" && it.ImagePath != series.ImagePath
	switch {
	case ownStill:
		setLandscapeArtwork(d, tagOf(it.ImagePath), it.ID)
	case backdropTag != "":
		setLandscapeArtwork(d, backdropTag, series.ID)
	case posterTag != "":
		d.ImageTags["Primary"] = posterTag
		d.PrimaryImageTag = posterTag
		d.PrimaryImageAspectRatio = 2.0 / 3.0
	}
}

// setLandscapeArtwork 把 16:9 横图同时挂到 Primary 和 Thumb（Jellyfin/Emby
// 客户端的横版卡片和单集列表分别读这两个字段）。
func setLandscapeArtwork(d *dto.BaseItemDto, tag string, itemID string) {
	if tag == "" {
		return
	}
	d.ImageTags["Primary"] = tag
	d.PrimaryImageTag = tag
	d.PrimaryImageAspectRatio = aspectLandscape
	d.ImageTags["Thumb"] = tag
	d.ThumbImageTag = tag
	d.ThumbImageItemId = itemID
}

// fillPeopleImages 用 persons 表里的头像地址给 People 补 ImageTag。
// 本地 NFO 库（如艺术库）的 people 只有名字，没有 ImageTag；不补的话
// Jellyfin 客户端看到 ImageTags.Primary 为空就不会请求头像。
func (h *Handler) fillPeopleImages(ctx context.Context, dtos []*dto.BaseItemDto) {
	ids := make([]string, 0, 32)
	seen := make(map[string]struct{}, 32)
	for _, d := range dtos {
		for _, p := range d.People {
			if p.Id == "" {
				continue
			}
			if _, ok := seen[p.Id]; ok {
				continue
			}
			seen[p.Id] = struct{}{}
			ids = append(ids, p.Id)
		}
	}
	if len(ids) == 0 {
		return
	}
	urls, err := h.db.PersonImageURLsByIDs(ctx, ids)
	if err != nil {
		h.log.Warn("load person images", "err", err)
		return
	}
	urlTags := make(map[string]string, len(ids))
	for _, d := range dtos {
		for i := range d.People {
			u := urls[d.People[i].Id]
			if u == "" {
				// 导演头像没有来源（TMDB / mdc-ngi 都不抓），统一给占位图，
				// 避免客户端渲染成灰块。演员没图保持空白，不额外发请求。
				if strings.EqualFold(d.People[i].Type, "Director") {
					if d.People[i].ImageTags == nil {
						d.People[i].ImageTags = map[string]string{}
					}
					d.People[i].ImageTags["Primary"] = "default"
					d.People[i].PrimaryImageTag = "default"
				}
				continue
			}
			tag, ok := urlTags[u]
			if !ok {
				tag = imageTag(u)
				urlTags[u] = tag
			}
			if d.People[i].ImageTags == nil {
				d.People[i].ImageTags = map[string]string{}
			}
			d.People[i].ImageTags["Primary"] = tag
			d.People[i].PrimaryImageTag = tag
		}
	}
}

// favoriteItems 返回收藏列表。Jellyfin/Emby 客户端的「收藏」页走这个 GET，
// 早先只实现了 POST/DELETE 开关，读侧会 404。
func (h *Handler) favoriteItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if uid := r.PathValue("userId"); uid != "" && uid != user.ID && !user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	q := h.parseItemQuery(r, user.ID)
	q.FavoriteOnly = true
	q.Limit = h.clampListLimit(q.Limit, 100)

	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		h.log.Error("load library access", "err", aerr)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !all {
		q.LibraryIDs = allowed
	}
	applyRatingLimit(user, &q)

	items, total, err := h.db.QueryItems(r.Context(), q)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		h.log.Error("query favorites", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, items, parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
}

func applyAggregate(ud *dto.UserItemDataDto, p store.WatchProgress) {
	if p.Total == 0 {
		return
	}
	unplayed := p.Unplayed
	ud.UnplayedItemCount = &unplayed
	ud.Played = p.Unplayed == 0
	if ud.Played {
		ud.PlayCount = 1
	}
}

func (h *Handler) queryItems(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	user, ok := h.actingUser(w, r, caller)
	if !ok {
		return
	}

	// 播放状态/收藏/续播筛选/播放日期排序都需要用户 ID。
	q := h.parseItemQuery(r, user.ID)

	// 演员不在 items 表里，转给 /Persons 的处理器（Android TV 的
	// 「演员」分组和第三方客户端的演员搜索会发 IncludeItemTypes=Person）。
	if onlyPersonTypes(q.Types) {
		h.persons(w, r)
		return
	}

	// 兜底：搜索词命中演员名时，把他的作品一并返回。
	// 给没有人物 UI 的客户端（爆米花、Infuse）用；匹配强度（关闭/完全相等/
	// 前缀/包含）和只认演员署名都在面板可配。
	q.MatchOrder = h.searchMatchOrder()
	if q.SearchTerm != "" && len(q.Persons) == 0 {
		q.ActorNames = h.searchPersonNames(strings.TrimSpace(q.SearchTerm))
		q.ActorOnly = h.searchPersonActorOnly()
	}

	// 客户端点演员时通常传 PersonIds（32 位哈希 ID），这里还原成名字再查。
	if ids := splitCSV(r.URL.Query().Get("PersonIds")); len(ids) > 0 {
		names, err := h.db.PersonNamesByIDs(r.Context(), ids)
		if err != nil {
			h.log.Error("resolve person ids", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		resolved := 0
		for _, id := range ids {
			if name := names[id]; name != "" {
				q.Persons = append(q.Persons, name)
				resolved++
			}
		}
		// 一个都没解析出来时返回空，不能退化成整库。
		if resolved == 0 && len(q.Persons) == 0 {
			writeJSON(w, http.StatusOK, dto.QueryResult{
				Items:            []*dto.BaseItemDto{},
				TotalRecordCount: 0,
				StartIndex:       q.StartIndex,
			})
			return
		}
	}

	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		h.log.Error("load library access", "err", aerr)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !all {
		q.LibraryIDs = allowed
	}
	applyRatingLimit(user, &q)

	// 兜底上限：客户端不带 Limit 时不要把整个库塞进一次响应。
	// TotalRecordCount 仍是全量，客户端可以继续用 StartIndex 翻页。
	maxItems := h.cfg.MaxItems
	if maxItems <= 0 {
		maxItems = 20000
	}
	if q.Limit <= 0 || q.Limit > maxItems {
		if q.Limit > maxItems {
			h.log.Warn("clamp item limit", "requested", q.Limit, "max", maxItems)
		}
		q.Limit = maxItems
	}

	// 合集（BoxSet）不在 items 表里：列表、成员、合集视图都在这里分流。
	if h.tryQueryCollections(w, r, user, q, allowed, all) {
		return
	}
	// 电影库列表按 Emby/Jellyfin 的「分组显示合集」把合集成员折叠成合集条目。
	if h.groupLibraryCollections(r, q) && h.writeGroupedLibraryCollections(w, r, user, q, allowed, all) {
		return
	}

	// SenPlayer 搜演员时把人物和媒体混在同一个 IncludeItemTypes 里
	// （Movie,Series,Video,Person）。演员不在 items 表，单独查一批和媒体
	// 拼成同一个结果；谁在前由面板 search_match_order 决定（默认片名优先）。
	reqStart := q.StartIndex
	if q.ParentID == "" && strings.TrimSpace(q.SearchTerm) != "" && containsFold(q.Types, "Person") {
		term := strings.TrimSpace(q.SearchTerm)
		q.Types = mediaTypesOnly(q.Types)

		mediaPage := func(start, limit int) ([]*dto.BaseItemDto, int, error) {
			if len(q.Types) == 0 {
				return nil, 0, nil
			}
			want := limit
			if want <= 0 {
				want = 1 // 这一页已经排满，只需要拿总数
			}
			mq := q
			mq.StartIndex = start
			mq.Limit = want
			rows, total, err := h.db.QueryItems(r.Context(), mq)
			if err != nil {
				return nil, 0, err
			}
			if limit <= 0 {
				return nil, total, nil
			}
			return h.itemsToDto(r, user, rows, parseItemFields(r)), total, nil
		}
		personPage := func(start, limit int) ([]*dto.BaseItemDto, int, error) {
			if limit <= 0 {
				limit = 1 // 只为了拿总数
			}
			list, total, err := h.db.ListPersonsInLibraries(r.Context(), term, start, limit, allowed, all)
			if err != nil {
				return nil, 0, err
			}
			out := make([]*dto.BaseItemDto, 0, len(list))
			for i := range list {
				out = append(out, h.personToDto(&list[i]))
			}
			return out, total, nil
		}

		titleFirst := !strings.EqualFold(h.searchMatchOrder(), "person")
		var out []*dto.BaseItemDto
		var mediaTotal, personTotal int
		remaining := q.Limit

		if titleFirst {
			mediaItems, mt, err := mediaPage(q.StartIndex, q.Limit)
			if err != nil {
				h.log.Error("query items media", "err", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			mediaTotal = mt
			out = append(out, mediaItems...)
			remaining -= len(mediaItems)

			personStart := 0
			if q.StartIndex >= mediaTotal {
				personStart = q.StartIndex - mediaTotal
			}
			personItems, pt, err := personPage(personStart, remaining)
			if err != nil {
				h.log.Error("query items persons", "err", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			personTotal = pt
			if remaining > 0 {
				out = append(out, personItems...)
			}
		} else {
			personItems, pt, err := personPage(q.StartIndex, q.Limit)
			if err != nil {
				h.log.Error("query items persons", "err", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			personTotal = pt
			out = append(out, personItems...)
			remaining -= len(personItems)

			mediaStart := 0
			if q.StartIndex >= personTotal {
				mediaStart = q.StartIndex - personTotal
			}
			mediaItems, mt, err := mediaPage(mediaStart, remaining)
			if err != nil {
				h.log.Error("query items media", "err", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			mediaTotal = mt
			if remaining > 0 {
				out = append(out, mediaItems...)
			}
		}

		writeJSON(w, http.StatusOK, dto.QueryResult{
			Items:            out,
			TotalRecordCount: mediaTotal + personTotal,
			StartIndex:       reqStart,
		})
		return
	}

	// 对齐 Jellyfin：没有 ParentId 时父级是用户根目录，非递归只返回它的
	// 子项（媒体库视图），而不是把整个库铺平。爆米花等客户端正是靠这个
	// 请求拿首页，旧逻辑会一次吐出 26 万条（实测 15s / 179MB）。
	if q.ParentID == "" && !q.Recursive && q.SearchTerm == "" && len(q.Persons) == 0 &&
		len(q.IDs) == 0 && q.NameStartsWith == "" {
		views, err := h.libraryViews(user)
		if err != nil {
			h.log.Error("load library views", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		views = filterByTypes(views, q.Types, q.ExcludeTypes)
		views = filterViewsByAccess(views, allowed, all)

		total := len(views)
		start := q.StartIndex
		if start > len(views) {
			start = len(views)
		}
		end := len(views)
		if q.Limit > 0 && start+q.Limit < end {
			end = start + q.Limit
		}

		writeJSON(w, http.StatusOK, dto.QueryResult{
			Items:            views[start:end],
			TotalRecordCount: total,
			StartIndex:       q.StartIndex,
		})
		return
	}

	items, total, err := h.db.QueryItems(r.Context(), q)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		h.log.Error("query items", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// 客户端也可能用 /Items?ParentId=季 列单集（不走 /Shows/{id}/Episodes）；
	// 单集列表同样提前预热首片源直链，播的时候少等一跳解析。
	if len(items) > 0 && len(q.Types) == 1 && q.Types[0] == store.TypeEpisode {
		if srcs, err := h.db.MediaSourcesByItems(r.Context(), itemIDs(items)); err == nil {
			r = r.WithContext(withPreloadedSources(r.Context(), srcs))
		}
		if direct := h.resolveDirectURLs(r, items); len(direct) > 0 {
			r = r.WithContext(withDirectURLs(r.Context(), direct))
		}
	}

	out := h.itemsToDto(r, user, items, parseItemFields(r))

	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            out,
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
}

func filterByTypes(items []*dto.BaseItemDto, types, excludes []string) []*dto.BaseItemDto {
	if len(types) == 0 && len(excludes) == 0 {
		return items
	}
	out := make([]*dto.BaseItemDto, 0, len(items))
	for _, it := range items {
		if len(types) > 0 && !containsFold(types, it.Type) {
			continue
		}
		if containsFold(excludes, it.Type) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

func appendUnique(list []string, v string) []string {
	for _, s := range list {
		if s == v {
			return list
		}
	}
	return append(list, v)
}

func itemIDs(items []*store.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// detailProbeWaitMax 是详情页等待首选片源首次 ffprobe 的上限。
// 详情页是用户主动进入的页面，且只在该片源从未探测时才等一次，
// 2s 足以覆盖常见的 115 云盘 ffprobe（约 1~2s），又不会让打开详情明显卡顿。
const detailProbeWaitMax = 2 * time.Second

// detailProbeWait 复用 LIME_PROBE_SYNC_WAIT（0 表示不等待），但不超过 detailProbeWaitMax。
func (h *Handler) detailProbeWait() time.Duration {
	d := h.cfg.ProbeSyncWait
	if d <= 0 {
		return 0
	}
	if d > detailProbeWaitMax {
		return detailProbeWaitMax
	}
	return d
}

func (h *Handler) getItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	id := r.PathValue("itemId")
	it, err := h.db.GetItem(r.Context(), id)
	if err != nil {
		// 媒体库本身也是 Jellyfin 的 CollectionFolder。Infuse 打开库时会
		// 请求 /Users/{id}/Items/{libraryId}，不能只查 items 表。
		if lib, lerr := h.db.GetLibrary(r.Context(), id); lerr == nil {
			if !h.canAccessLibrary(r.Context(), user, lib.ID) {
				writeError(w, http.StatusNotFound, "item not found")
				return
			}
			writeJSON(w, http.StatusOK, h.libraryViewDto(lib))
			return
		}
		// 合集（BoxSet）不是 items 行，按 ID 查 collections 表合成详情。
		if id == collectionsViewID {
			if v := h.collectionsViewDto(r.Context(), user); v != nil {
				writeJSON(w, http.StatusOK, v)
				return
			}
		}
		if c, cerr := h.db.GetCollection(r.Context(), id); cerr == nil && c != nil {
			if d, ok := h.collectionDetailDto(r.Context(), user, c, parseItemFields(r)); ok {
				writeJSON(w, http.StatusOK, d)
				return
			}
		}
		// 演员不是 media item；客户端点演员时可能直接请求 /Items/{personId}。
		if looksLikePersonID(id) {
			if p, perr := h.db.PersonImageByID(r.Context(), id); perr == nil {
				writeJSON(w, http.StatusOK, h.personToDto(p))
				return
			}
		}
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}

	d := h.itemsToDto(r, user, []*store.Item{it}, parseItemFields(r))[0]
	// 详情页总是带演员表：Hills 打开详情时不传 Fields=People，拿到空数组后
	// 就不显示演职人员。列表接口仍按 Fields 走，避免响应变大。
	if len(d.People) == 0 && it.People != "" {
		d.People = parsePeople(it.People)
		h.fillPeopleImages(r.Context(), []*dto.BaseItemDto{d})
	}
	// 单集详情总是带 Emby 章节标记：SenPlayer 不传 Fields=Chapters 也要能拿到。
	d.Chapters = h.chaptersForItem(r.Context(), it)
	// 详情打开时后台预取外部片头片尾库，等真正起播时标记通常已经就绪。
	h.prefetchExternalForItem(it)

	sources, err := h.db.MediaSourcesByItem(r.Context(), id)
	if err == nil && len(sources) > 0 {
		sources = h.orderSources(user.ID, sources, nil)
		// 详情页首选片源走高优先级探测，其余版本维持普通队列。
		// 只处理当前条目，不扩展整剧/整季。
		// 详情打开的探测走 EnqueueDetail：critical 积压时退回普通队列，
		// 把 critical 留给真正等待起播的 PlaybackInfo。
		waitCh := h.prober.EnqueueDetail(sources[0])
		for _, s := range sources[1:] {
			h.prober.Enqueue(s)
		}
		// 片源首次打开时短暂等 ffprobe：SenPlayer 等客户端会缓存详情，
		// 首次响应若只有文件名解析的基础轨道，之后不一定重取。
		// 已探测（或跳过探测）的片源 EnqueueDetail 返回 nil，不等待也不多查库。
		if waitCh != nil {
			probeStart := time.Now()
			probe.WaitAll([]<-chan struct{}{waitCh}, h.detailProbeWait())
			// 探测结果只写回了数据库，已加载的条目/片源还是旧值，重新读一次。
			if fresh, ferr := h.db.GetItem(r.Context(), id); ferr == nil {
				it = fresh
				d.DateModified = itemModifiedAt(it)
				d.DateLastSaved = itemModifiedAt(it)
				d.RunTimeTicks = it.RunTimeTicks
			}
			if fresh, ferr := h.db.MediaSourcesByItem(r.Context(), id); ferr == nil && len(fresh) > 0 {
				sources = h.orderSources(user.ID, fresh, nil)
			}
			if ms := time.Since(probeStart).Milliseconds(); ms > 300 {
				h.log.Info("item detail probe wait", "item", id, "probe_ms", ms)
			}
		}
		sourceIDs := make([]string, len(sources))
		for i, s := range sources {
			sourceIDs[i] = s.ID
		}
		streamsBy, serr := h.db.MediaStreamsBySources(r.Context(), sourceIDs)
		if serr != nil {
			h.log.Warn("load detail media streams", "item", id, "err", serr)
			streamsBy = nil
		}
		d.MediaSources = make([]dto.MediaSourceDto, 0, len(sources))
		for _, s := range sources {
			d.MediaSources = append(d.MediaSources, h.mediaSourceDtoWithStreams(r, id, s, it.RunTimeTicks, streamsBy[s.ID]))
		}
		h.prewarmDetailPlayback(r, it, sources[0], d.MediaSources)
	}

	writeJSON(w, http.StatusOK, d)
}

// prewarmDetailPlayback 在打开详情页时后台预热当前条目的首选片源：
// 解析 PanSave → CDN 直链写入 resolvedLinks 缓存，PlaybackInfo / 302 直接命中。
// 只处理当前条目（电影 1 个片源、单集当前这一集的片源），不会触发整剧/整季探测，
// 几千集的剧打开某一集也只会预热那一集。
// 缓存已命中且客户端会直接用 DirectStreamUrl 时，顺带把详情响应里的地址换成 CDN 直链。
func (h *Handler) prewarmDetailPlayback(r *http.Request, it *store.Item, src *store.MediaSource, dtos []dto.MediaSourceDto) {
	if h == nil || it == nil || src == nil || len(dtos) == 0 {
		return
	}
	if src.Cloud == "local" || strings.TrimSpace(src.URL) == "" {
		return
	}
	if !h.resolveRedirect.Load() || usesRelativeStreamURL(r) {
		return
	}
	loc := h.streamLocation(r, src.URL)
	if strings.TrimSpace(loc) == "" {
		return
	}
	ua := r.UserAgent()
	if final, ok := lookupResolvedLink(loc, ua); ok && final != "" {
		if h.playbackDirect.Load() && !h.mediaPathStrm(r) && h.directURLClientAllowed(ua) {
			dtos[0].DirectStreamUrl = safeLocation(final)
		}
		return
	}
	h.warmDirectLocation(src, loc, ua)
}

// sourceBitrate 用文件大小和总时长估算码率；优先用片源自己的时长（探测过才有）。
func sourceBitrate(s *store.MediaSource, runtimeTicks int64) int64 {
	if s.Size <= 0 {
		return 0
	}
	ticks := s.DurationTicks
	if ticks <= 0 {
		ticks = runtimeTicks
	}
	if ticks <= 0 {
		return 0
	}
	seconds := float64(ticks) / 10_000_000
	if seconds <= 0 {
		return 0
	}
	return int64(float64(s.Size) * 8 / seconds)
}

// isPictureStream 判断 Video 轨道其实是内嵌封面。
// ffprobe 对 attached picture 常报 avg_frame_rate=90000/1，不能只看帧率为 0。
func isPictureStream(st *store.MediaStream) bool {
	if st.Type != "Video" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(st.Codec)) {
	case "mjpeg", "png", "bmp", "gif", "webp":
	default:
		return false
	}
	if st.FrameRate <= 0 || st.FrameRate >= 1000 {
		return true
	}
	return strings.HasPrefix(strings.ToLower(st.PixelFormat), "yuvj")
}

// 外挂字幕的流序号从固定基址开始：容器轨道数是 ffprobe 探测完才确定的，
// 用「容器轨道数 + i」编号的话，探测一完成序号就整体后移，客户端缓存下来的
// 序号会 404。固定基址与容器轨道数无关，探测前后都稳定。
const externalSubtitleIndexBase = 10000

func (h *Handler) subtitleURL(r *http.Request, itemID, sourceID string, index int, format string) string {
	u := "/Videos/" + itemID + "/" + sourceID +
		"/Subtitles/" + strconv.Itoa(index) + "/Stream." + format
	// 和视频 DirectStreamUrl 保持一致：Yamby/Filmly 会拼服务器地址，给相对路径。
	if !usesRelativeStreamURL(r) {
		u = externalBase(r) + u
	}
	if h.streamAuth.Load() {
		if tok := parseAuth(r).Token; tok != "" {
			u += "?api_key=" + url.QueryEscape(tok)
		}
	}
	return u
}

func rangeLabel(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "", "SDR":
		return "SDR"
	case "DOVI", "DV", "DOLBY VISION":
		return "DV"
	case "HDR10+":
		return "HDR10+"
	case "HDR10":
		return "HDR10"
	case "HDR":
		return "HDR"
	default:
		return strings.ToUpper(strings.TrimSpace(v))
	}
}

func resolutionLabel(height int) string {
	switch {
	case height >= 2000:
		return "2160p"
	case height >= 1000:
		return "1080p"
	case height >= 700:
		return "720p"
	case height > 0:
		return fmt.Sprintf("%dp", height)
	default:
		return ""
	}
}

func humanSize(size int64) string {
	if size >= 1_000_000_000 {
		return fmt.Sprintf("%.1fGB", float64(size)/1e9)
	}
	return fmt.Sprintf("%.0fMB", float64(size)/1e6)
}

func intPtr(v int) *int { return &v }

func firstPositive(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func (h *Handler) mediaSourceDto(r *http.Request, itemID string, s *store.MediaSource, runtimeTicks int64) dto.MediaSourceDto {
	streams, _ := h.db.MediaStreamsBySource(r.Context(), s.ID)
	return h.mediaSourceDtoWithStreams(r, itemID, s, runtimeTicks, streams)
}

// mediaSourceDtoWithStreams 复用已经批量查好的轨道，详情页多版本不用逐个查库。
func (h *Handler) mediaSourceDtoWithStreams(r *http.Request, itemID string, s *store.MediaSource, runtimeTicks int64, streams []*store.MediaStream) dto.MediaSourceDto {
	bitrate := sourceBitrate(s, runtimeTicks)
	// 默认字幕索引：normalizeStreamDefaults 会把首选中文标成 IsDefault。
	// 只给 IsDefault、不带 index 的客户端不会自己选中文字幕，会把索引补上。
	ms, defaultAudio, defaultSubtitle := h.mediaStreamDtos(r, itemID, s, streams, bitrate, true)

	name := h.sourceDisplayName(s, streams, bitrate)
	// Path 给 PanSave 观察（必须是 /strm 形状），DirectStreamUrl 才是客户端
	// 实际播放的地址（必须走反代，否则 /strm 通道没有 device_id，不会分配副本）。
	pathURL := h.sourcePath(r, itemID, s.ID, s.URL)
	streamURL := h.mediaStreamURL(r, itemID, s.ID)

	return dto.MediaSourceDto{
		Protocol:             "Http",
		Id:                   s.ID,
		Path:                 pathURL,
		DirectStreamUrl:      streamURL,
		Type:                 "Default",
		Name:                 name,
		Container:            s.Container,
		Size:                 s.Size,
		Bitrate:              bitrate,
		IsRemote:             true,
		SupportsDirectPlay:   true,
		SupportsDirectStream: true,
		SupportsTranscoding:  false,
		// 片源还没探测出时长时回退条目时长（TMDB/NFO 可能已经有了），
		// 否则详情页起播前一直显示未知时长。
		RunTimeTicks:               firstPositive(s.DurationTicks, runtimeTicks),
		MediaStreams:               ms,
		DefaultAudioStreamIndex:    defaultAudio,
		DefaultSubtitleStreamIndex: defaultSubtitle,
		SupportsProbing:            true,
		TranscodingSubProtocol:     "http",
	}
}

// mediaStreamDtos 把库里的轨道转成 Jellyfin DTO，并返回默认音频、默认字幕的
// 轨道索引。externalSubs=true 时顺带扫同目录外挂字幕：目录扫描有 60 秒缓存，
// 同目录多个片源只读一次；列表路径由调用方按目录预算决定是否开启。
func (h *Handler) mediaStreamDtos(r *http.Request, itemID string, s *store.MediaSource, streams []*store.MediaStream, bitrate int64, externalSubs bool) ([]dto.MediaStreamDto, *int, *int) {
	ms := make([]dto.MediaStreamDto, 0, len(streams))

	for _, st := range streams {
		typ := st.Type
		// 内嵌封面不是可播放轨道。部分客户端（Yamby）会把它算进视频轨道，
		// 从而报「有视频轨道但都不可播放」，这里直接不返回。
		if typ == "EmbeddedImage" || (typ == "Video" && isPictureStream(st)) {
			continue
		}
		var vRange, vRangeType string
		if typ == "Video" {
			vRange, vRangeType = videoColorRange(st)
		}
		d := dto.MediaStreamDto{
			Type:                   typ,
			Index:                  st.Index,
			Codec:                  st.Codec,
			Width:                  st.Width,
			Height:                 st.Height,
			BitRate:                st.BitRate,
			BitDepth:               st.BitDepth,
			Channels:               st.Channels,
			VideoRange:             vRange,
			VideoRangeType:         vRangeType,
			Profile:                st.Profile,
			AspectRatio:            st.AspectRatio,
			IsInterlaced:           st.IsInterlaced,
			ColorPrimaries:         st.ColorPrimaries,
			ColorTransfer:          st.ColorTransfer,
			ColorSpace:             st.ColorSpace,
			PixelFormat:            st.PixelFormat,
			SampleRate:             st.SampleRate,
			ChannelLayout:          st.ChannelLayout,
			IsDefault:              st.IsDefault,
			IsForced:               st.IsForced,
			IsExternal:             false,
			IsTextSubtitleStream:   typ == "Subtitle",
			SupportsExternalStream: typ == "Subtitle",
			// 内嵌字幕用 Embed；普通音视频轨道不填（Jellyfin 的
			// SubtitleDeliveryMethod 没有 "File" 这个值，填错会让 Kotlin SDK
			// 客户端反序列化失败）。
			DeliveryMethod: embeddedSubtitleMethod(typ),
			DisplayTitle:   streamDisplayTitle(st),
			Language:       st.Language,
			Title:          st.Title,
		}
		if typ == "Video" {
			// 视频轨道常常没有单独码率，用文件大小/时长估算兜底。
			if d.BitRate <= 0 {
				d.BitRate = bitrate
			}
			if title := videoDoViTitle(st); title != "" {
				d.VideoDoViTitle = title
			}
			if st.DvProfile > 0 {
				d.DvProfile = intPtr(st.DvProfile)
				if st.DvLevel > 0 {
					d.DvLevel = intPtr(st.DvLevel)
				}
				if st.DvVersionMajor > 0 {
					d.DvVersionMajor = intPtr(st.DvVersionMajor)
				}
				if st.DvVersionMinor > 0 {
					d.DvVersionMinor = intPtr(st.DvVersionMinor)
				}
				rpu, el, bl, compat := st.RpuPresentFlag, st.ElPresentFlag, st.BlPresentFlag, st.DvBlSignalCompatibilityID
				d.RpuPresentFlag = &rpu
				d.ElPresentFlag = &el
				d.BlPresentFlag = &bl
				d.DvBlSignalCompatibilityId = &compat
			}
			if st.Hdr10PlusPresent {
				v := true
				d.Hdr10PlusPresentFlag = &v
			}
		}
		if st.FrameRate > 0 {
			v := st.FrameRate
			d.RealFrameRate = &v
			d.AverageFrameRate = &v
		}
		if st.Level > 0 {
			v := st.Level
			d.Level = &v
		}
		ms = append(ms, d)
	}

	// 外挂字幕：同目录、同文件名的 .srt/.ass/.ssa/.vtt
	if externalSubs && r != nil {
		subs := strm.FindSubtitles(s.StrmPath)
		if len(subs) > maxExternalSubtitlesPerSource {
			subs = subs[:maxExternalSubtitlesPerSource]
		}
		for i, sub := range subs {
			index := externalSubtitleIndexBase + i
			ms = append(ms, dto.MediaStreamDto{
				Type:                   "Subtitle",
				Index:                  index,
				Codec:                  sub.Format,
				IsDefault:              false,
				IsExternal:             true,
				IsTextSubtitleStream:   true,
				SupportsExternalStream: true,
				DeliveryMethod:         "External",
				DeliveryUrl:            h.subtitleURL(r, itemID, s.ID, index, sub.Format),
				Language:               sub.Language,
				Title:                  sub.Title,
				DisplayTitle:           sub.Title,
			})
		}
	}

	ms, defaultAudio := normalizeStreamDefaults(ms)
	return ms, defaultAudio, defaultSubtitleIndex(ms)
}

// defaultSubtitleIndex 返回被 normalizeStreamDefaults 标成默认的字幕索引。
func defaultSubtitleIndex(ms []dto.MediaStreamDto) *int {
	for i := range ms {
		if ms[i].Type == "Subtitle" && ms[i].IsDefault {
			idx := ms[i].Index
			return &idx
		}
	}
	return nil
}

// normalizeStreamDefaults 只调整默认标记，不移动、不截断轨道。
//
// 以前会按简繁把字幕重排到数组末尾：客户端如果按数组位置映射文件轨道，
// 就会把「第一条中文」映射成「文件里的第一条英文字幕」。实测 SenPlayer
// 就会出现详情页选了简体、起播却显示英文。保持文件原始顺序、Index 原样，
// 只把首选中文标成 IsDefault，客户端按位置或索引都能对上。
//
// 字幕优先级：简体 > 繁体 > 其他中文；没有中文时保留文件自带的默认字幕。
// 音频优先容器默认音轨（通常就是原声），没有默认标记再用第一条。
func normalizeStreamDefaults(ms []dto.MediaStreamDto) ([]dto.MediaStreamDto, *int) {
	bestSub, bestRank := -1, 99
	for i := range ms {
		if ms[i].Type != "Subtitle" {
			continue
		}
		if r := subtitleRank(ms[i]); r < bestRank {
			bestSub, bestRank = i, r
		}
	}
	if bestSub >= 0 && bestRank <= 2 {
		for i := range ms {
			if ms[i].Type == "Subtitle" {
				ms[i].IsDefault = false
			}
		}
		ms[bestSub].IsDefault = true
	} else if bestSub >= 0 {
		// 没有中文：保留文件自带的默认字幕，但只留一条。
		first := -1
		for i := range ms {
			if ms[i].Type == "Subtitle" && ms[i].IsDefault {
				first = i
				break
			}
		}
		if first >= 0 {
			for i := range ms {
				if ms[i].Type == "Subtitle" {
					ms[i].IsDefault = i == first
				}
			}
		}
	}

	audioIdx := -1
	for i := range ms {
		if ms[i].Type == "Audio" && ms[i].IsDefault {
			audioIdx = ms[i].Index
			break
		}
	}
	if audioIdx < 0 {
		for i := range ms {
			if ms[i].Type == "Audio" {
				audioIdx = ms[i].Index
				break
			}
		}
	}
	for i := range ms {
		if ms[i].Type == "Audio" {
			ms[i].IsDefault = audioIdx >= 0 && ms[i].Index == audioIdx
		}
	}

	var defaultAudio *int
	if audioIdx >= 0 {
		v := audioIdx
		defaultAudio = &v
	}
	return ms, defaultAudio
}

// subtitleRank：0 简体、1 繁体、2 其他中文、3 其他语言。
func subtitleRank(m dto.MediaStreamDto) int {
	s := strings.ToLower(m.Language + " " + m.Title + " " + m.DisplayTitle)
	switch {
	case strings.Contains(s, "simplified"), strings.Contains(s, "简体"),
		strings.Contains(s, "hans"), strings.Contains(s, "chs"):
		return 0
	case strings.Contains(s, "traditional"), strings.Contains(s, "繁体"),
		strings.Contains(s, "hant"), strings.Contains(s, "cht"):
		return 1
	case strings.HasPrefix(strings.ToLower(m.Language), "zh"), strings.EqualFold(m.Language, "chi"):
		return 2
	default:
		return 3
	}
}

func (h *Handler) userViews(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	user, ok := h.actingUser(w, r, caller)
	if !ok {
		return
	}
	allowed, all, err := h.allowedLibraries(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	items, err := h.libraryViews(user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	items = filterViewsByAccess(items, allowed, all)

	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            items,
		TotalRecordCount: len(items),
	})
}

// userViewGroupingOptions 是 Jellyfin 新客户端（Infuse 8.x）连接时探测的
// 库分组选项。LiMe 不用服务端分组，返回空数组即可，但必须是 200/[] 而不是 404。
func (h *Handler) userViewGroupingOptions(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	user, ok := h.actingUser(w, r, caller)
	if !ok {
		return
	}
	allowed, all, err := h.allowedLibraries(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	views, err := h.libraryViews(user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	views = filterViewsByAccess(views, allowed, all)
	out := make([]map[string]string, 0, len(views))
	for _, v := range views {
		out = append(out, map[string]string{"Name": v.Name, "Id": v.Id})
	}
	writeJSON(w, http.StatusOK, out)
}

// libraryViews 把媒体库映射成 Jellyfin 的 CollectionFolder。
// Jellyfin 在没有 ParentId 时会把查询落在 UserRootFolder 上，非递归返回的
// 就是这些视图；不能退回「全库无过滤」，否则 26 万条会一次性返回。
func (h *Handler) libraryViews(user *store.User) ([]*dto.BaseItemDto, error) {
	libs, err := h.db.ListLibraries(context.Background())
	if err != nil {
		return nil, err
	}

	items := make([]*dto.BaseItemDto, 0, len(libs)+1)
	for _, lib := range libs {
		items = append(items, h.libraryViewDto(lib))
	}
	// 有可见合集时追加「合集」视图（CollectionType=boxsets），关闭总开关后不出现。
	if v := h.collectionsViewDto(context.Background(), user); v != nil {
		items = append(items, v)
	}
	return items, nil
}

// libraryViewDto 把媒体库转成 Jellyfin 的 CollectionFolder。
func (h *Handler) libraryViewDto(lib *store.Library) *dto.BaseItemDto {
	_, primaryTag, _, backdropTag := h.libraryArtwork(lib)
	imageTags := map[string]string{}
	if primaryTag != "" {
		imageTags["Primary"] = primaryTag
	}
	backdrops := []string{}
	if backdropTag != "" {
		backdrops = append(backdrops, backdropTag)
	}
	// Infuse 解析 Views 时要求 DateCreated 是有效时间；缺字段会直接
	// 停止后续请求，表现为登录成功但一直“无法连接服务器”。
	createdAt := lib.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	return &dto.BaseItemDto{
		Name:               lib.Name,
		ServerId:           h.serverID,
		Id:                 lib.ID,
		SortName:           lib.Name,
		DateCreated:        createdAt.UTC().Format(time.RFC3339Nano),
		ImageTags:          imageTags,
		PrimaryImageTag:    primaryTag,
		PrimaryImageItemId: lib.ID,
		BackdropImageTags:  backdrops,
		ImageBlurHashes:    map[string]any{},
		// Emby 客户端按数组解析，null 会导致部分客户端渲染中断。
		Genres:         []string{},
		People:         []dto.PersonDto{},
		LocationType:   "Remote",
		Type:           "CollectionFolder",
		IsFolder:       true,
		CollectionType: collectionType(lib.Kind),
		UserData:       &dto.UserItemDataDto{Key: lib.ID, ItemId: lib.ID},
	}
}

func (h *Handler) showSeasons(w http.ResponseWriter, r *http.Request) {
	h.queryByParent(w, r, r.PathValue("seriesId"), []string{store.TypeSeason}, false)
}

func (h *Handler) showEpisodes(w http.ResponseWriter, r *http.Request) {
	h.queryByParent(w, r, r.PathValue("seriesId"), []string{store.TypeEpisode}, true)
}

func (h *Handler) queryByParent(w http.ResponseWriter, r *http.Request, parentID string, types []string, recursive bool) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	parent, err := h.db.GetItem(r.Context(), parentID)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !h.canAccessLibrary(r.Context(), user, parent.LibraryID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	// 没带 Limit 时按 Jellyfin 语义返回全部（上限仍是 MaxItems）。以前默认
	// 截到 1000 集，SenPlayer 打开蜡笔小新/柯南这种超长剧只看到前 1000 集。
	defaultLimit := h.cfg.MaxItems
	if defaultLimit <= 0 {
		defaultLimit = 20000
	}
	q := store.ItemQuery{
		ParentID:   parentID,
		Recursive:  recursive,
		Types:      types,
		SeasonID:   r.URL.Query().Get("SeasonId"),
		StartIndex: atoiDefault(r.URL.Query().Get("StartIndex"), 0),
		Limit:      h.clampListLimit(atoiDefault(r.URL.Query().Get("Limit"), 0), defaultLimit),
	}
	applyRatingLimit(user, &q)

	items, total, err := h.db.QueryItems(r.Context(), q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if len(types) == 1 && types[0] == store.TypeEpisode && len(items) > 0 {
		h.prefetchExternalForItems(items)
		// 片源只查一次，resolveDirectURLs 和 itemsToDto 共用。
		if srcs, err := h.db.MediaSourcesByItems(r.Context(), itemIDs(items)); err == nil {
			r = r.WithContext(withPreloadedSources(r.Context(), srcs))
		}
	}

	// VidHub 起播时会直接拿 Episodes 列表里的 DirectStreamUrl，不再调
	// PlaybackInfo；这里预解析成 CDN 直链，省掉播放时每次探测回源 LiMe。
	if recursive && len(types) == 1 && types[0] == store.TypeEpisode {
		if direct := h.resolveDirectURLs(r, items); len(direct) > 0 {
			r = r.WithContext(withDirectURLs(r.Context(), direct))
		}
	}

	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, items, parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
}

func (h *Handler) latestItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	v := r.URL.Query()
	limit := h.clampListLimit(atoiDefault(v.Get("Limit"), 20), 20)
	types := normalizeTypes(splitCSV(v.Get("IncludeItemTypes")))
	parentID := v.Get("ParentId")
	groupItems := !strings.EqualFold(v.Get("GroupItems"), "false")

	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if parentID != "" && !all {
		ok := true
		if lib, err := h.db.GetLibrary(r.Context(), parentID); err == nil {
			ok = h.canAccessLibrary(r.Context(), user, lib.ID)
		} else if it, err := h.db.GetItem(r.Context(), parentID); err == nil {
			ok = h.canAccessLibrary(r.Context(), user, it.LibraryID)
		}
		if !ok {
			writeJSON(w, http.StatusOK, []*dto.BaseItemDto{})
			return
		}
	}

	// 剧集库的「最新」按剧集吐卡片：同一部剧的多个新单集只出现一次。
	// 否则首页会变成「第 180 集、第 181 集、第 182 集……」，全是同一部剧。
	if parentID != "" && groupItems {
		if lib, err := h.db.GetLibrary(r.Context(), parentID); err == nil && lib.Kind == "tvshows" {
			wantSeries := len(types) == 0 || containsFold(types, store.TypeSeries)
			wantEpisodes := containsFold(types, store.TypeEpisode)
			if wantSeries && !wantEpisodes {
				items, err := h.db.LatestSeries(r.Context(), parentID, limit)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "internal error")
					return
				}
				writeJSON(w, http.StatusOK, h.itemsToDto(r, user, filterByRating(user, items), parseItemFields(r)))
				return
			}
		}
	}

	if len(types) == 0 {
		// 电影/混合库默认返回电影和单集。
		types = []string{store.TypeMovie, store.TypeEpisode}
	}
	q := store.ItemQuery{
		ParentID:   parentID,
		Recursive:  parentID != "",
		Types:      types,
		SortBy:     []string{"DateCreated"},
		Descending: true,
		Limit:      limit,
		SkipTotal:  true,
	}
	if !all {
		q.LibraryIDs = allowed
	}
	applyRatingLimit(user, &q)

	items, _, err := h.db.QueryItems(r.Context(), q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// Jellyfin 的 /Items/Latest 返回裸数组，不是 QueryResult。
	// 爆米花等客户端按数组解析，返回对象会导致首页各库横排空白。
	writeJSON(w, http.StatusOK, h.latestToDto(r, user, items, parseItemFields(r)))
}

// latestToDto 在 itemsToDto 基础上补单集的 SeriesName / SeasonName。
// 首页单集卡片要靠这两个字段显示归属剧名，缺失时多数客户端不渲染。
func (h *Handler) latestToDto(r *http.Request, user *store.User, items []*store.Item, fields ...itemFields) []*dto.BaseItemDto {
	out := h.itemsToDto(r, user, items, fields...)
	if len(items) == 0 {
		return out
	}

	ids := make([]string, 0, len(items)*2)
	for _, it := range items {
		if it.SeriesID != "" {
			ids = append(ids, it.SeriesID)
		}
		if it.SeasonID != "" {
			ids = append(ids, it.SeasonID)
		}
	}
	if len(ids) == 0 {
		return out
	}

	byID, err := h.db.ItemsByIDs(r.Context(), ids)
	if err != nil {
		return out
	}
	for i, it := range items {
		if s, ok := byID[it.SeriesID]; ok {
			out[i].SeriesName = s.Name
		}
		if s, ok := byID[it.SeasonID]; ok {
			out[i].SeasonName = s.Name
		}
	}
	return out
}

// resumeItems 返回继续观看列表。数据来自 playstates：有进度、没看完。
func (h *Handler) resumeItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	v := r.URL.Query()
	limit := atoiDefault(v.Get("Limit"), 20)
	start := atoiDefault(v.Get("StartIndex"), 0)
	types := normalizeTypes(splitCSV(v.Get("IncludeItemTypes")))

	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	var libIDs []string
	if !all {
		libIDs = allowed
	}
	// 权限/分级过滤下推到 SQL：既避免分页后过滤导致页不满，
	// 也保证 TotalRecordCount 是过滤后的真实总数。
	// ParentId 下推：库内「继续观看」不应该混进别的库。
	ids, total, err := h.db.ResumeItemIDs(r.Context(), user.ID, types, libIDs, maxRatingOf(user), limit, start, v.Get("ParentId"))
	if err != nil {
		h.log.Error("resume items", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	byID, err := h.db.ItemsByIDs(r.Context(), ids)
	if err != nil {
		h.log.Error("load resume items", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// ResumeItemIDs 已按最近播放排好序，这里保持顺序。
	items := make([]*store.Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			items = append(items, it)
		}
	}

	// 从「继续观看」直接点播放时，客户端也会用列表里的 DirectStreamUrl。
	if direct := h.resolveDirectURLs(r, items); len(direct) > 0 {
		r = r.WithContext(withDirectURLs(r.Context(), direct))
	}

	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, items, parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       start,
	})
}

// nextUp 返回看过的剧集接下来该看的一集，对应 Jellyfin 的「接下来看」。
// 支持 enableResumable / enableRewatching / nextUpDateCutoff / parentId
// / enableTotalRecordCount，与官方客户端的去重逻辑对齐。
func (h *Handler) nextUp(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	user, ok := h.actingUser(w, r, caller)
	if !ok {
		return
	}

	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	var libIDs []string
	if !all {
		libIDs = allowed
	}

	v := r.URL.Query()
	start := atoiDefault(v.Get("StartIndex"), 0)
	limit := h.clampListLimit(atoiDefault(v.Get("Limit"), 25), 25)
	parentID := strings.TrimSpace(v.Get("ParentId"))

	// 父级不可见时直接返回空，不能靠 store 解析出一个越权媒体库。
	if parentID != "" && !all {
		accessible := true
		if lib, err := h.db.GetLibrary(r.Context(), parentID); err == nil {
			accessible = h.canAccessLibrary(r.Context(), user, lib.ID)
		} else if it, err := h.db.GetItem(r.Context(), parentID); err == nil {
			accessible = h.canAccessLibrary(r.Context(), user, it.LibraryID)
		}
		if !accessible {
			writeJSON(w, http.StatusOK, dto.QueryResult{
				Items:            []*dto.BaseItemDto{},
				TotalRecordCount: 0,
				StartIndex:       start,
			})
			return
		}
	}

	// 官方默认 true；LiMe 面板默认 false，避免和继续观看重复。
	includeResumable := queryBoolDefault(v.Get("EnableResumable"), h.nextUpIncludeResumable())
	includeRewatching := queryBoolDefault(v.Get("EnableRewatching"), false)
	cutoff := parseNextUpCutoff(v.Get("NextUpDateCutoff"))
	if cutoff == 0 {
		if days := h.nextUpLookbackDays(); days > 0 {
			cutoff = time.Now().AddDate(0, 0, -days).Unix()
		}
	}

	items, total, err := h.db.NextUpQuery(r.Context(), store.NextUpOptions{
		UserID:            user.ID,
		Limit:             limit,
		Start:             start,
		SeriesID:          v.Get("SeriesId"),
		ParentID:          parentID,
		LibraryIDs:        libIDs,
		MaxRating:         maxRatingOf(user),
		IncludeResumable:  includeResumable,
		IncludeRewatching: includeRewatching,
		DateCutoff:        cutoff,
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		h.log.Error("next up", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if direct := h.resolveDirectURLs(r, items); len(direct) > 0 {
		r = r.WithContext(withDirectURLs(r.Context(), direct))
	}

	if !queryBoolDefault(v.Get("EnableTotalRecordCount"), true) {
		total = 0
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, items, parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       start,
	})
}

// parseNextUpCutoff 解析客户端的 NextUpDateCutoff（ISO 8601 或日期）。
// 解析不了返回 0，由调用方回退到面板的回看时间窗。
func parseNextUpCutoff(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z0700",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func (h *Handler) parseItemQuery(r *http.Request, userID string) store.ItemQuery {
	v := r.URL.Query()
	filters := splitCSV(v.Get("Filters"))
	q := store.ItemQuery{
		UserID:          userID,
		IDs:             splitCSV(v.Get("Ids")),
		NameStartsWith:  v.Get("NameStartsWith"),
		ParentID:        v.Get("ParentId"),
		Recursive:       strings.EqualFold(v.Get("Recursive"), "true"),
		Types:           normalizeTypes(splitCSV(v.Get("IncludeItemTypes"))),
		ExcludeTypes:    normalizeTypes(splitCSV(v.Get("ExcludeItemTypes"))),
		Genres:          queryList(v, "Genres", "genres"),
		Years:           parseInts(v.Get("Years")),
		OfficialRatings: splitCSV(v.Get("OfficialRatings")),
		SeasonID:        v.Get("SeasonId"),
		SeriesID:        v.Get("SeriesId"),
		AnyProviderIDs:  queryList(v, "AnyProviderIdEquals", "anyProviderIdEquals"),
		ScrapeState:     v.Get("ScrapeState"),
		Persons:         splitCSV(v.Get("Person")),
		FavoriteOnly: strings.EqualFold(v.Get("IsFavorite"), "true") ||
			containsFold(filters, "IsFavorite"),
		PlayedOnly: strings.EqualFold(v.Get("IsPlayed"), "true") ||
			containsFold(filters, "IsPlayed"),
		// Jellyfin 的 IsPlayed=false 等价于只看未看。
		UnplayedOnly: strings.EqualFold(v.Get("IsPlayed"), "false") ||
			containsFold(filters, "IsUnplayed"),
		ResumableOnly: strings.EqualFold(v.Get("IsResumable"), "true") ||
			containsFold(filters, "IsResumable"),
		SearchTerm: v.Get("SearchTerm"),
		SortBy:     splitCSV(v.Get("SortBy")),
		Descending: strings.EqualFold(v.Get("SortOrder"), "Descending"),
		StartIndex: atoiDefault(v.Get("StartIndex"), 0),
		Limit:      atoiDefault(v.Get("Limit"), 0),
		// Jellyfin 客户端可以明确表示不需要总数，跳过 COUNT(*)。
		SkipTotal: strings.EqualFold(v.Get("EnableTotalRecordCount"), "false"),
	}
	// GenreIds 是 /Genres 或 /Items/Filters2 返回的 ID，先还原成名字，
	// 再交给 store 和 Genres 走同一套 item_genres 过滤。
	if ids := queryList(v, "GenreIds", "genreIds"); len(ids) > 0 {
		h.resolveGenreIDs(&q, ids)
	}
	return q
}

// resolveGenreIDs 把客户端传来的类型 ID 还原成类型名。
// 一个都解析不出来时置 NoResults，避免忽略筛选退化成整库返回。
func (h *Handler) resolveGenreIDs(q *store.ItemQuery, ids []string) {
	opts, err := h.filterOptionsFor(nil)
	if err != nil {
		h.log.Error("resolve genre ids", "err", err)
		q.NoResults = true
		return
	}
	byID := make(map[string][]string, len(opts.Genres)*2)
	add := func(id string, names ...string) {
		if id == "" || len(names) == 0 {
			return
		}
		seen := make(map[string]bool, len(byID[id]))
		for _, n := range byID[id] {
			seen[n] = true
		}
		for _, n := range names {
			if n != "" && !seen[n] {
				seen[n] = true
				byID[id] = append(byID[id], n)
			}
		}
	}
	for _, name := range opts.Genres {
		// 新 UUID 和旧 40 位 SHA1 都认：旧 ID 是 v1.9.31 前缓存在客户端的。
		add(genreID(name), name)
		add(legacyGenreID(name), name)
	}
	// 旧类型名（Sci-Fi & Fantasy、War & Politics、纪录、动作冒险）已经被
	// 归一化掉，但客户端可能还缓存着它们的旧 ID，映射到归一化后的类型。
	for _, alias := range store.GenreAliasNames() {
		add(legacyGenreID(alias), store.CanonicalGenres([]string{alias})...)
	}

	resolved := 0
	seenGenre := make(map[string]bool, len(q.GenreIDs)+2)
	for _, existing := range q.GenreIDs {
		seenGenre[existing] = true
	}
	for _, id := range ids {
		names := byID[strings.ToLower(strings.TrimSpace(id))]
		if len(names) == 0 {
			continue
		}
		resolved++
		for _, name := range names {
			if !seenGenre[name] {
				seenGenre[name] = true
				q.GenreIDs = append(q.GenreIDs, name)
			}
		}
	}
	if resolved == 0 {
		q.NoResults = true
	}
}

// queryList 合并重复参数和分隔符两种写法。客户端可能发
// genreIds=a,b，也可能发 genreIds=a&genreIds=b。
func queryList(v url.Values, keys ...string) []string {
	out := make([]string, 0, 4)
	seen := make(map[string]bool, 4)
	for _, key := range keys {
		for _, raw := range v[key] {
			for _, p := range splitList(raw) {
				if seen[p] {
					continue
				}
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// splitList 同时接受 Jellyfin 的管道分隔（Genres）和逗号分隔（多数参数）。
func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '|' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseInts(s string) []int {
	parts := splitCSV(s)
	if len(parts) == 0 {
		return nil
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func normalizeTypes(types []string) []string {
	out := make([]string, 0, len(types))
	for _, t := range types {
		switch strings.ToLower(t) {
		case "movie":
			out = append(out, store.TypeMovie)
		case "series":
			out = append(out, store.TypeSeries)
		case "season":
			out = append(out, store.TypeSeason)
		case "episode":
			out = append(out, store.TypeEpisode)
		default:
			out = append(out, t)
		}
	}
	return out
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func collectionType(kind string) string {
	switch kind {
	case "tvshows":
		return "tvshows"
	case "mixed":
		return "mixed"
	default:
		return "movies"
	}
}

// streamDisplayTitle 给客户端音轨/视频轨选择器用的可读标题。
func streamDisplayTitle(st *store.MediaStream) string {
	parts := make([]string, 0, 4)
	switch st.Type {
	case "Audio":
		if st.Title != "" {
			parts = append(parts, st.Title)
		} else if st.Language != "" {
			parts = append(parts, languageLabel(st.Language))
		}
		if st.Codec != "" {
			parts = append(parts, strings.ToUpper(st.Codec))
		}
		if st.ChannelLayout != "" {
			parts = append(parts, st.ChannelLayout)
		} else if st.Channels > 0 {
			parts = append(parts, channelLabel(st.Channels))
		}
	case "Subtitle":
		if st.Title != "" {
			parts = append(parts, st.Title)
		} else if st.Language != "" {
			parts = append(parts, languageLabel(st.Language))
		}
		if st.Codec != "" {
			parts = append(parts, strings.ToUpper(st.Codec))
		}
	default:
		if st.Height >= 2000 {
			parts = append(parts, "4K")
		} else if st.Height >= 1000 {
			parts = append(parts, "1080p")
		} else if st.Height >= 700 {
			parts = append(parts, "720p")
		}
		if dovi := videoDoViTitle(st); dovi != "" {
			// 对齐 Jellyfin 的 DisplayTitle：4K HEVC Dolby Vision Profile 8.1 (HDR10)
			if st.Codec != "" {
				parts = append(parts, strings.ToUpper(st.Codec))
			}
			parts = append(parts, dovi)
		} else {
			if st.VideoRange != "" {
				parts = append(parts, st.VideoRange)
			}
			if st.Codec != "" {
				parts = append(parts, strings.ToUpper(st.Codec))
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// videoColorRange 对齐 Jellyfin MediaStream.GetVideoColorRange：
// 返回 (VideoRange, VideoRangeType)，杜比视界按 profile / 兼容性区分
// DOVI / DOVIWithHDR10 / DOVIWithSDR / DOVIWithHLG / DOVIWithEL 等。
func videoColorRange(st *store.MediaStream) (string, string) {
	r := strings.ToUpper(strings.TrimSpace(st.VideoRange))
	isDV := strings.Contains(r, "DOVI") || r == "DV" || r == "DOLBY VISION"
	if !isDV {
		switch r {
		case "SDR":
			return "SDR", "SDR"
		case "HDR", "HDR10", "HDR10+", "HDR10PLUS":
			if st.Hdr10PlusPresent || r == "HDR10+" || r == "HDR10PLUS" {
				return "HDR", "HDR10Plus"
			}
			return "HDR", "HDR10"
		case "HLG":
			return "HDR", "HLG"
		case "":
			return "", ""
		}
		// 未知值不能原样透传，否则 Kotlin SDK 的枚举反序列化会直接失败。
		return "", ""
	}

	isPq := strings.EqualFold(st.ColorTransfer, "smpte2084")
	isHlg := strings.EqualFold(st.ColorTransfer, "arib-std-b67")
	base := "SDR"
	if isPq || isHlg {
		base = "HDR"
	}

	// 旧探测记录（profile=0）没有 DOVI 配置记录，也没有文件名推断出来的占位轨道；
	// 按母带色彩推断回退类型；无法判断时保持原来的 DOVI。
	prof := st.DvProfile
	if prof <= 0 {
		if prof == 0 && isPq {
			return "HDR", "DOVIWithHDR10"
		}
		if prof == 0 && isHlg {
			return "HDR", "DOVIWithHLG"
		}
		return "HDR", "DOVI"
	}

	compat := st.DvBlSignalCompatibilityID
	var rng, typ string
	switch prof {
	case 5:
		rng, typ = "HDR", "DOVI"
	case 8:
		switch compat {
		case 1:
			rng, typ = "HDR", "DOVIWithHDR10"
		case 4:
			rng, typ = "HDR", "DOVIWithHLG"
		case 2:
			rng, typ = "SDR", "DOVIWithSDR"
		default:
			rng, typ = base, "DOVIInvalid"
		}
	case 7:
		rng, typ = "HDR", "DOVIWithEL"
	case 10:
		switch compat {
		case 0:
			rng, typ = "HDR", "DOVI"
		case 1:
			rng, typ = "HDR", "DOVIWithHDR10"
		case 2:
			rng, typ = "SDR", "DOVIWithSDR"
		case 4:
			rng, typ = "HDR", "DOVIWithHLG"
		default:
			rng, typ = base, "DOVIInvalid"
		}
	default:
		rng, typ = "HDR", "DOVI"
	}

	// 和 Jellyfin 一样校验母带色彩是否和声明的兼容层一致；文件没写色彩信息时跳过。
	expected := ""
	switch typ {
	case "DOVIWithHDR10", "DOVIWithEL":
		expected = "smpte2084"
	case "DOVIWithHLG":
		expected = "arib-std-b67"
	}
	if expected != "" && st.ColorTransfer != "" {
		if !strings.EqualFold(st.ColorTransfer, expected) ||
			(st.ColorSpace != "" && !strings.EqualFold(st.ColorSpace, "bt2020nc")) ||
			(st.ColorPrimaries != "" && !strings.EqualFold(st.ColorPrimaries, "bt2020")) {
			rng, typ = base, "DOVIInvalid"
		}
	}

	if st.Hdr10PlusPresent {
		switch typ {
		case "DOVIWithHDR10":
			rng, typ = "HDR", "DOVIWithHDR10Plus"
		case "DOVIWithEL":
			rng, typ = "HDR", "DOVIWithELHDR10Plus"
		}
	}
	return rng, typ
}

// videoDoViTitle 对齐 Jellyfin 的 VideoDoViTitle，例如 "Dolby Vision Profile 8.1 (HDR10)"。
func videoDoViTitle(st *store.MediaStream) string {
	if st.RpuPresentFlag != 1 || st.BlPresentFlag != 1 {
		return ""
	}
	switch st.DvProfile {
	case 4, 5, 7, 8, 9, 10:
	default:
		return ""
	}
	title := "Dolby Vision Profile " + strconv.Itoa(st.DvProfile)
	compat := st.DvBlSignalCompatibilityID
	if compat > 0 {
		title += "." + strconv.Itoa(compat)
	}
	switch compat {
	case 1, 6:
		return title + " (HDR10)"
	case 2:
		return title + " (SDR)"
	case 4:
		return title + " (HLG)"
	}
	return title
}

// embeddedSubtitleMethod 返回媒体轨道的 DeliveryMethod：
// 内嵌字幕是 Embed，外挂字幕由调用方单独填 External，其余轨道留空。
func embeddedSubtitleMethod(typ string) string {
	if typ == "Subtitle" {
		return "Embed"
	}
	return ""
}

func languageLabel(code string) string {
	switch strings.ToLower(code) {
	case "chi", "zho", "zh", "zh-cn", "zh-hans":
		return "国语"
	case "zh-tw", "zh-hant":
		return "繁中"
	case "yue":
		return "粤语"
	case "jpn", "ja":
		return "日语"
	case "eng", "en":
		return "英语"
	case "kor", "ko":
		return "韩语"
	case "und":
		return "未标注"
	}
	if code == "" {
		return ""
	}
	return strings.ToUpper(code)
}

func channelLabel(ch int) string {
	switch ch {
	case 2:
		return "2.0"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	default:
		return fmt.Sprintf("%dch", ch)
	}
}
