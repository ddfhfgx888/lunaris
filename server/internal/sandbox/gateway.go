package sandbox

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// 沙箱出站方案：沙箱默认没有网络。运行在沙箱里的编码代理（Pi）只需要访问 Lunaris 的 /v1，
// 因此 sandbox-agent 在宿主上额外监听一个“Lunaris 转发”端口（只绑定在沙箱专用 Docker 内部网络的网关地址上），
// 容器加入该内部网络（docker network create --internal：没有外网路由，只能访问宿主上的这个端口），
// 把 OPENAI_BASE_URL 指向 http://<网关地址>:<端口>/v1。转发只放行：
//   - POST /v1/chat/completions、GET /v1/models（其它路径一律 404）；
//   - Authorization 必须是代理令牌（Bearer lxa-…）：个人 API Key、登录令牌都不转发；
//   - 只转发必要的请求头，请求体上限 8MB，流式响应立即刷新。

// NewGatewayProxy 返回转发到 upstream（Lunaris 后端根地址，如 http://10.77.0.1:8080）的处理器。
func NewGatewayProxy(upstream string) (http.Handler, error) {
	u, err := url.Parse(strings.TrimRight(upstream, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, err
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			in := pr.In.Header
			out := http.Header{}
			for _, k := range []string{"Authorization", "Content-Type", "Accept", "X-Lunaris-Source"} {
				if v := in.Get(k); v != "" {
					out.Set(k, v)
				}
			}
			pr.Out.Header = out
		},
		FlushInterval: -1,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed := (r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions") || (r.Method == http.MethodGet && r.URL.Path == "/v1/models")
		if !allowed {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer lxa-") {
			http.Error(w, `{"error":{"message":"只转发代理令牌的请求","type":"authentication_error","code":"invalid_api_key"}}`, http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		r.URL.RawQuery = ""
		rp.ServeHTTP(w, r)
	}), nil
}
