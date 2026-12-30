// Package setup 是还没有数据库时的“初始化模式”：只提供向导需要的接口；另提供可选的网页静态文件服务。
package setup

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// Connect 用连接串打开数据库并完成迁移与切换；test 为 true 时只测试连接。
type Connect func(ctx context.Context, url string, test bool) error

// Handler 返回初始化模式的 API。token 是启动日志里打印的一次性令牌。
func Handler(token string, connect Connect) http.Handler {
	var mu sync.Mutex
	done := false
	fails := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "setup"})
	})
	mux.HandleFunc("GET /api/v1/bootstrap", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"brand": map[string]any{"name": "Lunaris"}, "registration": "closed",
			"modelsConfigured": false, "needsSetup": true, "setupWizard": true, "needsDatabase": true})
	})
	mux.HandleFunc("GET /api/v1/setup/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"needsSetup": true, "needsDatabase": true})
	})
	mux.HandleFunc("POST /api/v1/setup/database", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
			URL   string `json:"url"`
			Test  bool   `json:"test"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if done {
			writeErr(w, http.StatusConflict, "setup.done", "数据库已经配置")
			return
		}
		if fails >= 10 { // 猜令牌：整个进程锁定，重启后换新令牌
			writeErr(w, http.StatusTooManyRequests, "setup.locked", "尝试次数过多，请重启服务后使用新令牌")
			return
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Token)), []byte(token)) != 1 {
			fails++
			writeErr(w, http.StatusForbidden, "setup.token", "初始化令牌不正确，请查看服务启动日志")
			return
		}
		url := strings.TrimSpace(in.URL)
		if !strings.HasPrefix(url, "postgres://") && !strings.HasPrefix(url, "postgresql://") {
			writeErr(w, http.StatusBadRequest, "setup.database", "连接串应形如 postgres://用户:密码@主机:5432/库名")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		if err := connect(ctx, url, in.Test); err != nil {
			msg := strings.ReplaceAll(err.Error(), url, "<连接串>")
			if len(msg) > 300 {
				msg = msg[:300]
			}
			writeErr(w, http.StatusBadRequest, "setup.database", "连接失败："+msg)
			return
		}
		done = !in.Test
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	return i18n.Middleware(mux)
}

// Web 在 api 之外提供构建好的网页：/app/…（单页应用回退到 index.html）。根路径与对外发出的链接
// （/?invite=、/invite/<码>、/share/<码>、/login#reset=…）跳到 /app/ 下的同名页面，保留查询参数。dir 为空时原样返回 api。
// site 为 true 时根路径也交给 api（那里决定显示官网还是进入应用，见 httpapi.WithSite）。
func Web(dir string, api http.Handler, site bool) http.Handler {
	if dir == "" {
		return api
	}
	files := http.Dir(dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			api.ServeHTTP(w, r)
			return
		}
		switch {
		case p == "/" && !site || p == "/app" || p == "/login" || p == "/admin" || p == "/admin/" || p == "/staff" || p == "/staff/" || p == "/support-desk" || p == "/support-desk/" || strings.HasPrefix(p, "/invite/") || strings.HasPrefix(p, "/share/"):
			trimmed := strings.TrimRight(strings.TrimPrefix(p, "/app"), "/")
			if trimmed == "" {
				trimmed = "/"
			}
			to := url.URL{Path: "/app" + trimmed, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, to.String(), http.StatusFound)
		case strings.HasPrefix(p, "/app/"), p == "/device": // /device：终端授权页，前端按路径识别
			name := path.Clean("/" + strings.TrimPrefix(p, "/app/"))
			if f, err := files.Open(name); err == nil {
				st, err := f.Stat()
				f.Close()
				if err == nil && !st.IsDir() {
					if strings.HasPrefix(name, "/assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(name)))
					return
				}
			}
			index, err := os.ReadFile(filepath.Join(dir, "index.html"))
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(index)
		default:
			api.ServeHTTP(w, r)
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	writeJSON(w, code, map[string]string{"code": errCode, "message": i18n.For(w, msg)})
}
