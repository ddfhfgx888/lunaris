package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// Cloudflare Turnstile 人机校验：只保护公开表单接口（密码登录、注册、发验证码、忘记密码）。
// 未启用时完全跳过。令牌可放在 JSON 字段 cfTurnstileToken 或请求头 X-Turnstile-Token。
// Cloudflare 不可达（超时、网络错误、5xx）时按设置 failOpen 决定放行还是拒绝（默认拒绝）。

var (
	turnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileHosts     = map[string]bool{"challenges.cloudflare.com": true}
	turnstileTimeout   = 5 * time.Second
)

type turnstileResult int

const (
	tsPass turnstileResult = iota
	tsFail
	tsUnavailable
)

func (s *Server) turnstileVerify(ctx context.Context, secret, token, ip string) turnstileResult {
	u, err := url.Parse(turnstileVerifyURL)
	if err != nil || !turnstileHosts[u.Host] {
		return tsUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, turnstileTimeout)
	defer cancel()
	form := url.Values{"secret": {secret}, "response": {token}}
	if ip != "" {
		form.Set("remoteip", ip)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, turnstileVerifyURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := netguard.Client(turnstileTimeout, s.AllowPrivateNet).Do(req)
	if err != nil {
		log.Printf("Turnstile 校验请求失败：%v", err)
		return tsUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		log.Printf("Turnstile 校验返回 HTTP %d", resp.StatusCode)
		return tsUnavailable
	}
	var out struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil {
		return tsUnavailable
	}
	if out.Success {
		return tsPass
	}
	for _, c := range out.ErrorCodes {
		if c == "internal-error" {
			return tsUnavailable
		}
	}
	return tsFail
}

// turnstileGate 在启用时校验令牌；不通过时写好错误响应并返回 false。
func (s *Server) turnstileGate(w http.ResponseWriter, r *http.Request, token string) bool {
	cfg, secret, ok := s.turnstileCfg(r.Context())
	if !ok {
		return true
	}
	if token == "" {
		token = r.Header.Get("X-Turnstile-Token")
	}
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 4096 {
		writeErr(w, http.StatusForbidden, "auth.turnstile_failed", "人机验证未通过，请完成验证后重试")
		return false
	}
	switch s.turnstileVerify(r.Context(), secret, token, clientIP(r)) {
	case tsPass:
		return true
	case tsUnavailable:
		if cfg.FailOpen {
			log.Printf("Turnstile 不可用，按设置放行（fail-open）")
			return true
		}
		writeErr(w, http.StatusServiceUnavailable, "auth.turnstile_failed", "人机验证服务暂时不可用，请稍后重试")
		return false
	default:
		writeErr(w, http.StatusForbidden, "auth.turnstile_failed", "人机验证未通过，请刷新验证后重试")
		return false
	}
}

// turnstileWidget：GET /auth/turnstile/widget —— 给原生客户端（Android / Windows）在 WebView 里加载的验证页。
// 页面来自本站域名（Turnstile 站点密钥绑定的主机名），完成后通过以下任一方式把令牌交给原生端：
//   - window.LunarisBridge.onTurnstileToken(token)（Android addJavascriptInterface）
//   - window.chrome.webview.postMessage({turnstileToken})（WebView2）
//   - 跳转到 lunaris://turnstile#token=…（兜底，原生端拦截导航）
func (s *Server) turnstileWidget(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := s.turnstileCfg(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		writeErr(w, http.StatusNotFound, "auth.turnstile_disabled", "未启用人机验证")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; style-src 'unsafe-inline'; connect-src https://challenges.cloudflare.com")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>人机验证</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#fff;color:#191919}@media(prefers-color-scheme:dark){body{background:#262624;color:#eee}}p{font-size:14px;text-align:center}</style></head>
<body><div><p>请完成人机验证</p><div id="w"></div></div>
<script>
function done(t){try{if(window.LunarisBridge&&window.LunarisBridge.onTurnstileToken){window.LunarisBridge.onTurnstileToken(t);return}}catch(e){}
try{if(window.chrome&&window.chrome.webview){window.chrome.webview.postMessage({turnstileToken:t});return}}catch(e){}
location.href='lunaris://turnstile#token='+encodeURIComponent(t)}
window.onTs=function(){turnstile.render('#w',{sitekey:`+jsJSONString(cfg.SiteKey)+`,callback:done,'error-callback':function(){document.querySelector('p').textContent='验证失败，请返回重试'}})};
</script>
<script src="https://challenges.cloudflare.com/turnstile/v0/api.js?onload=onTs&render=explicit" async defer></script>
</body></html>`)
}

func jsJSONString(v string) string {
	b, _ := json.Marshal(v) // json.Marshal 会把 < > & 转成 < 等，放进 <script> 安全（站点密钥保存时也已限制字符）
	return string(b)
}
