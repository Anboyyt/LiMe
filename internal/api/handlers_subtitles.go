package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lime/internal/store"
	"lime/internal/strm"
)

// subtitleStream 提供外挂字幕文件。
// 兼容 Jellyfin/Emby 的两种路径：
//
//	/Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/Stream.{format}
//	/Videos/{itemId}/Subtitles/{index}/Stream.{format}
func (h *Handler) subtitleStream(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(strings.ToLower(r.PathValue("action")), "stream.") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var streamUser *store.User
	if h.streamAuth.Load() {
		u, ok := h.requireUser(w, r)
		if !ok {
			return
		}
		streamUser = u
	}

	itemID := r.PathValue("itemId")
	if streamUser != nil {
		if !streamUser.AllowPlayback {
			writeError(w, http.StatusForbidden, "该账号已被管理员关闭播放权限")
			return
		}
		if !streamUser.PlayWindow().Allows(time.Now()) {
			writeError(w, http.StatusForbidden, "当前不在允许的播放时段内")
			return
		}
		if it, err := h.db.GetItem(r.Context(), itemID); err == nil &&
			(!h.canAccessLibrary(r.Context(), streamUser, it.LibraryID) || !ratingAllowed(streamUser, it)) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
	}
	sources, err := h.db.MediaSourcesByItem(r.Context(), itemID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	srcID := undashID(r.PathValue("mediaSourceId"))
	if srcID == "" {
		srcID = undashID(queryAny(r, "MediaSourceId", "mediaSourceId", "MediaSourceID"))
	}
	src := pickMediaSource(sources, srcID)
	if src == nil {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}

	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusNotFound, "subtitle not found")
		return
	}
	// 客户端带回来的是 MediaStream.Index（基址 + 外挂字幕序号），
	// 容器内嵌字幕的序号没有对应文件，直接 404。
	pos := index - externalSubtitleIndexBase
	subs := strm.FindSubtitles(src.StrmPath)
	if pos < 0 || pos >= len(subs) {
		writeError(w, http.StatusNotFound, "subtitle not found")
		return
	}

	f, err := os.Open(subs[pos].Path)
	if err != nil {
		writeError(w, http.StatusNotFound, "subtitle not found")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		writeError(w, http.StatusNotFound, "subtitle not found")
		return
	}

	w.Header().Set("Content-Type", subtitleContentType(subs[pos].Format))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	// ServeContent 支持 HEAD / Range / If-Modified-Since，播放器切字幕或重试更省流量。
	http.ServeContent(w, r, filepath.Base(subs[pos].Path), st.ModTime(), f)
}

func subtitleContentType(format string) string {
	switch strings.ToLower(format) {
	case "srt":
		return "application/x-subrip; charset=utf-8"
	case "vtt":
		return "text/vtt; charset=utf-8"
	case "ass", "ssa":
		return "text/x-ssa; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}
