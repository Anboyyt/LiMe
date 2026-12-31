package api

import "net/http"

// contentSecurityPolicy 是给两套内嵌界面（/、/app/、/web/）下的策略。
//
//	script-src 'self'            内联脚本已拆到 /app/theme.js、/app/boot-guard.js；
//	                             图片的 onload/onerror 内联属性改由 JS 委托处理。
//	style-src  'self' 'unsafe-inline'  页面大量使用 style="..." 属性（主题色、进度条宽度）。
//	img-src    'self' data: blob: https:  同源图片 + 少量 data: 背景图；放行 https: 兼容外链海报。
//	media-src  'self' blob: https: http:  网页播放器直连 CDN 时是跨源 https 地址。
//	connect-src 'self'           版面上所有 fetch/api 都是同源。
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https:; " +
	"media-src 'self' blob: https: http:; " +
	"connect-src 'self'; " +
	"font-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'self'"

// withSecurityHeaders 给所有响应补上安全响应头。放在中间件链最外层，
// 让静态页、接口、错误响应都带上同一套头部。
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
