package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"lime/internal/store"
)

// 合集视图（/Views 里的「合集」CollectionFolder）封面：
// 复用媒体库封面的同一套样式（collage 斜角海报墙 / minimal 简约 / latest 最新图）
// 与标题配置，只是海报来源换成合集自己的海报（缺图时用成员图兜底）。
// 受限账号按可见库与分级生成独立缓存，避免封面上出现无权观看的合集海报。

// collectionsCoverScope 表示合集视图封面的可见范围。
type collectionsCoverScope struct {
	scopeID   string
	libIDs    []string
	maxRating int
}

// collectionsCoverScopeFor 把可见范围转成封面缓存范围；不受限用户统一用
// collections，受限用户按可见库集合与分级用独立 ID。
func collectionsCoverScopeFor(libIDs []string, maxRating int) collectionsCoverScope {
	if len(libIDs) == 0 && maxRating == 0 {
		return collectionsCoverScope{scopeID: collectionsViewID}
	}
	ids := append([]string(nil), libIDs...)
	sort.Strings(ids)
	key := fmt.Sprintf("libs=%s|rating=%d", strings.Join(ids, ","), maxRating)
	sum := sha1.Sum([]byte(key))
	return collectionsCoverScope{
		scopeID:   collectionsViewID + "-" + hex.EncodeToString(sum[:8]),
		libIDs:    libIDs,
		maxRating: maxRating,
	}
}

func (h *Handler) collectionsCoverTitle(scope collectionsCoverScope) coverTitle {
	lib := &store.Library{ID: scope.scopeID, Name: "合集", Kind: "boxsets"}
	return h.coverTitleFor(lib)
}

// usableCoverFile 校验封面源路径存在且非空。
func (h *Handler) usableCoverFile(rel string) (string, bool) {
	if strings.TrimSpace(rel) == "" {
		return "", false
	}
	full, ok := h.resolveItemImagePath(rel)
	if !ok {
		return "", false
	}
	if st, err := os.Stat(full); err != nil || st.Size() == 0 {
		return "", false
	}
	return full, true
}

// collectionCoverCandidates 取当前范围可见的最新合集作为封面源（最多 9 个），
// 同时返回最新一张背景/海报给 latest 样式或兜底使用。
func (h *Handler) collectionCoverCandidates(ctx context.Context, scope collectionsCoverScope) (sources []coverSource, latestRel, latestTag string) {
	cols, _, err := h.db.ListCollections(ctx, store.CollectionFilter{
		LibraryIDs:    scope.libIDs,
		MaxRating:     scope.maxRating,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		IncludeHidden: false,
		SortBy:        "datecreated",
		Descending:    true,
		Limit:         40,
	})
	if err != nil || len(cols) == 0 {
		return nil, "", ""
	}
	missing := make([]string, 0, len(cols))
	for _, c := range cols {
		if c.PosterPath == "" || c.BackdropPath == "" {
			missing = append(missing, c.ID)
		}
	}
	fallback := map[string]store.CollectionArtwork{}
	if len(missing) > 0 {
		if m, ferr := h.db.CollectionFallbackArtwork(ctx, missing, scope.libIDs, scope.maxRating); ferr == nil {
			fallback = m
		}
	}
	for _, c := range cols {
		poster := c.PosterPath
		if poster == "" {
			poster = fallback[c.ID].PosterPath
		}
		backdrop := c.BackdropPath
		if backdrop == "" {
			backdrop = fallback[c.ID].BackdropPath
		}
		if latestRel == "" {
			for _, rel := range []string{backdrop, poster} {
				if _, ok := h.usableCoverFile(rel); ok {
					latestRel, latestTag = rel, imageTag(rel)
					break
				}
			}
		}
		if len(sources) < 9 {
			if full, ok := h.usableCoverFile(poster); ok {
				sources = append(sources, coverSource{
					item: &store.Item{ID: c.ID, Name: c.Name, ImagePath: poster},
					full: full,
				})
			}
		}
		if len(sources) >= 9 && latestRel != "" {
			break
		}
	}
	return sources, latestRel, latestTag
}

// collectionsViewArtwork 按当前封面样式生成/复用合集视图封面，与 libraryArtwork
// 的口径一致：整张生成封面同时作为 Primary 与 Backdrop 返回。
// 封面生成器/管理员上传过自定义封面（library-images/collections-custom*）时优先用它。
func (h *Handler) collectionsViewArtwork(scope collectionsCoverScope) (primaryRel, primaryTag, backdropRel, backdropTag string) {
	if rel, tag := h.customLibraryImage(collectionsViewID, ""); rel != "" {
		backdropRel, backdropTag = h.customLibraryImage(collectionsViewID, "backdrop")
		if backdropRel == "" {
			backdropRel, backdropTag = rel, tag
		}
		return rel, tag, backdropRel, backdropTag
	}
	sources, latestRel, latestTag := h.collectionCoverCandidates(context.Background(), scope)
	style := h.libraryCoverStyle()
	if style != "latest" && len(sources) > 0 {
		var rel, tag string
		var err error
		if style == "minimal" {
			rel, tag, err = h.minimalCollectionsPoster(scope, sources[0])
		} else {
			rel, tag, err = h.collageCollectionsPoster(scope, sources)
		}
		if err == nil && rel != "" {
			return rel, tag, rel, tag
		}
		if err != nil {
			h.log.Warn("collections cover failed", "style", style, "err", err)
		}
	}
	if latestRel != "" {
		return latestRel, latestTag, latestRel, latestTag
	}
	// 没有任何可用合集海报：退回带 LiMe logo 的渐变封面，和媒体库无海报时一致。
	lib := &store.Library{ID: scope.scopeID, Name: "合集", Kind: "boxsets"}
	rel, tag, err := h.defaultLibraryPoster(lib)
	if err != nil {
		h.log.Warn("collections default cover failed", "err", err)
		return "", "", "", ""
	}
	return rel, tag, rel, tag
}

// minimalCollectionsPoster 生成/复用合集视图的简约封面（最新合集海报模糊压暗 + 标题）。
// 只把解码/渲染/写文件放进 coverGenMu，读路径（签名、stat）不加锁。
func (h *Handler) minimalCollectionsPoster(scope collectionsCoverScope, src coverSource) (string, string, error) {
	lib := &store.Library{ID: scope.scopeID, Name: "合集", Kind: "boxsets"}
	meta := h.collectionsCoverTitle(scope)
	sig := coverSignature(lib, src.item, src.full, meta)
	rel := filepath.ToSlash(filepath.Join("library-images", scope.scopeID+"-minimal-"+sig[:12]+".jpg"))
	absData, err := filepath.Abs(h.cfg.DataDir)
	if err != nil {
		return "", "", err
	}
	dst := filepath.Join(absData, filepath.FromSlash(rel))
	if st, statErr := os.Stat(dst); statErr == nil && st.Size() > 0 {
		return rel, sig[:12], nil
	}

	coverGenMu.Lock()
	defer coverGenMu.Unlock()
	if st, statErr := os.Stat(dst); statErr == nil && st.Size() > 0 {
		return rel, sig[:12], nil
	}

	start := time.Now()
	img, err := decodeCoverSource(src.full)
	if err != nil {
		return "", "", err
	}
	canvas, err := renderMinimalCover(img, meta.Title, meta.Subtitle)
	if err != nil {
		return "", "", err
	}
	if err := writeCoverJPEG(dst, canvas); err != nil {
		return "", "", err
	}
	cleanupOldCovers(filepath.Dir(dst), scope.scopeID, filepath.Base(dst))
	h.log.Info("collections cover generated", "source", src.item.Name, "style", "minimal",
		"ms", time.Since(start).Milliseconds())
	return rel, sig[:12], nil
}

// collageCollectionsPoster 生成/复用合集视图的斜角海报墙封面（最多 9 个合集海报）。
func (h *Handler) collageCollectionsPoster(scope collectionsCoverScope, sources []coverSource) (string, string, error) {
	lib := &store.Library{ID: scope.scopeID, Name: "合集", Kind: "boxsets"}
	meta := h.collectionsCoverTitle(scope)
	sig := collageSignature(lib, meta, sources)
	rel := filepath.ToSlash(filepath.Join("library-images", scope.scopeID+"-collage-"+sig[:12]+".jpg"))
	absData, err := filepath.Abs(h.cfg.DataDir)
	if err != nil {
		return "", "", err
	}
	dst := filepath.Join(absData, filepath.FromSlash(rel))
	if st, statErr := os.Stat(dst); statErr == nil && st.Size() > 0 {
		return rel, sig[:12], nil
	}

	coverGenMu.Lock()
	defer coverGenMu.Unlock()
	if st, statErr := os.Stat(dst); statErr == nil && st.Size() > 0 {
		return rel, sig[:12], nil
	}

	start := time.Now()
	posters := make([]image.Image, 0, len(sources))
	for _, s := range sources {
		img, derr := decodeCoverSource(s.full)
		if derr != nil {
			h.log.Warn("collections cover source decode failed", "collection", s.item.Name, "err", derr)
			continue
		}
		posters = append(posters, img)
	}
	if len(posters) == 0 {
		return "", "", fmt.Errorf("no decodable collection posters")
	}
	var bg *color.RGBA
	if c, ok := parseHexColor(meta.Color); ok {
		bg = &c
	}
	canvas, err := renderCollageCover(posters, meta.Title, meta.Subtitle, bg)
	if err != nil {
		return "", "", err
	}
	if err := writeCoverJPEG(dst, canvas); err != nil {
		return "", "", err
	}
	cleanupOldCovers(filepath.Dir(dst), scope.scopeID, filepath.Base(dst))
	h.log.Info("collections cover generated", "style", "collage", "posters", len(posters),
		"ms", time.Since(start).Milliseconds())
	return rel, sig[:12], nil
}

// collectionsImageScope 从请求里解析合集视图封面的可见范围（与 /Views 可见性一致）。
func (h *Handler) collectionsImageScope(r *http.Request) (collectionsCoverScope, bool) {
	tok := parseAuth(r).Token
	if tok == "" {
		return collectionsCoverScope{scopeID: collectionsViewID}, true
	}
	u, err := h.db.UserByToken(r.Context(), tok)
	if err != nil {
		return collectionsCoverScope{}, false
	}
	allowed, all, err := h.allowedLibraries(r.Context(), u)
	if err != nil {
		return collectionsCoverScope{}, false
	}
	libIDs, maxRating := h.collectionScope(u, allowed, all)
	_, total, err := h.db.ListCollections(r.Context(), store.CollectionFilter{
		LibraryIDs:    libIDs,
		MaxRating:     maxRating,
		UserID:        u.ID,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		Limit:         1,
	})
	if err != nil || total == 0 {
		return collectionsCoverScope{}, false
	}
	return collectionsCoverScopeFor(libIDs, maxRating), true
}

// serveCollectionsViewImage 处理 /Items/collections/Images/{Primary|Backdrop|Thumb}。
func (h *Handler) serveCollectionsViewImage(w http.ResponseWriter, r *http.Request) {
	if !h.collectionsEnabled() {
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	scope, ok := h.collectionsImageScope(r)
	if !ok {
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	primaryRel, _, backdropRel, _ := h.collectionsViewArtwork(scope)
	imageType := strings.ToLower(r.PathValue("imageType"))
	rel := ""
	switch imageType {
	case "primary", "thumb":
		rel = primaryRel
	case "backdrop":
		rel = backdropRel
	default:
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	full, ok := h.usableCoverFile(rel)
	if !ok {
		writeError(w, http.StatusNotFound, "image not found")
		return
	}
	h.serveItemImageFile(w, r, full)
}
