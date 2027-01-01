package httpapi

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// 官网：随网页一起构建到 <WebDir>/site 的静态页面（源码在 web/site）。
// 页面里的产品名写作 siteBrandWord，返回时换成后台设置的品牌名，搜索引擎和没有脚本的访客看到的也是运营方自己的名字。
// 设置 website = {"enabled": false} 时官网关闭，根路径直接进入应用。

const siteBrandWord = "Lunaris"

// WithSite 在 next 之外提供官网。webDir 里没有 site 目录时只负责把 / 跳到应用。
func WithSite(d Deps, webDir string, next http.Handler) http.Handler {
	if webDir == "" {
		return next
	}
	s := &Server{Deps: d}
	dir := filepath.Join(webDir, "site")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method != http.MethodGet && r.Method != http.MethodHead || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/s/") {
			next.ServeHTTP(w, r)
			return
		}
		clean := path.Clean("/" + p)
		if strings.HasPrefix(clean, "/site-assets/") || clean == "/install.sh" || clean == "/install.ps1" || strings.HasPrefix(clean, "/download/cli/") {
			if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(clean))); err != nil || st.IsDir() {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("v") != "" { // 页面引用时带内容哈希
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(clean)))
			return
		}
		page, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(clean), "index.html"))
		if clean != "/" && err != nil {
			next.ServeHTTP(w, r)
			return
		}
		// 邀请、推荐等带参数的根链接一直属于应用；还没初始化的实例先走向导
		if err != nil || clean == "/" && !siteQuery(r.URL.Query()) || !s.siteEnabled(r.Context()) || s.RequireSetup && !s.initialized(r.Context()) {
			to := url.URL{Path: "/app/"}
			if clean == "/" {
				to.RawQuery = r.URL.RawQuery
			}
			http.Redirect(w, r, to.String(), http.StatusFound)
			return
		}
		if clean != "/" && !strings.HasSuffix(p, "/") {
			http.Redirect(w, r, (&url.URL{Path: clean + "/", RawQuery: r.URL.RawQuery}).String(), http.StatusFound)
			return
		}
		body := string(page)
		if name := s.brandName(r.Context()); name != siteBrandWord {
			body = strings.ReplaceAll(body, siteBrandWord, html.EscapeString(name))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write([]byte(body))
	})
}

// siteQuery：根路径上只有统计参数（utm_*）时仍显示官网。
func siteQuery(q url.Values) bool {
	for k := range q {
		if !strings.HasPrefix(k, "utm_") {
			return false
		}
	}
	return true
}

func (s *Server) siteEnabled(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='website'`).Scan(&v) != nil {
		return true
	}
	return websiteOn(v)
}

func websiteOn(v json.RawMessage) bool {
	var m struct {
		Enabled *bool `json:"enabled"`
	}
	return json.Unmarshal(v, &m) != nil || m.Enabled == nil || *m.Enabled
}
