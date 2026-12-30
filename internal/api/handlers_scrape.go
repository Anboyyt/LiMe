package api

import (
	"net/http"

	"lime/internal/scrape"
)

type scrapeResponse struct {
	Enabled bool `json:"Enabled"`
	scrape.Status
}

// webScrapeRetry 查看/启动「刮削失败条目一键重试」。
func (h *Handler) webScrapeRetry(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if h.scraper == nil || !h.scraper.Enabled() {
		writeError(w, http.StatusBadRequest, "未配置 TMDB Key，无法重试")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, h.scraper.RetryFailedStatus())
	case http.MethodPost:
		if h.scraper.Status().Running {
			writeError(w, http.StatusConflict, "刮削进行中，稍后再重试")
			return
		}
		if !h.scraper.StartFailedRetry() {
			writeError(w, http.StatusConflict, "重试任务正在运行")
			return
		}
		h.invalidateFailureSummary()
		w.WriteHeader(http.StatusAccepted)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) webScrape(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	if h.scraper == nil {
		writeJSON(w, http.StatusOK, scrapeResponse{Enabled: false})
		return
	}

	if r.Method == http.MethodPost {
		if !h.scraper.Enabled() {
			writeError(w, http.StatusBadRequest, "TMDB API key not configured")
			return
		}
		if h.scraper.Status().Running {
			writeJSON(w, http.StatusConflict, scrapeResponse{
				Enabled: true,
				Status:  h.scraper.Status(),
			})
			return
		}
		if h.scraper.RetryFailedStatus().Running {
			writeError(w, http.StatusConflict, "刮削重试进行中，稍后再试")
			return
		}
		mode := r.URL.Query().Get("mode")
		go func() {
			var err error
			if mode == "avatars" {
				_, err = h.scraper.RunAvatars()
			} else {
				_, err = h.scraper.Run()
			}
			if err != nil {
				h.log.Error("scrape failed", "mode", mode, "err", err)
				return
			}
			if mode != "avatars" {
				if h.scraper.StartArtworkBackfillQueued() {
					h.log.Info("artwork backfill queued after scrape")
				} else {
					h.log.Warn("artwork backfill not started after scrape", "reason", "another image backfill is running")
				}
			}
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"Started": true})
		return
	}

	writeJSON(w, http.StatusOK, scrapeResponse{
		Enabled: h.scraper.Enabled(),
		Status:  h.scraper.Status(),
	})
}
