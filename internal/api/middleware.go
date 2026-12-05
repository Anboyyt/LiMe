package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"
)

// recoveryWriter 记录响应是否已经发出，panic 后才知道还能不能补 500。
type recoveryWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *recoveryWriter) WriteHeader(code int) {
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *recoveryWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

// Hijack 让 WebSocket 升级仍然可用（/socket 走这条）。
func (w *recoveryWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return h.Hijack()
}

func (w *recoveryWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.wrote = true
		f.Flush()
	}
}

// withRecovery 捕获 handler panic，回 500 并记录堆栈。
// net/http 自带的 recover 只会断开连接：客户端拿到空响应，日志里也没有堆栈。
func withRecovery(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &recoveryWriter{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			// net/http 用它主动中断连接（客户端断开），不是 bug。
			if v == http.ErrAbortHandler {
				panic(v)
			}
			log.Error("panic in handler",
				"method", r.Method,
				"path", r.URL.Path,
				"panic", fmt.Sprint(v),
				"stack", string(debug.Stack()),
			)
			if !rw.wrote {
				writeError(rw, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(rw, r)
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers",
				"Authorization, Content-Type, X-Emby-Authorization, X-Emby-Token, "+
					"X-MediaBrowser-Token, X-Emby-Client, X-Emby-Device-Name")
			w.Header().Set("Access-Control-Expose-Headers",
				"Content-Range, Content-Length, Accept-Ranges, Location, X-Emby-Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type ctxKey int

const embyCompatKey ctxKey = iota

// isEmbyCompat 表示请求走了 /emby/ 前缀，按 Emby 的口径应答。
func isEmbyCompat(r *http.Request) bool {
	v, _ := r.Context().Value(embyCompatKey).(bool)
	return v
}

// canonicalTop 把客户端大小写不一致的首段统一成路由注册的形式。
// 实测部分播放器会请求 /emby/videos/.../stream.mkv，大小写不匹配会 404。
var canonicalTop = map[string]string{
	"videos":       "Videos",
	"audio":        "Audio",
	"items":        "Items",
	"shows":        "Shows",
	"users":        "Users",
	"library":      "Library",
	"sessions":     "Sessions",
	"system":       "System",
	"branding":     "Branding",
	"quickconnect": "QuickConnect",
	"auth":         "Auth",
}

func canonicalAPIPath(path string) string {
	if path == "" || path == "/" {
		return path
	}
	rest := strings.TrimPrefix(path, "/")
	seg, tail, _ := strings.Cut(rest, "/")
	canon, ok := canonicalTop[strings.ToLower(seg)]
	if !ok {
		return path
	}
	if tail == "" {
		return "/" + canon
	}
	return "/" + canon + "/" + tail
}

// stripEmbyPrefix 兼容 Emby 风格的 /emby/... 前缀。
// Emby 客户端（以及 PanSave 这类按 Emby 实现的服务）会把 API 放在 /emby 下，
// 这里统一去掉前缀后再交给路由。
func stripEmbyPrefix(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		emby := false
		// 客户端地址里已经带 /emby 时可能拼成 /emby/emby/...，循环去掉所有重复前缀。
	loop:
		for {
			switch {
			case path == "/emby":
				path, emby = "/", true
			case strings.HasPrefix(path, "/emby/"):
				path, emby = strings.TrimPrefix(path, "/emby"), true
			default:
				break loop
			}
		}

		path = canonicalAPIPath(path)
		if !emby && path == r.URL.Path {
			next.ServeHTTP(w, r)
			return
		}

		ctx := r.Context()
		if emby {
			ctx = context.WithValue(ctx, embyCompatKey, true)
		}
		r2 := r.Clone(ctx)
		r2.URL.Path = path
		r2.URL.RawPath = ""
		next.ServeHTTP(w, r2)
	})
}

// noCache 让内嵌静态文件每次都回源校验，避免升级后仍加载旧 JS/CSS。
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// 关键请求即使没开 LIME_HTTP_LOG 也记一条：下载失败、起播 4xx/5xx
// 是排障最常查的，但 /Items/ 以前整个被排除，出问题只剩黑盒。
func alwaysLoggable(path string) bool {
	return strings.HasSuffix(path, "/Download") || strings.HasSuffix(path, "/File") ||
		strings.HasSuffix(path, "/download") || strings.HasSuffix(path, "/file")
}

func isStreamPath(path string) bool {
	return strings.Contains(path, "/stream") || strings.HasSuffix(path, "/original")
}

var requestSeq uint64

func newRequestID() string {
	return fmt.Sprintf("%x-%x", time.Now().UnixNano(), atomic.AddUint64(&requestSeq, 1))
}

func withLogging(log *slog.Logger, verbose bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if requestID == "" {
			requestID = newRequestID()
		}
		w.Header().Set("X-Request-Id", requestID)
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)

		path := r.URL.Path
		dur := time.Since(start)
		httpErr := sw.status >= http.StatusBadRequest
		slow := dur > 2*time.Second
		adminWrite := strings.HasPrefix(path, "/web/api/") &&
			r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		// 静态资源和健康检查正常时不刷日志；健康检查失败仍要留证据。
		quiet := sw.status < http.StatusBadRequest &&
			(strings.HasPrefix(path, "/health") || strings.HasPrefix(path, "/app/") ||
				strings.HasPrefix(path, "/web/style.css") || strings.HasPrefix(path, "/web/app.js"))
		// 串流请求量大，只在出错时记录，避免正常播放把日志刷满。
		streamErr := isStreamPath(path) && httpErr
		if !quiet && (verbose || alwaysLoggable(path) || streamErr || httpErr || slow || adminWrite) {
			level := slog.LevelInfo
			if sw.status >= http.StatusInternalServerError {
				level = slog.LevelWarn
			}
			log.Log(r.Context(), level, "http", "event", "http.request",
				"request_id", requestID,
				"method", r.Method,
				"path", path,
				"query", loggableQuery(r),
				"status", sw.status,
				"bytes", sw.bytes,
				"dur", dur.Round(time.Millisecond).String(),
				"slow", slow,
				"ip", clientIP(r),
				"ua", r.UserAgent(),
			)
			return
		}
		log.Debug("http", "event", "http.request",
			"request_id", requestID,
			"method", r.Method,
			"path", path,
			"status", sw.status,
			"bytes", sw.bytes,
			"dur", dur.Round(time.Millisecond).String(),
		)
	})
}

// queryAliases 把 Jellyfin 官方的 camelCase 查询参数补一份 PascalCase 别名。
// LiMe 内部大量 handler 按 PascalCase 读取；Infuse 8.x 发的是 parentId、
// includeItemTypes、fields 这类 camelCase，不补会退化成全库查询（很慢）
// 甚至忽略分页/筛选条件。
var queryAliases = map[string]string{
	"parentId":               "ParentId",
	"recursive":              "Recursive",
	"includeItemTypes":       "IncludeItemTypes",
	"excludeItemTypes":       "ExcludeItemTypes",
	"limit":                  "Limit",
	"startIndex":             "StartIndex",
	"sortBy":                 "SortBy",
	"sortOrder":              "SortOrder",
	"searchTerm":             "SearchTerm",
	"includePeople":          "IncludePeople",
	"includeMedia":           "IncludeMedia",
	"fields":                 "Fields",
	"filters":                "Filters",
	"isFavorite":             "IsFavorite",
	"isPlayed":               "IsPlayed",
	"isResumable":            "IsResumable",
	"genres":                 "Genres",
	"genreIds":               "GenreIds",
	"years":                  "Years",
	"officialRatings":        "OfficialRatings",
	"person":                 "Person",
	"personIds":              "PersonIds",
	"seasonId":               "SeasonId",
	"seriesId":               "SeriesId",
	"groupItems":             "GroupItems",
	"mediaTypes":             "MediaTypes",
	"enableImages":           "EnableImages",
	"imageTypeLimit":         "ImageTypeLimit",
	"enableImageTypes":       "EnableImageTypes",
	"enableUserData":         "EnableUserData",
	"enableTotalRecordCount": "EnableTotalRecordCount",
	"mediaSourceId":          "MediaSourceId",
	"includeExternalContent": "IncludeExternalContent",
}

func withQueryAliases(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		changed := false
		for camel, pascal := range queryAliases {
			if q.Get(pascal) != "" {
				continue
			}
			if v := q.Get(camel); v != "" {
				q.Set(pascal, v)
				changed = true
			}
		}
		if changed {
			r.URL.RawQuery = q.Encode()
		}
		next.ServeHTTP(w, r)
	})
}

// loggableQuery 只保留排障需要的查询参数，避免把 api_key / token 写进日志。
func loggableQuery(r *http.Request) string {
	keys := []string{
		"ParentId", "Recursive", "IncludeItemTypes", "ExcludeItemTypes",
		"Limit", "StartIndex", "SortBy", "SortOrder", "SearchTerm",
		"Filters", "IsFavorite", "Fields",
	}
	q := r.URL.Query()
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if v := q.Get(k); v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, "&")
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

// Hijack 让 WebSocket 升级能穿过日志中间件。
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack unsupported")
	}
	return h.Hijack()
}
