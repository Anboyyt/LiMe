package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"lime/internal/store"
)

// 分享卡片：/share/{itemId}?k=签名 是公开只读页面，只输出 OG 元信息与一张海报，
// 不暴露任何接口数据；签名用持久化的 share_secret 做 HMAC，条目 ID 不可伪造。
// 聊天软件抓取链接预览时不需要登录也能拿到标题与海报。

const (
	shareSettingKey = "share_secret"
	shareSigLen     = 16
)

func (h *Handler) shareSecret(ctx context.Context) (string, error) {
	v, err := h.db.GetSetting(ctx, shareSettingKey)
	if err != nil {
		return "", err
	}
	if v != "" {
		return v, nil
	}
	v = store.MustRandomHex(16)
	if err := h.db.SetSetting(ctx, shareSettingKey, v); err != nil {
		return "", err
	}
	return v, nil
}

// shareSignature 返回条目的短签名（16 位 hex）。
func shareSignature(secret, itemID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(itemID))
	return hex.EncodeToString(mac.Sum(nil))[:shareSigLen]
}

// webShare 为条目生成分享链接（POST /web/api/share/{itemId}）。
func (h *Handler) webShare(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	id := undashID(r.PathValue("itemId"))
	it, err := h.db.GetItem(ctx, id)
	if err != nil || !h.canAccessLibrary(ctx, user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	secret, err := h.shareSecret(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "share secret unavailable")
		return
	}
	path := "/share/" + url.PathEscape(id) + "?k=" + shareSignature(secret, id)
	writeJSON(w, http.StatusOK, map[string]any{
		"Name": it.Name,
		"Path": path,
		"Url":  externalBase(r) + path,
	})
}

// sharePage 是公开的分享落地页（GET /share/{itemId}?k=...）。
func (h *Handler) sharePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := undashID(r.PathValue("itemId"))
	secret, err := h.shareSecret(ctx)
	if err != nil {
		http.Error(w, "服务暂不可用", http.StatusInternalServerError)
		return
	}
	sig := r.URL.Query().Get("k")
	if sig == "" || subtle.ConstantTimeCompare([]byte(sig), []byte(shareSignature(secret, id))) != 1 {
		http.Error(w, "分享链接无效", http.StatusForbidden)
		return
	}
	it, err := h.db.GetItem(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// 单集没有自己的海报时，分享卡片回退到所属剧集。
	imgItem := it
	if it.Type == store.TypeEpisode && it.SeriesID != "" {
		if s, err := h.db.GetItem(ctx, it.SeriesID); err == nil {
			imgItem = s
		}
	}
	title := it.Name
	if it.ProductionYear > 0 {
		title = fmt.Sprintf("%s (%d)", it.Name, it.ProductionYear)
	}
	desc := strings.TrimSpace(it.Overview)
	if desc == "" {
		desc = strings.TrimSpace(imgItem.Overview)
	}
	if desc == "" {
		desc = "在 LiMe 私人放映室观看"
	}
	desc = truncateText(desc, 120)

	base := externalBase(r)
	poster := ""
	pageURL := base + "/share/" + url.PathEscape(id) + "?k=" + sig
	if imgItem.ImagePath != "" {
		poster = base + "/Items/" + url.PathEscape(imgItem.ID) + "/Images/Primary?tag=" + url.QueryEscape(imageTag(imgItem.ImagePath))
	} else if imgItem.BackdropPath != "" {
		poster = base + "/Items/" + url.PathEscape(imgItem.ID) + "/Images/Backdrop?tag=" + url.QueryEscape(imageTag(imgItem.BackdropPath))
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	// 分享链接带签名、内容属于私人片库：不让搜索引擎收录，也不把带签名的
	// 地址通过 Referer 泄露给外站。
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(renderSharePage(sharePageData{
		Title: title, Desc: desc, Poster: poster, PageURL: pageURL, OpenURL: "/#/item/" + url.PathEscape(id),
	})))
}

type sharePageData struct {
	Title   string
	Desc    string
	Poster  string
	PageURL string
	OpenURL string
}

// renderSharePage 输出带 OG / Twitter 卡片元信息的静态落地页（无脚本）。
func renderSharePage(d sharePageData) string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">")
	b.WriteString("<title>" + e(d.Title) + " · LiMe</title>")
	b.WriteString("<meta name=\"theme-color\" content=\"#0b0a08\">")
	b.WriteString("<meta name=\"description\" content=\"" + e(d.Desc) + "\">")
	b.WriteString("<link rel=\"canonical\" href=\"" + e(d.PageURL) + "\">")
	b.WriteString("<meta property=\"og:site_name\" content=\"LiMe\">")
	b.WriteString("<meta property=\"og:type\" content=\"video.other\">")
	b.WriteString("<meta property=\"og:title\" content=\"" + e(d.Title) + "\">")
	b.WriteString("<meta property=\"og:description\" content=\"" + e(d.Desc) + "\">")
	b.WriteString("<meta property=\"og:url\" content=\"" + e(d.PageURL) + "\">")
	if d.Poster != "" {
		b.WriteString("<meta property=\"og:image\" content=\"" + e(d.Poster) + "\">")
		b.WriteString("<meta property=\"og:image:alt\" content=\"" + e(d.Title) + "\">")
	}
	b.WriteString("<meta name=\"twitter:card\" content=\"summary_large_image\">")
	b.WriteString("<meta name=\"twitter:title\" content=\"" + e(d.Title) + "\">")
	b.WriteString("<meta name=\"twitter:description\" content=\"" + e(d.Desc) + "\">")
	if d.Poster != "" {
		b.WriteString("<meta name=\"twitter:image\" content=\"" + e(d.Poster) + "\">")
	}
	b.WriteString("<style>body{margin:0;background:#0b0a08;color:#f4f0e7;font-family:system-ui,-apple-system,\"PingFang SC\",\"Microsoft YaHei\",sans-serif;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;box-sizing:border-box}.card{max-width:420px;width:100%;text-align:center}.poster{width:200px;border-radius:14px;display:block;margin:0 auto 18px;box-shadow:0 12px 40px rgba(0,0,0,.5)}h1{font-size:22px;margin:0 0 10px}p{color:#b9b2a6;line-height:1.6;margin:0 0 22px}a.btn{display:inline-block;background:#f4f0e7;color:#0b0a08;text-decoration:none;padding:10px 22px;border-radius:999px;font-weight:600}.brand{margin-top:22px;font-size:12px;color:#7c766c;letter-spacing:.12em}</style>")
	b.WriteString("</head><body><main class=\"card\">")
	if d.Poster != "" {
		b.WriteString("<img class=\"poster\" src=\"" + e(d.Poster) + "\" alt=\"\">")
	}
	b.WriteString("<h1>" + e(d.Title) + "</h1><p>" + e(d.Desc) + "</p>")
	b.WriteString("<a class=\"btn\" href=\"" + e(d.OpenURL) + "\">在 LiMe 中打开</a>")
	b.WriteString("<div class=\"brand\">LiMe · 私人放映室</div>")
	b.WriteString("</main></body></html>")
	return b.String()
}
