package api

import (
	"io/fs"
	"net/http"

	"lime/internal/webui"
)

// versionedCache 让带 ?v= 的静态资源长缓存，入口页仍然每次回源校验。
// 发版改 JS/CSS 时记得同步改 index.html 里的 v 值。
func versionedCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) routes(appFS fs.FS) http.Handler {
	mux := http.NewServeMux()

	// 媒体界面：/app/ 下是静态资源，/ 返回入口页
	mux.Handle("GET /app/", versionedCache(http.StripPrefix("/app/", http.FileServerFS(appFS))))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, appFS, "index.html")
	})

	// 健康检查
	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("GET /health/deep", h.deepHealth)

	// Home Screen Sections 插件兼容（Flow 等客户端用于首页沉浸式推荐）
	mux.HandleFunc("GET /HomeScreen/Meta", h.homeScreenMeta)
	mux.HandleFunc("GET /HomeScreen/Sections", h.homeScreenSections)
	mux.HandleFunc("GET /HomeScreen/Section/{sectionType}", h.homeScreenSection)

	// 运维面板：内嵌静态页 + 几个只读接口。
	// 入口 HTML 仍然 no-cache；带 ?v= 的 JS/CSS 可以长缓存，靠版本号换新。
	mux.Handle("GET /web/", versionedCache(http.StripPrefix("/web/", http.FileServerFS(webui.OpsFS))))
	mux.HandleFunc("GET /web", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/web/", http.StatusFound)
	})
	mux.HandleFunc("GET /web/api/stats", h.webStatsHandler)
	// 好玩包：抽片机、追剧日历、观影报告、AI 找片、分享卡片、一起看、PWA。
	mux.HandleFunc("GET /web/api/random", h.webRandom)
	mux.HandleFunc("GET /web/api/calendar", h.webCalendar)
	mux.HandleFunc("GET /web/api/calendar.ics", h.webCalendarICS)
	mux.HandleFunc("GET /web/api/report", h.webWatchReport)
	mux.HandleFunc("POST /web/api/ai/search", h.webAISearch)
	mux.HandleFunc("POST /web/api/share/{itemId}", h.webShare)
	mux.HandleFunc("GET /web/api/together/rooms/{code}", h.webTogetherRoom)
	mux.HandleFunc("POST /web/api/together/rooms", h.webTogetherRooms)
	mux.HandleFunc("GET /web/api/together/ws", h.togetherSocket)
	mux.HandleFunc("GET /share/{itemId}", h.sharePage)
	mux.HandleFunc("GET /manifest.webmanifest", h.pwaManifest)
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		h.serviceWorker(appFS, w, r)
	})
	mux.HandleFunc("GET /web/api/featured", h.webFeatured)
	mux.HandleFunc("GET /web/api/logs", h.webLogs)
	mux.HandleFunc("GET /web/api/logs/export", h.webLogsExport)
	mux.HandleFunc("POST /web/api/logs/debug", h.webLogsDebug)
	mux.HandleFunc("DELETE /web/api/logs/debug", h.webLogsDebugOff)
	mux.HandleFunc("GET /web/api/segments/libraries", h.webSegmentLibraries)
	mux.HandleFunc("PUT /web/api/segments/libraries/{libraryId}", h.webSaveSegmentLibrary)
	mux.HandleFunc("DELETE /web/api/segments/libraries/{libraryId}", h.webDeleteSegmentLibrary)
	mux.HandleFunc("POST /web/api/segments/scan", h.webSegmentsScan)
	mux.HandleFunc("POST /web/api/segments", h.webSetSegments)
	mux.HandleFunc("POST /web/api/segments/reset", h.webSegmentsReset)
	mux.HandleFunc("POST /web/api/segments/fingerprint", h.webFingerprintSeason)
	mux.HandleFunc("POST /web/api/segments/fingerprint/backfill", h.webFingerprintBackfill)
	mux.HandleFunc("GET /web/api/segments/series", h.webSegmentSeriesSearch)
	mux.HandleFunc("GET /web/api/segments/targets", h.webSegmentTargets)
	mux.HandleFunc("POST /web/api/segments/targets", h.webSegmentTargets)
	mux.HandleFunc("GET /web/api/libraries", h.webLibraries)
	mux.HandleFunc("POST /web/api/libraries", h.webLibraries)
	mux.HandleFunc("GET /web/api/browse", h.webBrowseDirs)
	mux.HandleFunc("GET /web/api/library-roots", h.webLibraryRoots)
	mux.HandleFunc("PUT /web/api/libraries/{id}", h.webLibraryByID)
	mux.HandleFunc("DELETE /web/api/libraries/{id}", h.webLibraryByID)
	mux.HandleFunc("POST /web/api/libraries/{id}/scan", h.webLibraryScan)
	mux.HandleFunc("PUT /web/api/libraries/{id}/settings", h.webLibrarySettings)
	mux.HandleFunc("POST /web/api/libraries/{id}/posters/refresh", h.webLibraryPosterRefresh)
	mux.HandleFunc("POST /web/api/libraries/{id}/scrape", h.webLibraryRescrape)
	mux.HandleFunc("POST /web/api/libraries/{id}/move", h.webLibraryMove)
	mux.HandleFunc("POST /web/api/libraries/reorder", h.webLibraryReorder)
	mux.HandleFunc("GET /web/api/users/{userId}/libraries", h.userLibraries)
	mux.HandleFunc("PUT /web/api/users/{userId}/libraries", h.userLibraries)
	mux.HandleFunc("GET /web/api/users", h.webUsers)
	mux.HandleFunc("POST /web/api/users/{userId}/passwordless", h.setUserPasswordless)
	mux.HandleFunc("GET /web/api/source-preference", h.webSourcePreference)
	mux.HandleFunc("PUT /web/api/source-preference", h.webSourcePreference)
	mux.HandleFunc("GET /web/api/source-name-format", h.webSourceNameFormat)
	mux.HandleFunc("PUT /web/api/source-name-format", h.webSourceNameFormat)
	mux.HandleFunc("DELETE /web/api/items/{itemId}", h.webItemDelete)
	mux.HandleFunc("GET /web/api/sessions", h.webSessions)
	mux.HandleFunc("DELETE /web/api/sessions/{id}", h.webSessionDelete)
	mux.HandleFunc("GET /web/api/login-log", h.webLoginLog)
	mux.HandleFunc("GET /web/api/users/{userId}/devices", h.webUserDevices)
	mux.HandleFunc("DELETE /web/api/users/{userId}/devices/{deviceId}", h.webUserDeviceDelete)
	// 必须带方法：无方法的整段路径会和静态文件兜底 "GET /" 冲突。
	mux.HandleFunc("GET /web/api/access-control", h.webAccessControl)
	mux.HandleFunc("PUT /web/api/access-control", h.webAccessControl)
	mux.HandleFunc("POST /web/api/access-control/geoip", h.webGeoIPDownload)
	mux.HandleFunc("POST /web/api/same-stream/probe", h.webSameStreamProbe)
	mux.HandleFunc("POST /web/api/same-stream/probe-host", h.webSameStreamProbeHost)
	mux.HandleFunc("GET /web/api/update-check", h.webUpdateCheck)
	mux.HandleFunc("GET /web/api/settings", h.webSettings)
	mux.HandleFunc("PUT /web/api/settings", h.webSettings)
	mux.HandleFunc("GET /web/api/collections", h.webCollections)
	mux.HandleFunc("POST /web/api/collections", h.webCollections)
	mux.HandleFunc("GET /web/api/collections/{id}", h.webCollectionByID)
	mux.HandleFunc("PUT /web/api/collections/{id}", h.webCollectionByID)
	mux.HandleFunc("DELETE /web/api/collections/{id}", h.webCollectionByID)
	// 非管理员 WebUI 读取只读展示配置（目前只有剧集默认视图）。
	mux.HandleFunc("GET /web/api/ui-config", h.webUIConfig)
	mux.HandleFunc("POST /web/api/backup", h.webBackup)
	mux.HandleFunc("GET /web/api/play-target", h.webPlayTarget)
	mux.HandleFunc("POST /web/api/play-target", h.webPlayTarget)
	mux.HandleFunc("GET /web/api/playlist.m3u", h.webPlaylist)
	mux.HandleFunc("GET /web/api/library-covers", h.webLibraryCovers)
	mux.HandleFunc("POST /web/api/library-covers", h.webLibraryCovers)
	mux.HandleFunc("GET /web/api/images/backdrops", h.webBackdrops)
	mux.HandleFunc("POST /web/api/images/backdrops", h.webBackdrops)
	mux.HandleFunc("GET /web/api/artwork/backfill", h.webArtworkBackfill)
	mux.HandleFunc("POST /web/api/artwork/backfill", h.webArtworkBackfill)
	mux.HandleFunc("GET /web/api/images/posters", h.webPosters)
	mux.HandleFunc("POST /web/api/images/posters", h.webPosters)
	// 电影/剧集自定义封面：状态、恢复默认、已自定义列表（上传走标准 Images 写回接口）。
	mux.HandleFunc("GET /web/api/covers", h.webCoversList)
	mux.HandleFunc("GET /web/api/covers/{itemId}", h.webCoverState)
	mux.HandleFunc("POST /web/api/covers/{itemId}/reset", h.webCoverReset)
	mux.HandleFunc("GET /web/api/images/stills", h.webStills)
	mux.HandleFunc("POST /web/api/images/stills", h.webStills)
	mux.HandleFunc("DELETE /web/api/images/stills", h.webStills)
	mux.HandleFunc("GET /web/api/identify/search", h.webIdentify)
	mux.HandleFunc("POST /web/api/identify", h.webIdentify)
	mux.HandleFunc("GET /web/api/scrape/failures", h.webScrapeFailures)
	mux.HandleFunc("GET /web/api/attention", h.webAttention)
	mux.HandleFunc("POST /web/api/attention/retry", h.webAttentionRetry)
	mux.HandleFunc("GET /web/api/tasks/history", h.webTaskHistory)
	mux.HandleFunc("GET /web/api/tasks/active", h.webTasksActive)
	mux.HandleFunc("POST /web/api/tasks/action", h.webTaskAction)
	mux.HandleFunc("GET /web/api/storage", h.webStorage)
	mux.HandleFunc("POST /web/api/storage", h.webStorage)
	mux.HandleFunc("GET /web/api/scan", h.webScan)
	mux.HandleFunc("POST /web/api/scan", h.webScan)
	mux.HandleFunc("GET /web/api/scrape", h.webScrape)
	mux.HandleFunc("POST /web/api/scrape", h.webScrape)
	mux.HandleFunc("GET /web/api/scrape/retry-failed", h.webScrapeRetry)
	mux.HandleFunc("POST /web/api/scrape/retry-failed", h.webScrapeRetry)
	mux.HandleFunc("GET /web/api/playback-history", h.webPlaybackHistory)
	mux.HandleFunc("DELETE /web/api/playback-history", h.webPlaybackHistoryDelete)
	mux.HandleFunc("DELETE /web/api/playback-history/{id}", h.webPlaybackHistoryDelete)
	mux.HandleFunc("GET /web/api/stalls", h.webStalls)
	mux.HandleFunc("POST /web/api/notify/test", h.webNotifyTest)
	mux.HandleFunc("POST /web/api/notify/ingest-test", h.webIngestNotifyTest)
	mux.HandleFunc("POST /web/api/notify/webhook-test", h.webhookTest)
	mux.HandleFunc("POST /web/api/webhook/rotate", h.webhookRotate)
	// Jellyfin / Emby 客户端的 WebSocket（官方客户端也会连），保持握手可用
	mux.HandleFunc("GET /socket", h.socket)
	// Emby 插件（Kodi 等）连的是 /embywebsocket；没有这条路由会反复 404 轮询。
	mux.HandleFunc("GET /embywebsocket", h.socket)

	// 系统信息
	mux.HandleFunc("GET /System/Info/Public", h.publicSystemInfo)
	mux.HandleFunc("GET /System/Info", h.systemInfo)
	mux.HandleFunc("GET /System/Configuration", h.systemConfiguration)
	mux.HandleFunc("GET /System/Configuration/public", h.systemConfigurationPublic)
	mux.HandleFunc("GET /System/Configuration/{key}", h.systemConfigurationByKey)
	mux.HandleFunc("GET /System/Ext/ServerDomains", h.serverDomains)
	mux.HandleFunc("GET /System/Ping", h.systemPing)
	mux.HandleFunc("GET /Plugins", h.plugins)
	mux.HandleFunc("GET /Packages", h.packages)
	mux.HandleFunc("GET /Repositories", h.repositories)
	mux.HandleFunc("GET /Devices", h.devices)
	mux.HandleFunc("GET /DisplayPreferences/{displayPreferencesId}", h.displayPreferences)
	mux.HandleFunc("POST /DisplayPreferences/{displayPreferencesId}", h.saveDisplayPreferences)

	// 品牌
	mux.HandleFunc("GET /Branding/Configuration", h.brandingConfiguration)
	mux.HandleFunc("GET /Branding/Splashscreen", h.brandingSplash)
	// 注意大小写：canonicalAPIPath 会把首段 branding 规范成 Branding，
	// 注册成小写永远匹配不到，表现为 404。
	mux.HandleFunc("GET /Branding/logo.png", h.brandingLogo)
	mux.HandleFunc("GET /Branding/brand-icon.png", h.brandingIcon)
	mux.HandleFunc("GET /Branding/brand-wordmark.png", h.brandingWordmark)
	mux.HandleFunc("GET /favicon.ico", h.favicon)
	mux.HandleFunc("GET /api/danmu/{itemId}/raw", h.danmuRaw)
	// 外部入库回调：token 鉴权，不需要 Jellyfin 登录态。
	mux.HandleFunc("POST /api/webhook/ingest", h.webhookIngest)

	// 认证
	mux.HandleFunc("POST /Users/AuthenticateByName", h.authenticateByName)
	mux.HandleFunc("GET /QuickConnect/Enabled", h.quickConnectEnabled)

	// 用户
	mux.HandleFunc("GET /Users/Public", h.publicUsers)
	mux.HandleFunc("GET /Users/Me", h.getCurrentUser)
	mux.HandleFunc("GET /Users", h.listUsers)
	mux.HandleFunc("GET /Users/{userId}", h.getUser)
	mux.HandleFunc("POST /Users/{userId}", h.updateUser)
	mux.HandleFunc("POST /Users/New", h.createUser)
	mux.HandleFunc("DELETE /Users/{userId}", h.deleteUser)
	mux.HandleFunc("POST /Users/{userId}/Password", h.updatePassword)
	mux.HandleFunc("POST /Users/{userId}/Policy", h.updateUserPolicy)
	mux.HandleFunc("GET /Users/{userId}/Images/{imageType}", h.userImage)
	mux.HandleFunc("GET /Users/{userId}/Images/{imageType}/{rest...}", h.userImage)
	mux.HandleFunc("POST /Sessions/Logout", h.logout)

	// API Key（Jellyfin 旧版接口，第三方客户端/脚本用）
	mux.HandleFunc("GET /Auth/Keys", h.apiKeys)
	mux.HandleFunc("POST /Auth/Keys", h.apiKeys)
	mux.HandleFunc("DELETE /Auth/Keys/{key}", h.apiKeys)
	mux.HandleFunc("POST /web/api/api-keys", h.webAPICreate)

	// 观看状态：标记已看 / 取消已看 / 收藏
	mux.HandleFunc("POST /Users/{userId}/PlayedItems/{itemId}", h.setPlayed)
	mux.HandleFunc("DELETE /Users/{userId}/PlayedItems/{itemId}", h.setPlayed)
	mux.HandleFunc("GET /Users/{userId}/FavoriteItems", h.favoriteItems)
	mux.HandleFunc("POST /Users/{userId}/FavoriteItems/{itemId}", h.setFavorite)
	mux.HandleFunc("DELETE /Users/{userId}/FavoriteItems/{itemId}", h.setFavorite)
	mux.HandleFunc("POST /UserPlayedItems/{itemId}", h.setPlayed)
	mux.HandleFunc("DELETE /UserPlayedItems/{itemId}", h.setPlayed)
	mux.HandleFunc("POST /UserFavoriteItems/{itemId}", h.setFavorite)
	mux.HandleFunc("DELETE /UserFavoriteItems/{itemId}", h.setFavorite)
	mux.HandleFunc("GET /UserItems/{itemId}/UserData", h.getItemUserData)
	mux.HandleFunc("POST /UserItems/{itemId}/UserData", h.updateItemUserData)

	// 媒体库视图
	mux.HandleFunc("GET /Users/{userId}/Views", h.userViews)
	mux.HandleFunc("GET /Users/{userId}/GroupingOptions", h.userViewGroupingOptions)
	// Infuse 8.x / Jellyfin 新客户端使用不带 userId 路径的新接口。
	mux.HandleFunc("GET /UserViews", h.userViews)
	mux.HandleFunc("GET /UserViews/GroupingOptions", h.userViewGroupingOptions)
	mux.HandleFunc("GET /Users/{userId}/Items", h.queryItems)
	// Infuse 会请求 /Users/{id}/Items/（末尾斜杠）作为根列表。
	mux.HandleFunc("GET /Users/{userId}/Items/", h.queryItems)
	mux.HandleFunc("GET /Users/{userId}/Items/Latest", h.latestItems)
	mux.HandleFunc("GET /Users/{userId}/Items/Resume", h.resumeItems)
	// 「移除观看记录」：SenPlayer/VidHub/Hills/Filmly/Yamby 都发这个。
	mux.HandleFunc("POST /Users/{userId}/Items/{itemId}/HideFromResume", h.setHideFromResume)
	mux.HandleFunc("DELETE /Users/{userId}/Items/{itemId}/HideFromResume", h.setHideFromResume)
	mux.HandleFunc("GET /Items/Latest", h.latestItems)
	mux.HandleFunc("GET /Items/Resume", h.resumeItems)
	mux.HandleFunc("GET /UserItems/Resume", h.resumeItems)
	mux.HandleFunc("GET /Users/{userId}/Items/{itemId}", h.getItem)
	mux.HandleFunc("POST /Library/Refresh", h.refreshLibrary)
	mux.HandleFunc("POST /Library/Media/Updated", h.mediaUpdated)
	mux.HandleFunc("POST /Items/{itemId}/Refresh", h.itemRefresh)
	mux.HandleFunc("GET /Library/VirtualFolders", h.virtualFolders)
	mux.HandleFunc("GET /Library/VirtualFolders/Query", h.virtualFoldersQuery)
	mux.HandleFunc("GET /Library/SelectableMediaFolders", h.selectableMediaFolders)
	mux.HandleFunc("GET /Library/MediaFolders", h.userViews)

	// 条目
	mux.HandleFunc("GET /Items", h.queryItems)
	mux.HandleFunc("GET /Items/Counts", h.itemCounts)
	mux.HandleFunc("GET /Items/Filters", h.itemFilters)
	mux.HandleFunc("GET /Items/Filters2", h.itemFilters2)
	mux.HandleFunc("GET /Genres", h.genres)
	mux.HandleFunc("GET /Persons", h.persons)
	mux.HandleFunc("GET /Persons/{name}", h.personByName)
	mux.HandleFunc("GET /Persons/{name}/Images/{imageType}", h.personImage)
	mux.HandleFunc("GET /Persons/{name}/Images/{imageType}/{rest...}", h.personImage)
	mux.HandleFunc("POST /Persons/{name}/Images/{imageType}", h.uploadPersonImage)
	mux.HandleFunc("PUT /Persons/{name}/Images/{imageType}", h.uploadPersonImage)
	// Emby 客户端的演员接口叫 /People（VidHub、SenPlayer 搜演员会打这里，
	// /emby/People 由前缀剥离后落到同一条路由）。
	mux.HandleFunc("GET /People", h.persons)
	mux.HandleFunc("GET /People/{name}", h.personByName)
	mux.HandleFunc("GET /People/{name}/Images/{imageType}", h.personImage)
	mux.HandleFunc("GET /People/{name}/Images/{imageType}/{rest...}", h.personImage)
	// 搜索联想 + 人物搜索：VidHub/SenPlayer（Emby 模式）和 Android TV 都依赖。
	// /emby/Search/Hints 同样由前缀剥离后落到这里。
	mux.HandleFunc("GET /Search/Hints", h.searchHints)
	mux.HandleFunc("GET /Studios", h.studios)
	mux.HandleFunc("GET /MediaSegments/{itemId}", h.mediaSegments)
	mux.HandleFunc("GET /Items/{itemId}/Similar", h.similarItems)
	mux.HandleFunc("GET /Items/{itemId}/LocalTrailers", h.emptyItemList)
	mux.HandleFunc("GET /Items/{itemId}/SpecialFeatures", h.emptyItemList)
	mux.HandleFunc("GET /Items/{itemId}/Ancestors", h.emptyItemList)
	mux.HandleFunc("GET /Items/{itemId}/ThemeMedia", h.themeMedia)
	mux.HandleFunc("GET /Items/{itemId}/ThemeSongs", h.emptyQuery)
	mux.HandleFunc("GET /Items/{itemId}/ThemeVideos", h.emptyQuery)
	mux.HandleFunc("GET /Items/{itemId}/CriticReviews", h.emptyQuery)
	// Jellyfin 12.0 新增「Included In」：条目属于哪些合集（BoxSet）。
	// 没有合集/条目不存在时也回 QueryResult JSON；不注册会落到 Go 默认的
	// text/plain 404，jellyfin-sdk-kotlin 解析失败后只报 Deserialization failed。
	mux.HandleFunc("GET /Items/{itemId}/Collections", h.itemCollections)
	// 合集写接口（jellyfin-web / 第三方客户端建合集）：只操作手动合集。
	mux.HandleFunc("POST /Collections", h.createCollection)
	mux.HandleFunc("POST /Collections/{collectionId}/Items", h.collectionItemsWrite)
	mux.HandleFunc("DELETE /Collections/{collectionId}/Items", h.collectionItemsWrite)
	mux.HandleFunc("GET /Movies/{itemId}/Similar", h.similarItems)
	mux.HandleFunc("GET /Shows/{itemId}/Similar", h.similarItems)
	mux.HandleFunc("GET /Trailers/{itemId}/Similar", h.similarItems)
	mux.HandleFunc("POST /Items/{itemId}", h.updateItem)
	mux.HandleFunc("GET /Items/{itemId}", h.getItem)
	// 客户端离线下载/缓存。STRM 没有本地文件，默认 302 到 CDN；
	// 不跟 302 的下载器可把 LIME_DOWNLOAD_MODE 设为 proxy。
	mux.HandleFunc("GET /Items/{itemId}/Download", h.downloadItem)
	mux.HandleFunc("GET /Items/{itemId}/File", h.downloadItem)
	// 部分客户端会把动作段写成小写。
	mux.HandleFunc("GET /Items/{itemId}/download", h.downloadItem)
	mux.HandleFunc("GET /Items/{itemId}/file", h.downloadItem)
	mux.HandleFunc("GET /Items/{itemId}/Images/{imageType}", h.itemImage)
	// 客户端可能在后面带 index/tag/尺寸等任意段，整段吃掉
	mux.HandleFunc("GET /Items/{itemId}/Images/{imageType}/{rest...}", h.itemImage)
	// Emby 图片写回（封面生成器用 POST，部分工具用 PUT）
	mux.HandleFunc("POST /Items/{itemId}/Images/{imageType}", h.uploadItemImage)
	mux.HandleFunc("POST /Items/{itemId}/Images/{imageType}/{rest...}", h.uploadItemImage)
	mux.HandleFunc("PUT /Items/{itemId}/Images/{imageType}", h.uploadItemImage)
	mux.HandleFunc("PUT /Items/{itemId}/Images/{imageType}/{rest...}", h.uploadItemImage)
	mux.HandleFunc("DELETE /Items/{itemId}/Images/{imageType}", h.deleteItemImage)
	mux.HandleFunc("DELETE /Items/{itemId}/Images/{imageType}/{rest...}", h.deleteItemImage)
	mux.HandleFunc("GET /Shows/NextUp", h.nextUp)
	mux.HandleFunc("GET /Shows/{seriesId}/Seasons", h.showSeasons)
	mux.HandleFunc("GET /Shows/{seriesId}/Episodes", h.showEpisodes)

	// 播放（M3）：只回 302，不碰视频字节
	mux.HandleFunc("DELETE /Videos/ActiveEncodings", h.activeEncodings)
	mux.HandleFunc("GET /Items/{itemId}/PlaybackInfo", h.playbackInfo)
	mux.HandleFunc("POST /Items/{itemId}/PlaybackInfo", h.playbackInfo)
	// 用整段通配再接 "stream"/"stream.mp4"，Go 的 mux 不允许段内混合字面量和通配。
	mux.HandleFunc("GET /Videos/{itemId}/{action}", h.videoStream)
	// Emby 风格：媒体源 ID 在路径里，Jellyfin 风格走 ?MediaSourceId=。
	mux.HandleFunc("GET /Videos/{itemId}/{mediaSourceId}/{action}", h.videoStream)
	mux.HandleFunc("GET /Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/{action}", h.subtitleStream)
	mux.HandleFunc("GET /Videos/{itemId}/Subtitles/{index}/{action}", h.subtitleStream)
	// Emby 客户端会在序号后面再带一段起始位置：/Subtitles/{index}/0/Stream.srt。
	// 只能注册带 mediaSourceId 的那种：不带的那条与上面 6 段路由路径重叠，
	// ServeMux 会判定两条互不更具体而 panic。
	mux.HandleFunc("GET /Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/{positionTicks}/{action}", h.subtitleStream)
	mux.HandleFunc("GET /Audio/{itemId}/{action}", h.audioStream)
	mux.HandleFunc("GET /Audio/{itemId}/{mediaSourceId}/{action}", h.audioStream)

	// 播放状态上报（M5 续播的数据基础）
	mux.HandleFunc("POST /Sessions/Playing", h.sessionPlaying)
	mux.HandleFunc("POST /Sessions/Playing/Progress", h.sessionProgress)
	mux.HandleFunc("POST /Sessions/Playing/Stopped", h.sessionStopped)
	mux.HandleFunc("POST /Sessions/Capabilities", h.sessionCapabilities)
	mux.HandleFunc("POST /Sessions/Capabilities/Full", h.sessionCapabilities)
	mux.HandleFunc("POST /Sessions/Playing/Ping", h.sessionPing)
	mux.HandleFunc("GET /Sessions", h.listSessions)

	api := stripEmbyPrefix(normalizeDashedIDs(mux))
	api = withQueryAliases(api)
	api = h.withAccessControl(api)
	api = withRecovery(h.log, api)
	api = withLogging(h.log, h.cfg.HTTPLog, api)
	api = withCORS(api)
	return withSecurityHeaders(withGzip(api))
}
