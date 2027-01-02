package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"lime/internal/dto"
	"lime/internal/store"
)

// 合集（BoxSet）在 API 层的合成逻辑。
//
// 合集不进 items 表（items.library_id 绑定单一媒体库，合集跨库），存储见
// store/collections.go。这里把 collections 行按需合成为 Jellyfin 的 BoxSet：
//   - /Items?IncludeItemTypes=BoxSet 或 /Items?ParentId=collections → 合集列表
//   - /Items/{boxsetId} → 合集详情；/Items?ParentId={boxsetId} → 合集成员
//   - /Items/{itemId}/Collections → 条目所属合集
//   - /Views 里的「合集」CollectionFolder（CollectionType=boxsets）
//
// 开关：collections_enabled（总开关）、collections_auto_enabled（TMDB 自动合集），
// 单个合集还有 hidden 字段；三者任一关闭时对应合集对客户端不可见。
const (
	collectionsViewID      = "collections"
	boxSetType             = "BoxSet"
	boxSetsCollectionType  = "boxsets"
	settingCollectionsOn   = "collections_enabled"
	settingCollectionsAuto = "collections_auto_enabled"
	// settingCollectionsGroup 控制浏览电影媒体库时是否把合集成员折叠成合集条目
	// （Jellyfin 的 Group movies into collections / Emby 的 Group items into
	// collections），默认开启；客户端显式传参时以客户端为准。
	settingCollectionsGroup = "collections_group_in_library"
)

// collectionsViewCreatedAt 让「合集」视图的 DateCreated 在进程内保持稳定：
// Infuse 等客户端按 DateCreated 判断视图是否变化，每次请求都变会导致重复拉取。
var collectionsViewCreatedAt = time.Now().UTC().Format(time.RFC3339Nano)

// collectionsEnabled 合集总开关，默认开启；关闭后所有合集入口都返回空。
func (h *Handler) collectionsEnabled() bool {
	return h.boolSettingDefault(settingCollectionsOn, true)
}

// collectionsAutoEnabled 控制 TMDB 自动合集是否展示与回填；手动合集不受它影响。
func (h *Handler) collectionsAutoEnabled() bool {
	return h.boolSettingDefault(settingCollectionsAuto, true)
}

// boolSettingDefault 读取布尔设置，未配置或值非法时返回 def。
func (h *Handler) boolSettingDefault(key string, def bool) bool {
	v, err := h.db.GetSetting(context.Background(), key)
	if err != nil {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "on", "yes":
		return true
	case "false", "0", "off", "no":
		return false
	default:
		return def
	}
}

// collectionScope 把用户可见范围转成合集查询用的库列表与家长分级。
func (h *Handler) collectionScope(user *store.User, allowed []string, all bool) (libIDs []string, maxRating int) {
	if !all {
		libIDs = allowed
	}
	return libIDs, maxRatingOf(user)
}

// collectionSourceAllowed 判断合集来源是否被当前开关允许展示。
func (h *Handler) collectionSourceAllowed(c *store.Collection) bool {
	if c == nil {
		return false
	}
	switch c.Source {
	case store.CollectionSourceTMDB:
		return h.collectionsAutoEnabled()
	case store.CollectionSourceManual:
		return true
	default:
		return false
	}
}

// onlyBoxSetTypes 判断 IncludeItemTypes 是否只包含合集类型（BoxSet / Collection）。
func onlyBoxSetTypes(types []string) bool {
	if len(types) == 0 {
		return false
	}
	for _, t := range types {
		if !strings.EqualFold(t, boxSetType) && !strings.EqualFold(t, "Collection") {
			return false
		}
	}
	return true
}

// tryQueryCollections 拦截 /Items 查询里的合集请求；返回 true 表示已写出响应。
// 调用点必须在 allowedLibraries / applyRatingLimit / Limit 夹取之后。
func (h *Handler) tryQueryCollections(w http.ResponseWriter, r *http.Request, user *store.User, q store.ItemQuery, allowed []string, all bool) bool {
	wantsCollections := q.ParentID == collectionsViewID || onlyBoxSetTypes(q.Types)
	if !h.collectionsEnabled() {
		// 关闭时明确指向合集的请求返回空，不能退化成整库查询。
		if wantsCollections {
			writeJSON(w, http.StatusOK, dto.QueryResult{
				Items:            []*dto.BaseItemDto{},
				TotalRecordCount: 0,
				StartIndex:       q.StartIndex,
			})
			return true
		}
		return false
	}
	if wantsCollections {
		// ParentId 不是合集视图时必须是真实媒体库：客户端按媒体库查合集
		// （ParentId=<库ID>&IncludeItemTypes=BoxSet）只返回该库内可见成员 ≥2 的
		// 合集；不存在的 ID 返回空，不能退化成全局合集列表。
		if q.ParentID != "" && q.ParentID != collectionsViewID {
			lib, err := h.db.GetLibrary(r.Context(), q.ParentID)
			if err != nil || lib == nil {
				writeJSON(w, http.StatusOK, dto.QueryResult{
					Items:            []*dto.BaseItemDto{},
					TotalRecordCount: 0,
					StartIndex:       q.StartIndex,
				})
				return true
			}
		}
		h.writeCollectionList(w, r, user, q, allowed, all)
		return true
	}
	if q.ParentID == "" {
		return false
	}
	c, err := h.db.GetCollection(r.Context(), q.ParentID)
	if err != nil || c == nil {
		return false
	}
	h.writeCollectionMembers(w, r, user, q, c, allowed, all)
	return true
}

// writeCollectionList 输出当前用户可见的合集列表。
// ParentId 为某个媒体库 ID 时，结果限定为该库内可见成员 ≥2 的合集，
// 并检查用户是否有权访问该库（受限账号不能借按库查询看到无权库的合集）。
func (h *Handler) writeCollectionList(w http.ResponseWriter, r *http.Request, user *store.User, q store.ItemQuery, allowed []string, all bool) {
	// 合集是文件夹，不存在「继续观看」进度；带该筛选时直接返回空，
	// 不能退化成全部合集（否则客户端「继续观看」会冒出所有合集）。
	if q.ResumableOnly {
		writeJSON(w, http.StatusOK, dto.QueryResult{
			Items:            []*dto.BaseItemDto{},
			TotalRecordCount: 0,
			StartIndex:       q.StartIndex,
		})
		return
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	if q.ParentID != "" && q.ParentID != collectionsViewID {
		if !h.canAccessLibrary(r.Context(), user, q.ParentID) {
			writeJSON(w, http.StatusOK, dto.QueryResult{
				Items:            []*dto.BaseItemDto{},
				TotalRecordCount: 0,
				StartIndex:       q.StartIndex,
			})
			return
		}
		libIDs = []string{q.ParentID}
	}
	sortBy := ""
	if len(q.SortBy) > 0 {
		sortBy = q.SortBy[0]
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	cols, total, err := h.db.ListCollections(r.Context(), store.CollectionFilter{
		LibraryIDs:    libIDs,
		MaxRating:     maxRating,
		UserID:        user.ID,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		IncludeHidden: false,
		// 合集不在 items 表、没有 playstates 收藏；收藏筛选走 collection_favorites。
		FavoriteOnly: q.FavoriteOnly,
		PlayedOnly:   q.PlayedOnly,
		UnplayedOnly: q.UnplayedOnly,
		Search:       q.SearchTerm,
		SortBy:       sortBy,
		Descending:   q.Descending,
		StartIndex:   q.StartIndex,
		Limit:        limit,
	})
	if err != nil {
		h.log.Error("list collections", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.collectionsToDto(r.Context(), user.ID, cols, libIDs, maxRating, parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
}

// writeCollectionMembers 输出合集成员（电影列表），按上映日期升序。
func (h *Handler) writeCollectionMembers(w http.ResponseWriter, r *http.Request, user *store.User, q store.ItemQuery, c *store.Collection, allowed []string, all bool) {
	empty := dto.QueryResult{Items: []*dto.BaseItemDto{}, TotalRecordCount: 0, StartIndex: q.StartIndex}
	if c.Hidden || !h.collectionSourceAllowed(c) {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	members, err := h.db.CollectionMembers(r.Context(), c.ID, libIDs, maxRating)
	if err != nil {
		h.log.Error("load collection members", "collection", c.ID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(members) < store.MinCollectionMembers {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	// 合集成员同样要服从收藏/已看/未看/继续观看筛选：以前这些条件被忽略，
	// 客户端按合集查收藏会拿到合集里未收藏的成员。
	if q.FavoriteOnly || q.PlayedOnly || q.UnplayedOnly || q.ResumableOnly {
		states, err := h.db.Playstates(r.Context(), user.ID, itemIDs(members))
		if err != nil {
			h.log.Error("load collection member states", "collection", c.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		filtered := make([]*store.Item, 0, len(members))
		for _, m := range members {
			ps := states[m.ID]
			if q.FavoriteOnly && !ps.IsFavorite {
				continue
			}
			if q.PlayedOnly && !ps.Played {
				continue
			}
			if q.UnplayedOnly && ps.Played {
				continue
			}
			if q.ResumableOnly && (ps.Played || ps.PositionTicks <= 0) {
				continue
			}
			filtered = append(filtered, m)
		}
		members = filtered
		if len(members) == 0 {
			writeJSON(w, http.StatusOK, empty)
			return
		}
	}
	total := len(members)
	start := q.StartIndex
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := total
	if q.Limit > 0 && start+q.Limit < end {
		end = start + q.Limit
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.itemsToDto(r, user, members[start:end], parseItemFields(r)),
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
}

// collectionsToDto 批量把合集转成 BoxSet DTO，缺图的合集一次性查兜底图，
// 并带上当前用户对这些合集的收藏状态（UserData.IsFavorite）。
func (h *Handler) collectionsToDto(ctx context.Context, userID string, cols []*store.Collection, libIDs []string, maxRating int, f itemFields) []*dto.BaseItemDto {
	out := make([]*dto.BaseItemDto, 0, len(cols))
	if len(cols) == 0 {
		return out
	}
	var needArt []string
	ids := make([]string, 0, len(cols))
	for _, c := range cols {
		ids = append(ids, c.ID)
		if c.PosterPath == "" || c.BackdropPath == "" {
			needArt = append(needArt, c.ID)
		}
	}
	art := map[string]store.CollectionArtwork{}
	if len(needArt) > 0 {
		if m, err := h.db.CollectionFallbackArtwork(ctx, needArt, libIDs, maxRating); err == nil {
			art = m
		} else {
			h.log.Warn("load collection fallback artwork", "err", err)
		}
	}
	favorites := map[string]bool{}
	if userID != "" {
		if m, err := h.db.CollectionFavoriteIDs(ctx, userID, ids); err == nil {
			favorites = m
		} else {
			h.log.Warn("load collection favorites", "err", err)
		}
	}
	for _, c := range cols {
		out = append(out, h.collectionToDto(c, art[c.ID], f, favorites[c.ID]))
	}
	return out
}

// collectionToDto 把一条合集转成 Jellyfin 的 BoxSet 条目；favorite 为当前用户的收藏状态。
func (h *Handler) collectionToDto(c *store.Collection, art store.CollectionArtwork, _ itemFields, favorite bool) *dto.BaseItemDto {
	poster := c.PosterPath
	if poster == "" {
		poster = art.PosterPath
	}
	backdrop := c.BackdropPath
	if backdrop == "" {
		backdrop = art.BackdropPath
	}
	tags := map[string]string{}
	if poster != "" {
		tags["Primary"] = imageTag(poster)
	}
	backdrops := []string{}
	if backdrop != "" {
		backdrops = append(backdrops, imageTag(backdrop))
	}
	n := c.MemberCount
	unplayed := n - c.PlayedCount
	if unplayed < 0 {
		unplayed = 0
	}
	played := n > 0 && c.PlayedCount >= n
	ud := &dto.UserItemDataDto{
		Key: c.ID, ItemId: c.ID, Played: played, IsFavorite: favorite, UnplayedItemCount: &unplayed,
	}
	if played {
		ud.PlayCount = 1
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = "合集"
	}
	sortName := strings.TrimSpace(c.SortName)
	if sortName == "" {
		sortName = name
	}
	created := c.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	modified := c.UpdatedAt
	if modified.IsZero() {
		modified = created
	}
	d := &dto.BaseItemDto{
		Name:               name,
		ServerId:           h.serverID,
		Id:                 c.ID,
		SortName:           sortName,
		Overview:           c.Overview,
		Type:               boxSetType,
		IsFolder:           true,
		CollectionType:     boxSetsCollectionType,
		ImageTags:          tags,
		PrimaryImageTag:    tags["Primary"],
		PrimaryImageItemId: c.ID,
		BackdropImageTags:  backdrops,
		ImageBlurHashes:    map[string]any{},
		LocationType:       "Remote",
		Genres:             []string{},
		People:             []dto.PersonDto{},
		ChildCount:         &n,
		RecursiveItemCount: &n,
		UserData:           ud,
		DateCreated:        created.UTC().Format(time.RFC3339Nano),
		DateModified:       modified.UTC().Format(time.RFC3339Nano),
		DateLastSaved:      modified.UTC().Format(time.RFC3339Nano),
	}
	if poster != "" {
		d.PrimaryImageAspectRatio = 2.0 / 3.0
	}
	if len(backdrops) > 0 && backdrops[0] != "" {
		tags["Thumb"] = backdrops[0]
		d.ThumbImageTag = backdrops[0]
		d.ThumbImageItemId = c.ID
	}
	return d
}

// collectionsViewDto 返回 /Views 里的「合集」视图（Jellyfin 的 boxsets 收藏夹）。
// 按当前用户的库权限与分级统计可见合集，一个可见合集都没有时不显示，
// 避免受限账号看到一个空文件夹。
func (h *Handler) collectionsViewDto(ctx context.Context, user *store.User) *dto.BaseItemDto {
	if !h.collectionsEnabled() || user == nil {
		return nil
	}
	allowed, all, aerr := h.allowedLibraries(ctx, user)
	if aerr != nil {
		return nil
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	_, total, err := h.db.ListCollections(ctx, store.CollectionFilter{
		LibraryIDs:    libIDs,
		MaxRating:     maxRating,
		UserID:        user.ID,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		Limit:         1,
	})
	if err != nil || total == 0 {
		return nil
	}
	// 封面与媒体库一致：按当前样式生成海报墙/简约封面，受限账号使用各自可见范围的缓存。
	_, primaryTag, _, backdropTag := h.collectionsViewArtwork(collectionsCoverScopeFor(libIDs, maxRating))
	imageTags := map[string]string{}
	if primaryTag != "" {
		imageTags["Primary"] = primaryTag
	}
	backdrops := []string{}
	if backdropTag != "" {
		backdrops = append(backdrops, backdropTag)
	}
	return &dto.BaseItemDto{
		Name:               "合集",
		ServerId:           h.serverID,
		Id:                 collectionsViewID,
		SortName:           "合集",
		DateCreated:        collectionsViewCreatedAt,
		DateModified:       collectionsViewCreatedAt,
		DateLastSaved:      collectionsViewCreatedAt,
		ImageTags:          imageTags,
		PrimaryImageTag:    primaryTag,
		PrimaryImageItemId: collectionsViewID,
		BackdropImageTags:  backdrops,
		ImageBlurHashes:    map[string]any{},
		Genres:             []string{},
		People:             []dto.PersonDto{},
		LocationType:       "Remote",
		Type:               "CollectionFolder",
		IsFolder:           true,
		CollectionType:     boxSetsCollectionType,
		UserData:           &dto.UserItemDataDto{Key: collectionsViewID, ItemId: collectionsViewID},
	}
}

// collectionDetailDto 组装单合集详情（按当前用户可见范围统计成员与已看数）。
func (h *Handler) collectionDetailDto(ctx context.Context, user *store.User, c *store.Collection, f itemFields) (*dto.BaseItemDto, bool) {
	if !h.collectionsEnabled() || c.Hidden || !h.collectionSourceAllowed(c) {
		return nil, false
	}
	allowed, all, err := h.allowedLibraries(ctx, user)
	if err != nil {
		return nil, false
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	n, err := h.db.CollectionVisibleCount(ctx, c.ID, libIDs, maxRating)
	if err != nil || n < store.MinCollectionMembers {
		return nil, false
	}
	c.MemberCount = n
	if members, merr := h.db.CollectionMembers(ctx, c.ID, libIDs, maxRating); merr == nil {
		if states, serr := h.db.Playstates(ctx, user.ID, itemIDs(members)); serr == nil {
			played := 0
			for _, m := range members {
				if ps, ok := states[m.ID]; ok && ps.Played {
					played++
				}
			}
			c.PlayedCount = played
		}
	}
	art := store.CollectionArtwork{}
	if c.PosterPath == "" || c.BackdropPath == "" {
		if m, err := h.db.CollectionFallbackArtwork(ctx, []string{c.ID}, libIDs, maxRating); err == nil {
			art = m[c.ID]
		}
	}
	favorite := false
	if favs, ferr := h.db.CollectionFavoriteIDs(ctx, user.ID, []string{c.ID}); ferr == nil {
		favorite = favs[c.ID]
	}
	return h.collectionToDto(c, art, f, favorite), true
}

// visibleCollectionFor 返回对目标用户可见的合集与可见成员数（收藏/用户数据读写时校验合集目标）。
// 开关关闭、合集隐藏、来源被关闭、成员不足或用户无权访问时返回 false。
func (h *Handler) visibleCollectionFor(ctx context.Context, user *store.User, collectionID string) (*store.Collection, int, bool) {
	if !h.collectionsEnabled() || user == nil || collectionID == "" {
		return nil, 0, false
	}
	c, err := h.db.GetCollection(ctx, collectionID)
	if err != nil || c == nil || c.Hidden || !h.collectionSourceAllowed(c) {
		return nil, 0, false
	}
	allowed, all, err := h.allowedLibraries(ctx, user)
	if err != nil {
		return nil, 0, false
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	n, err := h.db.CollectionVisibleCount(ctx, c.ID, libIDs, maxRating)
	if err != nil || n < store.MinCollectionMembers {
		return nil, 0, false
	}
	return c, n, true
}

// collectionUserData 返回合集条目的 UserData：收藏状态来自 collection_favorites，
// 已看/未看按可见成员聚合，与合集详情返回的 DTO 口径一致。
func (h *Handler) collectionUserData(ctx context.Context, user *store.User, collectionID string, memberCount int) (*dto.UserItemDataDto, error) {
	favs, err := h.db.CollectionFavoriteIDs(ctx, user.ID, []string{collectionID})
	if err != nil {
		return nil, err
	}
	ud := &dto.UserItemDataDto{Key: collectionID, ItemId: collectionID, IsFavorite: favs[collectionID]}
	allowed, all, aerr := h.allowedLibraries(ctx, user)
	if aerr != nil {
		return ud, nil
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	members, merr := h.db.CollectionMembers(ctx, collectionID, libIDs, maxRating)
	if merr != nil {
		return ud, nil
	}
	played := 0
	if len(members) > 0 {
		if states, serr := h.db.Playstates(ctx, user.ID, itemIDs(members)); serr == nil {
			for _, m := range members {
				if ps, ok := states[m.ID]; ok && ps.Played {
					played++
				}
			}
		}
	}
	n := memberCount
	if n <= 0 {
		n = len(members)
	}
	unplayed := n - played
	if unplayed < 0 {
		unplayed = 0
	}
	ud.Played = n > 0 && played >= n
	ud.UnplayedItemCount = &unplayed
	if ud.Played {
		ud.PlayCount = 1
	}
	return ud, nil
}

// itemCollections 对应 GET /Items/{itemId}/Collections：条目所属的合集。
// 条目不存在时返回空 QueryResult（客户端解析要求 JSON 而不是 404 文本）。
func (h *Handler) itemCollections(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	user, ok := h.actingUser(w, r, caller)
	if !ok {
		return
	}
	empty := dto.QueryResult{Items: []*dto.BaseItemDto{}, TotalRecordCount: 0}
	id := r.PathValue("itemId")
	if !h.collectionsEnabled() {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	// 条目本身对调用者不可见（无库权限或超出家长分级）时不能借合集接口反查它的归属。
	it, err := h.db.GetItem(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	byItem, err := h.db.CollectionsForItems(r.Context(), []string{id})
	if err != nil {
		h.log.Error("load item collections", "item", id, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	cols := byItem[id]
	if len(cols) == 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	allowed, all, aerr := h.allowedLibraries(r.Context(), user)
	if aerr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	visible := make([]*store.Collection, 0, len(cols))
	for _, c := range cols {
		if c.Hidden || !h.collectionSourceAllowed(c) {
			continue
		}
		n, cerr := h.db.CollectionVisibleCount(r.Context(), c.ID, libIDs, maxRating)
		if cerr != nil || n < store.MinCollectionMembers {
			continue
		}
		c.MemberCount = n
		visible = append(visible, c)
	}
	if len(visible) == 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            h.collectionsToDto(r.Context(), user.ID, visible, libIDs, maxRating, parseItemFields(r)),
		TotalRecordCount: len(visible),
	})
}

// serveCollectionImage 提供合集海报/背景图；合集没有自己的图时用成员图兜底。
func (h *Handler) serveCollectionImage(w http.ResponseWriter, r *http.Request, c *store.Collection) {
	// 带 token 时要求用户至少能看到一部成员，且兜底图只能从该用户可见的成员里挑，
	// 避免受限账号拿到无权媒体库/超分级影片的封面。
	var libIDs []string
	maxRating := 0
	if tok := parseAuth(r).Token; tok != "" {
		u, uerr := h.db.UserByToken(r.Context(), tok)
		if uerr != nil {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		allowed, all, err := h.allowedLibraries(r.Context(), u)
		if err != nil {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		libIDs, maxRating = h.collectionScope(u, allowed, all)
		if n, err := h.db.CollectionVisibleCount(r.Context(), c.ID, libIDs, maxRating); err != nil || n == 0 {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
	}
	imageType := strings.ToLower(r.PathValue("imageType"))
	art := store.CollectionArtwork{PosterPath: c.PosterPath, BackdropPath: c.BackdropPath}
	needPoster := imageType == "primary" || imageType == "thumb"
	needBackdrop := imageType == "backdrop" || imageType == "thumb"
	if (needPoster && art.PosterPath == "") || (needBackdrop && art.BackdropPath == "") {
		if m, err := h.db.CollectionFallbackArtwork(r.Context(), []string{c.ID}, libIDs, maxRating); err == nil {
			a := m[c.ID]
			if art.PosterPath == "" {
				art.PosterPath = a.PosterPath
			}
			if art.BackdropPath == "" {
				art.BackdropPath = a.BackdropPath
			}
		}
	}
	var rel string
	switch imageType {
	case "primary":
		rel = art.PosterPath
	case "backdrop":
		rel = art.BackdropPath
	case "thumb":
		rel = art.BackdropPath
		if rel == "" {
			rel = art.PosterPath
		}
	default:
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	if rel == "" {
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	full, ok := h.resolveItemImagePath(rel)
	if !ok {
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	h.serveItemImageFile(w, r, full)
}

// boxSetCount 统计当前用户可见的合集数（/Items/Counts 的 BoxSetCount）。
func (h *Handler) boxSetCount(ctx context.Context, user *store.User, libIDs []string) int {
	if !h.collectionsEnabled() {
		return 0
	}
	_, total, err := h.db.ListCollections(ctx, store.CollectionFilter{
		LibraryIDs:    libIDs,
		MaxRating:     maxRatingOf(user),
		UserID:        user.ID,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		Limit:         1,
	})
	if err != nil {
		return 0
	}
	return total
}

// createCollection 对应 Jellyfin 的 POST /Collections：客户端新建手动合集。
// 请求体 {Name, Ids}；兼容用查询参数传 Name / Ids 的旧客户端。
// 返回新建合集的完整 BoxSet DTO（含 Id / Name），与 Jellyfin 原生行为一致。
func (h *Handler) createCollection(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	var p struct {
		Name string   `json:"Name"`
		Ids  []string `json:"Ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil && !errors.Is(err, http.ErrBodyReadAfterClose) {
		// 空 body 或非 JSON 时回退查询参数，不直接报错。
		p.Name = ""
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(r.URL.Query().Get("Name"))
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "Name is required")
		return
	}
	ids := p.Ids
	if len(ids) == 0 {
		ids = splitCSV(r.URL.Query().Get("Ids"))
	}
	c, err := h.db.CreateManualCollection(r.Context(), name, "", ids)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.fillCollectionCounts(r.Context(), c, admin.ID)
	writeJSON(w, http.StatusOK, h.collectionToDto(c, store.CollectionArtwork{}, parseItemFields(r), false))
}

// collectionItemsWrite 对应 Jellyfin 的 POST / DELETE /Collections/{collectionId}/Items。
// 只允许改手动合集；TMDB 自动合集的成员由刮削同步，避免两边打架。
func (h *Handler) collectionItemsWrite(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("collectionId")
	c, err := h.db.GetCollection(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "collection not found")
		return
	}
	if c.Source != store.CollectionSourceManual {
		writeError(w, http.StatusBadRequest, "自动合集的成员由 TMDB 同步，不能手动增删")
		return
	}
	ids := splitCSV(r.URL.Query().Get("ids"))
	if len(ids) == 0 {
		ids = splitCSV(r.URL.Query().Get("Ids"))
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	switch r.Method {
	case http.MethodPost:
		if _, err := h.db.AddCollectionItems(r.Context(), c.ID, ids, store.CollectionSourceManual); err != nil {
			h.log.Error("add collection items", "collection", c.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	case http.MethodDelete:
		if _, err := h.db.RemoveCollectionItems(r.Context(), c.ID, ids); err != nil {
			h.log.Error("remove collection items", "collection", c.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
