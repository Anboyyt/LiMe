package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"lime/internal/dto"
	"lime/internal/store"
)

// itemCounts 对应 Emby 的 GET /Items/Counts，部分客户端首页/统计会用。
func (h *Handler) itemCounts(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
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

	counts, err := h.db.CountItemsByTypeIn(r.Context(), libIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	total := counts[store.TypeMovie] + counts[store.TypeSeries] +
		counts[store.TypeSeason] + counts[store.TypeEpisode]

	writeJSON(w, http.StatusOK, map[string]any{
		"MovieCount":      counts[store.TypeMovie],
		"SeriesCount":     counts[store.TypeSeries],
		"EpisodeCount":    counts[store.TypeEpisode],
		"ItemCount":       total,
		"ArtistCount":     0,
		"AlbumCount":      0,
		"SongCount":       0,
		"MusicVideoCount": 0,
		"BoxSetCount":     h.boxSetCount(r.Context(), user, libIDs),
		"BookCount":       0,
		"TrailerCount":    0,
		"ProgramCount":    0,
		"GameCount":       0,
	})
}

// filterScope 解析筛选接口的 ParentId：指向媒体库（或库内条目）时只统计该库，
// 不传则沿用用户可见的全部库；父级不存在或不可见返回 ok=false（空结果）。
func (h *Handler) filterScope(r *http.Request, user *store.User, allowed []string, all bool) ([]string, bool) {
	libIDs := allowed
	if all {
		libIDs = nil
	}
	pid := strings.TrimSpace(r.URL.Query().Get("ParentId"))
	if pid == "" {
		return libIDs, true
	}
	if lib, err := h.db.GetLibrary(r.Context(), pid); err == nil {
		if !h.canAccessLibrary(r.Context(), user, lib.ID) {
			return nil, false
		}
		return []string{lib.ID}, true
	}
	if it, err := h.db.GetItem(r.Context(), pid); err == nil {
		if !h.canAccessLibrary(r.Context(), user, it.LibraryID) {
			return nil, false
		}
		return []string{it.LibraryID}, true
	}
	return nil, false
}

// itemFilters 给客户端的筛选面板提供类型和年份。
func (h *Handler) itemFilters(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	libIDs, ok := h.filterScope(r, user, allowed, all)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"Genres":          []string{},
			"Tags":            []string{},
			"OfficialRatings": []string{},
			"Years":           []int{},
		})
		return
	}
	opts, err := h.filterOptionsFor(libIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Genres":          opts.Genres,
		"Tags":            []string{},
		"OfficialRatings": opts.OfficialRatings,
		"Years":           opts.Years,
	})
}

// genreID 生成类型条目的稳定 ID。客户端拿 /Genres 或 /Items/Filters2
// 返回的 Id 再请求 /Items?GenreIds=... 时，靠它反查类型名。
// 输出用 UUID 形式：Jellyfin 的 NameGuidPair.Id 声明为 uuid，部分官方
// 客户端会按 UUID 解析，纯 40 位 SHA1 会解析失败。
func genreID(name string) string {
	sum := sha1.Sum([]byte("genre:" + name))
	sum[6] = (sum[6] & 0x0f) | 0x50 // version 5
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return hex.EncodeToString(sum[0:4]) + "-" +
		hex.EncodeToString(sum[4:6]) + "-" +
		hex.EncodeToString(sum[6:8]) + "-" +
		hex.EncodeToString(sum[8:10]) + "-" +
		hex.EncodeToString(sum[10:16])
}

// legacyGenreID 是 v1.9.31 之前 /Genres 返回的 40 位 SHA1。
// 客户端会把类型 ID 缓存到本地，升级后仍可能拿旧 ID 来筛选；解析时
// 同时认旧 ID，避免筛选页突然变空。
func legacyGenreID(name string) string {
	sum := sha1.Sum([]byte("genre:" + name))
	return hex.EncodeToString(sum[:])
}

type nameIDPair struct {
	Name string `json:"Name"`
	Id   string `json:"Id"`
}

type nameValuePair struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

// itemFilters2 实现 Jellyfin 的新版筛选接口。老版 /Items/Filters 返回
// 字符串数组，新版返回 {Id, Name}，jellyfin-web 用它生成 GenreIds。
func (h *Handler) itemFilters2(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	libIDs, ok := h.filterScope(r, user, allowed, all)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"Genres":            []nameIDPair{},
			"Tags":              []string{},
			"AudioLanguages":    []nameValuePair{},
			"SubtitleLanguages": []nameValuePair{},
		})
		return
	}
	opts, err := h.filterOptionsFor(libIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	genres := make([]nameIDPair, 0, len(opts.Genres))
	for _, name := range opts.Genres {
		genres = append(genres, nameIDPair{Name: name, Id: genreID(name)})
	}
	// 语言筛选：从已探测的 media_streams 聚合，别再返回空列表。
	audioLangs, subLangs, langErr := h.db.MediaStreamLanguages(r.Context(), libIDs)
	if langErr != nil {
		h.log.Warn("load stream languages", "err", langErr)
	}
	pairs := func(langs []string) []nameValuePair {
		out := make([]nameValuePair, 0, len(langs))
		for _, l := range langs {
			out = append(out, nameValuePair{Name: languageLabel(l), Value: l})
		}
		return out
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Genres":            genres,
		"Tags":              []string{},
		"AudioLanguages":    pairs(audioLangs),
		"SubtitleLanguages": pairs(subLangs),
	})
}

// genres 返回类型列表，部分客户端会单独请求。
func (h *Handler) genres(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	libIDs, ok := h.filterScope(r, user, allowed, all)
	if !ok {
		writeJSON(w, http.StatusOK, dto.QueryResult{
			Items:            []*dto.BaseItemDto{},
			TotalRecordCount: 0,
		})
		return
	}
	opts, err := h.filterOptionsFor(libIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	names := opts.Genres
	items := make([]*dto.BaseItemDto, 0, len(names))
	for _, name := range names {
		items = append(items, &dto.BaseItemDto{
			Name:              name,
			ServerId:          h.serverID,
			Id:                genreID(name),
			Type:              "Genre",
			IsFolder:          true,
			ImageTags:         map[string]string{},
			BackdropImageTags: []string{},
			ImageBlurHashes:   map[string]any{},
			Genres:            []string{},
			People:            []dto.PersonDto{},
		})
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            items,
		TotalRecordCount: len(items),
	})
}

// similarItems 返回同类型的相似条目（电影推电影、剧集推剧集），
// 打分见 store.SimilarItems；客户端详情页和原生 UI 的「相似推荐」都用它。
func (h *Handler) similarItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("itemId")
	// SimilarItems 内部会按 id 取目标条目；不存在时直接返回 ErrNotFound，
	// 这里不再先 GetItem 一次，避免重复查库。
	items, err := h.db.SimilarItems(r.Context(), id, atoiDefault(r.URL.Query().Get("Limit"), 12))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		h.log.Error("similar items", "item", id, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	items = filterByRating(user, items)
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, items, parseItemFields(r)),
		TotalRecordCount: len(items),
		StartIndex:       0,
	})
}

// serverDomains 是 Emby 客户端会探测的扩展信息，返回空数组即可。
func (h *Handler) serverDomains(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []string{})
}

// userImage 没有用户头像，统一返回 LiMe logo。
// 图片请求可能不带 token（浏览器 img / 客户端图片加载），所以不强制鉴权。
func (h *Handler) userImage(w http.ResponseWriter, r *http.Request) {
	servePNG(w, logoPNG)
}

func (h *Handler) studios(w http.ResponseWriter, r *http.Request) {
	h.emptyQuery(w, r)
}

func (h *Handler) emptyQuery(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            []*dto.BaseItemDto{},
		TotalRecordCount: 0,
	})
}

// mediaSegments 返回条目的片头/片尾片段。
// Jellyfin 10.10 的 GET /MediaSegments/{itemId} 返回 QueryResult<MediaSegmentDto>。
func (h *Handler) mediaSegments(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	itemID := r.PathValue("itemId")
	types := parseSegmentTypes(r)
	it, ierr := h.db.GetItem(r.Context(), itemID)
	segs, err := h.db.MediaSegmentsForItem(r.Context(), itemID, types)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load media segments failed")
		return
	}
	// 缓存未命中且还没分析过时，短暂等待一次外部片头片尾库查询，
	// 让第一次播放也能拿到跳过标记；超时由后台继续完成并落库。
	// 外部库慢或故障时不能把起播拖到 2.5 秒，同步等待只留 800ms；
	// 连续失败进入全局退避后 EnsureExternalSegments 会立即返回。
	if len(segs) == 0 && ierr == nil && it != nil &&
		(it.Type == store.TypeEpisode || it.Type == store.TypeMovie) && h.prober != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 800*time.Millisecond)
		h.prober.EnsureExternalSegments(ctx, itemID)
		cancel()
		segs, err = h.db.MediaSegmentsForItem(r.Context(), itemID, types)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load media segments failed")
			return
		}
	}
	if ierr == nil && it != nil {
		segs = applySegmentRule(it.ID, segs, h.segmentRule(it.LibraryID), it.RunTimeTicks)
		h.prefetchExternalForItem(it)
	}
	items := make([]dto.MediaSegmentDto, 0, len(segs))
	for _, s := range segs {
		items = append(items, dto.MediaSegmentDto{
			Id:         s.ID,
			ItemId:     s.ItemID,
			Type:       s.Type,
			StartTicks: s.StartTicks,
			EndTicks:   s.EndTicks,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Items":            items,
		"TotalRecordCount": len(items),
	})
}

// webSetSegments 手动标记某个条目的片头片尾。手动标记优先于自动章节/指纹。
func (h *Handler) webSetSegments(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	var p struct {
		ItemId   string                `json:"ItemId"`
		Segments []dto.MediaSegmentDto `json:"Segments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	itemID := strings.TrimSpace(p.ItemId)
	if itemID == "" {
		writeError(w, http.StatusBadRequest, "ItemId is required")
		return
	}
	segs := make([]store.MediaSegment, 0, len(p.Segments))
	for _, s := range p.Segments {
		typ := s.Type
		switch typ {
		case store.SegmentIntro, store.SegmentOutro, store.SegmentRecap,
			store.SegmentPreview, store.SegmentCommercial:
		default:
			writeError(w, http.StatusBadRequest, "invalid segment type: "+typ)
			return
		}
		if s.StartTicks < 0 || s.EndTicks <= s.StartTicks ||
			s.EndTicks-s.StartTicks > 6*3600*10_000_000 {
			writeError(w, http.StatusBadRequest, "invalid segment ticks")
			return
		}
		segs = append(segs, store.MediaSegment{
			ItemID:     itemID,
			Type:       typ,
			StartTicks: s.StartTicks,
			EndTicks:   s.EndTicks,
		})
	}
	if err := h.db.SetManualSegments(r.Context(), itemID, segs); err != nil {
		writeError(w, http.StatusInternalServerError, "save segments failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"Items": len(segs)})
}

// webSegmentsScan 手动触发片头片尾提取：带 seriesId 补整部剧，否则按设置范围补一批。
func (h *Handler) webSegmentsScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.prober == nil || !h.prober.Enabled() {
		writeError(w, http.StatusConflict, "片源探测未启用")
		return
	}
	if !h.segmentExtractEnabled() {
		writeError(w, http.StatusConflict, "片头片尾提取未开启，请先在概览「后台任务」开启")
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	v := r.URL.Query()
	var n int
	switch {
	case len(splitCSV(v.Get("itemIds"))) > 0:
		// 定点补齐：只扫指定条目，用于实时监控漏掉或手动补扫。
		n = h.prober.WarmIngestedItems(splitCSV(v.Get("itemIds")))
	case strings.TrimSpace(v.Get("seriesId")) != "":
		n = h.prober.QueueSeriesSegments(strings.TrimSpace(v.Get("seriesId")), limit)
	default:
		n = h.prober.QueueSegmentBackfill(limit)
	}
	writeJSON(w, http.StatusOK, map[string]any{"Queued": n})
}

// parseSegmentTypes 兼容两种写法：?includeSegmentTypes=Intro&includeSegmentTypes=Outro
// 和 ?includeSegmentTypes=Intro,Outro。
func parseSegmentTypes(r *http.Request) []string {
	var out []string
	for _, v := range r.URL.Query()["includeSegmentTypes"] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// emptyItemList 用于 LocalTrailers / SpecialFeatures 这类可选列表。
func (h *Handler) emptyItemList(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, []*dto.BaseItemDto{})
}

// updateItem 目前不支持编辑元数据；返回 204，避免客户端因 405 报错。
func (h *Handler) updateItem(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// danmuRaw 是部分第三方客户端请求的弹幕插件接口，返回空数组。
func (h *Handler) danmuRaw(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []any{})
}

// displayPreferences 客户端会保存排序/视图偏好；LiMe 不做持久化。
func (h *Handler) displayPreferences(w http.ResponseWriter, r *http.Request) {
	// Infuse 会在 Views 之后解析这个对象；字段太少时部分版本会直接停止
	// 后续请求。这里返回 Jellyfin DisplayPreferencesDto 的完整默认壳。
	client := r.URL.Query().Get("client")
	if client == "" {
		client = "emby"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Id":       r.PathValue("displayPreferencesId"),
		"ViewType": "",
		// SortBy 在 Jellyfin 的 DisplayPreferencesDto 里是字符串，
		// 不是数组；Infuse 会按 String 解码，类型不匹配会直接中断连接。
		"SortBy":             "SortName",
		"IndexBy":            "",
		"RememberIndexing":   false,
		"PrimaryImageHeight": 250,
		"PrimaryImageWidth":  250,
		"CustomPrefs":        map[string]string{},
		"ScrollDirection":    "Horizontal",
		"ShowBackdrop":       true,
		"RememberSorting":    false,
		"SortOrder":          "Ascending",
		"ShowSidebar":        false,
		"Client":             client,
	})
}

func (h *Handler) saveDisplayPreferences(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) systemPing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(productName(r)))
}

func (h *Handler) plugins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []any{})
}

// packages / repositories 是 Infuse 在 Infuse-Library 模式下探测
// InfuseSync 插件用的。LiMe 不提供插件商店，返回空列表而不是 404。
func (h *Handler) packages(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []any{})
}

func (h *Handler) repositories(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, []any{})
}

func (h *Handler) devices(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Items":            []any{},
		"TotalRecordCount": 0,
	})
}

// themeMedia 返回空的主题曲/主题视频结构。
func (h *Handler) themeMedia(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	empty := dto.QueryResult{Items: []*dto.BaseItemDto{}, TotalRecordCount: 0}
	writeJSON(w, http.StatusOK, map[string]any{
		"ThemeVideosResult":     empty,
		"ThemeSongsResult":      empty,
		"SoundtrackSongsResult": empty,
	})
}

// webSegmentsReset 清掉条目的片段和分析状态后立即重新排队。
// 用于「手动标记过空结果」「换了 OP/ED 想重跑」这类场景。
func (h *Handler) webSegmentsReset(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	itemID := strings.TrimSpace(r.URL.Query().Get("itemId"))
	if itemID == "" {
		writeError(w, http.StatusBadRequest, "itemId is required")
		return
	}
	if err := h.db.ResetSegmentAnalysis(r.Context(), itemID); err != nil {
		writeError(w, http.StatusInternalServerError, "reset segments failed")
		return
	}
	queued := h.prober.WarmIngestedItems([]string{itemID})
	h.prober.PrefetchExternalItem(itemID)
	writeJSON(w, http.StatusOK, map[string]any{"Reset": true, "Queued": queued})
}

// webFingerprintSeason 手动触发某一季的音频指纹分析（异步，几分钟）。
func (h *Handler) webFingerprintSeason(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if h.prober == nil || !h.prober.Enabled() {
		writeError(w, http.StatusConflict, "片源探测未启用")
		return
	}
	if !h.segmentExtractEnabled() {
		writeError(w, http.StatusConflict, "片头片尾提取未开启，请先在概览「后台任务」开启")
		return
	}
	seriesID := strings.TrimSpace(r.URL.Query().Get("seriesId"))
	season := atoiDefault(r.URL.Query().Get("season"), 0)
	if seriesID == "" || season <= 0 {
		writeError(w, http.StatusBadRequest, "seriesId and season are required")
		return
	}
	started := h.prober.StartSeasonFingerprint(seriesID, season)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"Started": started,
		"Running": h.prober.FingerprintRunning(),
	})
}

// webFingerprintBackfill 手动触发「整季没有片头片尾」的收藏/在追剧回填。
// 后台一次只跑一季；limit 只是候选扫描数量，不是并发数。
func (h *Handler) webFingerprintBackfill(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if h.prober == nil || !h.prober.Enabled() {
		writeError(w, http.StatusConflict, "片源探测未启用")
		return
	}
	if !h.segmentExtractEnabled() {
		writeError(w, http.StatusConflict, "片头片尾提取未开启，请先在概览「后台任务」开启")
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 1)
	started := h.prober.WarmMissingFingerprints(limit)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"Started": started,
		"Running": h.prober.FingerprintRunning(),
	})
}
