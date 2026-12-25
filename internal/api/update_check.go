package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"lime/internal/version"
)

// 版本检查：面板里提示有没有新版本。查 GitHub releases，失败静默，
// 结果缓存 6 小时，避免匿名 API 的 60 次/小时额度被面板刷新打满。
// 缓存过期后先返回旧结果并后台单飞刷新，不让面板请求等 GitHub。

const (
	// 只打 tag 不建 release 时 /releases/latest 会停在很旧的版本，
	// 所以直接拉 tag 列表自己挑最大的。
	updateTagsURL    = "https://api.github.com/repos/Anboyyt/LiMe/tags?per_page=100"
	updateCheckTTL   = 6 * time.Hour
	updateCheckLimit = 5 * time.Second
)

type updateInfo struct {
	Current   string `json:"Current"`
	Latest    string `json:"Latest"`
	HasUpdate bool   `json:"HasUpdate"`
	URL       string `json:"URL"`
	CheckedAt string `json:"CheckedAt"`
	Error     string `json:"Error,omitempty"`
}

var updateCache struct {
	mu         sync.Mutex
	at         time.Time
	info       updateInfo
	refreshing bool
}

// updateCheckFetch 供测试替换，避免测试里真的访问 GitHub。
var updateCheckFetch = func(h *Handler) updateInfo { return h.fetchLatestRelease() }

func (h *Handler) webUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	now := time.Now()
	updateCache.mu.Lock()
	if !updateCache.at.IsZero() && now.Sub(updateCache.at) < updateCheckTTL {
		info := updateCache.info
		updateCache.mu.Unlock()
		writeJSON(w, http.StatusOK, info)
		return
	}
	// 缓存过期或还没有结果：先返回已有结果（没有则返回当前版本壳），
	// 后台单飞刷新，不让面板打开被 GitHub 请求卡住 2–5 秒。
	info := updateCache.info
	if updateCache.at.IsZero() {
		info = updateInfo{
			Current:   version.Version,
			CheckedAt: now.UTC().Format(time.RFC3339),
			URL:       "https://github.com/Anboyyt/LiMe/releases",
		}
	}
	if !updateCache.refreshing {
		updateCache.refreshing = true
		go h.refreshUpdateCache()
	}
	updateCache.mu.Unlock()

	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) refreshUpdateCache() {
	info := updateCheckFetch(h)
	updateCache.mu.Lock()
	updateCache.at = time.Now()
	updateCache.info = info
	updateCache.refreshing = false
	updateCache.mu.Unlock()
}

func (h *Handler) fetchLatestRelease() updateInfo {
	info := updateInfo{
		Current:   version.Version,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
		URL:       "https://github.com/Anboyyt/LiMe/releases",
	}

	client := &http.Client{Timeout: updateCheckLimit}
	req, err := http.NewRequest(http.MethodGet, updateTagsURL, nil)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LiMe/"+version.Version)

	resp, err := client.Do(req)
	if err != nil {
		info.Error = "无法访问 GitHub"
		return info
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		info.Error = "GitHub 返回 " + resp.Status
		return info
	}

	var tags []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		info.Error = "解析版本信息失败"
		return info
	}

	// tags 接口不保证顺序，自己挑语义版本最大的。
	var best [3]int
	var bestName string
	for _, t := range tags {
		v, ok := parseVersion(t.Name)
		if !ok {
			continue
		}
		if bestName == "" || compareVersion(v, best) > 0 {
			best, bestName = v, t.Name
		}
	}
	if bestName == "" {
		info.Error = "没有找到版本标签"
		return info
	}
	info.Latest = bestName
	info.URL = "https://github.com/Anboyyt/LiMe/releases/tag/" + bestName
	info.HasUpdate = versionNewer(version.Version, info.Latest)
	return info
}

func compareVersion(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// versionNewer 比较 v1.6.3 这类标签。开发构建（dev）不提示。
func versionNewer(current, latest string) bool {
	if current == "" || current == "dev" {
		return false
	}
	cur, ok1 := parseVersion(current)
	lat, ok2 := parseVersion(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if lat[i] != cur[i] {
			return lat[i] > cur[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	// 去掉 -rc1 / +build 这类后缀
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
