package api

import (
	"context"
	"encoding/json"
	"net/http"

	"lime/internal/dto"
	"lime/internal/store"
)

// Jellyfin 的「标记已看/未看」「收藏」是同一套入口，POST 打开、DELETE 关闭。
func (h *Handler) setPlayed(w http.ResponseWriter, r *http.Request) {
	h.setUserFlag(w, r, true)
}

func (h *Handler) setFavorite(w http.ResponseWriter, r *http.Request) {
	h.setUserFlag(w, r, false)
}

// userDataTargetUser 解析 UserData / 收藏接口的目标用户：默认调用者本人，
// 管理员可用路径或 query 里的 userId 替其他用户操作。
func (h *Handler) userDataTargetUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return nil, false
	}
	target := user
	id := r.PathValue("userId")
	if id == "" {
		id = r.URL.Query().Get("userId")
	}
	if id != "" && id != user.ID {
		if !user.IsAdmin {
			writeError(w, http.StatusForbidden, "Forbidden")
			return nil, false
		}
		u, err := h.db.GetUserByID(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, "user not found")
			return nil, false
		}
		target = u
	}
	return target, true
}

// loadUserDataItem 读取条目并校验目标用户可见；不是条目或不可见时返回 false。
// 合集（BoxSet）不在 items 表，调用方随后按合集 ID 再判断。
func (h *Handler) loadUserDataItem(r *http.Request, user *store.User, itemID string) (*store.Item, bool) {
	it, err := h.db.GetItem(r.Context(), itemID)
	if err != nil {
		return nil, false
	}
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		return nil, false
	}
	return it, true
}

func (h *Handler) currentItemUserData(user *store.User, it *store.Item) (*dto.UserItemDataDto, error) {
	states, err := h.db.Playstates(context.Background(), user.ID, []string{it.ID})
	if err != nil {
		return nil, err
	}
	var ps *store.Playstate
	if s, ok := states[it.ID]; ok {
		ps = &s
	}
	return buildUserData(it.ID, it.RunTimeTicks, ps), nil
}

func (h *Handler) getItemUserData(w http.ResponseWriter, r *http.Request) {
	user, ok := h.userDataTargetUser(w, r)
	if !ok {
		return
	}
	itemID := r.PathValue("itemId")
	if it, ok := h.loadUserDataItem(r, user, itemID); ok {
		ud, err := h.currentItemUserData(user, it)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		writeJSON(w, http.StatusOK, ud)
		return
	}
	_, count, ok := h.visibleCollectionFor(r.Context(), user, itemID)
	if !ok {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	ud, err := h.collectionUserData(r.Context(), user, itemID, count)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, ud)
}

// updateItemUserData 兼容 Jellyfin 新接口中的播放状态写入；合集只接受 IsFavorite。
func (h *Handler) updateItemUserData(w http.ResponseWriter, r *http.Request) {
	user, ok := h.userDataTargetUser(w, r)
	if !ok {
		return
	}
	itemID := r.PathValue("itemId")
	it, isItem := h.loadUserDataItem(r, user, itemID)
	if !isItem {
		h.updateCollectionUserData(w, r, user, itemID)
		return
	}
	var p struct {
		Played                *bool  `json:"Played"`
		IsFavorite            *bool  `json:"IsFavorite"`
		PlaybackPositionTicks *int64 `json:"PlaybackPositionTicks"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.PlaybackPositionTicks != nil {
		pos := *p.PlaybackPositionTicks
		if pos < 0 {
			pos = 0
		}
		if err := h.db.UpsertPlaystate(r.Context(), user.ID, it.ID, pos, false); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.playbackInfoCacheInvalidate(user.ID, it.ID)
	}
	if p.Played != nil {
		if err := h.db.SetPlayed(r.Context(), user.ID, it.ID, *p.Played); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.playbackInfoCacheInvalidate(user.ID, it.ID)
	}
	if p.IsFavorite != nil {
		if err := h.db.SetFavorite(r.Context(), user.ID, it.ID, *p.IsFavorite); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	ud, err := h.currentItemUserData(user, it)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, ud)
}

// updateCollectionUserData 写合集（BoxSet）的用户数据：只接受 IsFavorite，
// 播放状态对合集无意义（是否看完由成员聚合得出）。
func (h *Handler) updateCollectionUserData(w http.ResponseWriter, r *http.Request, user *store.User, collectionID string) {
	_, count, ok := h.visibleCollectionFor(r.Context(), user, collectionID)
	if !ok {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	var p struct {
		IsFavorite *bool `json:"IsFavorite"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.IsFavorite != nil {
		if err := h.db.SetCollectionFavorite(r.Context(), user.ID, collectionID, *p.IsFavorite); err != nil {
			h.log.Error("update collection favorite", "collection", collectionID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	ud, err := h.collectionUserData(r.Context(), user, collectionID, count)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, ud)
}

func (h *Handler) setUserFlag(w http.ResponseWriter, r *http.Request, played bool) {
	target, ok := h.userDataTargetUser(w, r)
	if !ok {
		return
	}

	itemID := r.PathValue("itemId")
	it, err := h.db.GetItem(r.Context(), itemID)
	if err != nil {
		// 合集（BoxSet）不是 items 行：只支持收藏开关，已看/未看仍按条目不存在处理。
		if !played {
			if _, count, ok := h.visibleCollectionFor(r.Context(), target, itemID); ok {
				on := r.Method == http.MethodPost
				if err := h.db.SetCollectionFavorite(r.Context(), target.ID, itemID, on); err != nil {
					h.log.Error("update collection favorite", "collection", itemID, "err", err)
					writeError(w, http.StatusInternalServerError, "internal error")
					return
				}
				ud, err := h.collectionUserData(r.Context(), target, itemID, count)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "internal error")
					return
				}
				writeJSON(w, http.StatusOK, ud)
				return
			}
		}
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if !h.canAccessLibrary(r.Context(), target, it.LibraryID) || !ratingAllowed(target, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}

	on := r.Method == http.MethodPost
	if played {
		err = h.db.SetPlayed(r.Context(), target.ID, itemID, on)
	} else {
		err = h.db.SetFavorite(r.Context(), target.ID, itemID, on)
	}
	if err != nil {
		h.log.Error("update user data", "item", itemID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if played {
		h.playbackInfoCacheInvalidate(target.ID, itemID)
	}

	states, err := h.db.Playstates(r.Context(), target.ID, []string{itemID})
	if err != nil {
		h.log.Warn("load playstate", "item", itemID, "err", err)
	}

	var ps *store.Playstate
	if s, ok := states[itemID]; ok {
		ps = &s
	}
	writeJSON(w, http.StatusOK, buildUserData(itemID, it.RunTimeTicks, ps))
}
