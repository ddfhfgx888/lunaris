package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 人机校验：只保护公开表单接口（密码登录、注册、发验证码、忘记密码）。
// 支持 Cloudflare Turnstile、Google reCAPTCHA v2、hCaptcha、Yandex SmartCaptcha、
// 阿里云验证码 2.0（aliyun）、腾讯云天御验证码 TCaptcha（tencent）。
// 未启用时完全跳过。令牌可放在 JSON 字段 cfTurnstileToken 或请求头 X-Turnstile-Token。
// 上游不可达（超时、网络错误、5xx）时按设置 failOpen 决定放行还是拒绝（默认拒绝）。

var (
	turnstileVerifyURL     = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileHosts         = map[string]bool{"challenges.cloudflare.com": true}
	aliyunCaptchaEndpoint  = "https://captcha.cn-shanghai.aliyuncs.com/"
	tencentCaptchaEndpoint = "https://captcha.tencentcloudapi.com/"
	turnstileTimeout       = 5 * time.Second
)

type turnstileResult int

const (
	tsPass turnstileResult = iota
	tsFail
	tsUnavailable
)

func (s *Server) turnstileVerify(ctx context.Context, secret, token, ip string) turnstileResult {
	return s.verifyCaptcha(ctx, "", secret, token, ip, "")
}

func captchaSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256Bytes(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) verifyAliyunCaptcha(ctx context.Context, secret, token, siteKey string) turnstileResult {
	// secret 格式：AccessKeyId:AccessKeySecret
	// siteKey 格式：Prefix:SceneId（或仅 SceneId）
	akID, akSecret, ok := strings.Cut(strings.TrimSpace(secret), ":")
	akID, akSecret = strings.TrimSpace(akID), strings.TrimSpace(akSecret)
	if !ok || akID == "" || akSecret == "" {
		return tsFail
	}
	sceneID := strings.TrimSpace(siteKey)
	if _, sc, hasPrefix := strings.Cut(sceneID, ":"); hasPrefix && strings.TrimSpace(sc) != "" {
		sceneID = strings.TrimSpace(sc)
	}
	u, err := url.Parse(aliyunCaptchaEndpoint)
	if err != nil {
		return tsUnavailable
	}
	q := url.Values{}
	q.Set("CaptchaVerifyParam", token)
	if sceneID != "" {
		q.Set("SceneId", sceneID)
	}
	canonicalQuery := strings.ReplaceAll(q.Encode(), "+", "%20")
	reqURL := aliyunCaptchaEndpoint
	if canonicalQuery != "" {
		sep := "?"
		if strings.Contains(reqURL, "?") {
			sep = "&"
		}
		reqURL += sep + canonicalQuery
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	nonce := randomHex(12)
	bodyHash := captchaSHA256Hex(nil)
	signedHeaders := "host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-signature-nonce;x-acs-version"
	canonicalHeaders := "host:" + u.Host + "\n" +
		"x-acs-action:VerifyIntelligentCaptcha\n" +
		"x-acs-content-sha256:" + bodyHash + "\n" +
		"x-acs-date:" + now + "\n" +
		"x-acs-signature-nonce:" + nonce + "\n" +
		"x-acs-version:2023-03-05\n"
	canonicalPath := u.Path
	if canonicalPath == "" {
		canonicalPath = "/"
	}
	canonicalReq := "POST\n" + canonicalPath + "\n" + canonicalQuery + "\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + bodyHash
	stringToSign := "ACS3-HMAC-SHA256\n" + captchaSHA256Hex([]byte(canonicalReq))
	sig := hex.EncodeToString(hmacSHA256Bytes([]byte(akSecret), stringToSign))
	authHeader := "ACS3-HMAC-SHA256 Credential=" + akID + ",SignedHeaders=" + signedHeaders + ",Signature=" + sig

	ctx, cancel := context.WithTimeout(ctx, turnstileTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	req.Header.Set("Host", u.Host)
	req.Header.Set("x-acs-action", "VerifyIntelligentCaptcha")
	req.Header.Set("x-acs-version", "2023-03-05")
	req.Header.Set("x-acs-date", now)
	req.Header.Set("x-acs-signature-nonce", nonce)
	req.Header.Set("x-acs-content-sha256", bodyHash)
	req.Header.Set("Authorization", authHeader)

	client := netguard.Client(turnstileTimeout, s.AllowPrivateNet)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("阿里云验证码校验失败：%v", err)
		return tsUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		log.Printf("阿里云验证码校验返回 HTTP %d", resp.StatusCode)
		return tsUnavailable
	}
	var out struct {
		Success bool `json:"Success"`
		Result  struct {
			VerifyResult bool `json:"VerifyResult"`
		} `json:"Result"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil {
		return tsUnavailable
	}
	if resp.StatusCode == 200 && out.Success && out.Result.VerifyResult {
		return tsPass
	}
	return tsFail
}

func (s *Server) verifyTencentCaptcha(ctx context.Context, secret, token, ip, siteKey string) turnstileResult {
	// secret 格式：SecretId:SecretKey:AppSecretKey
	// siteKey 格式：CaptchaAppId（数字）
	// token 格式：JSON {"ticket":"...","randstr":"..."}
	parts := strings.SplitN(strings.TrimSpace(secret), ":", 3)
	if len(parts) != 3 {
		return tsFail
	}
	secretID, secretKey, appSecretKey := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
	appID, err := strconv.ParseUint(strings.TrimSpace(siteKey), 10, 64)
	if err != nil || secretID == "" || secretKey == "" || appSecretKey == "" {
		return tsFail
	}
	var tok struct {
		Ticket  string `json:"ticket"`
		Randstr string `json:"randstr"`
	}
	if json.Unmarshal([]byte(token), &tok) != nil || strings.TrimSpace(tok.Ticket) == "" || strings.TrimSpace(tok.Randstr) == "" {
		return tsFail
	}
	if ip == "" {
		ip = "127.0.0.1"
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"CaptchaType":  9,
		"Ticket":       tok.Ticket,
		"UserIp":       ip,
		"Randstr":      tok.Randstr,
		"CaptchaAppId": appID,
		"AppSecretKey": appSecretKey,
	})
	u, err := url.Parse(tencentCaptchaEndpoint)
	if err != nil {
		return tsUnavailable
	}
	ts := time.Now().UTC()
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	date := ts.Format("2006-01-02")
	service := "captcha"
	contentType := "application/json; charset=utf-8"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + u.Host + "\nx-tc-action:describecaptcharesult\n"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalReq := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + captchaSHA256Hex(payloadBytes)
	credScope := date + "/" + service + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + tsStr + "\n" + credScope + "\n" + captchaSHA256Hex([]byte(canonicalReq))
	secretDate := hmacSHA256Bytes([]byte("TC3"+secretKey), date)
	secretService := hmacSHA256Bytes(secretDate, service)
	secretSigning := hmacSHA256Bytes(secretService, "tc3_request")
	sig := hex.EncodeToString(hmacSHA256Bytes(secretSigning, stringToSign))
	authHeader := "TC3-HMAC-SHA256 Credential=" + secretID + "/" + credScope + ", SignedHeaders=" + signedHeaders + ", Signature=" + sig

	ctx, cancel := context.WithTimeout(ctx, turnstileTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, tencentCaptchaEndpoint, bytes.NewReader(payloadBytes))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Host", u.Host)
	req.Header.Set("X-TC-Action", "DescribeCaptchaResult")
	req.Header.Set("X-TC-Version", "2019-07-22")
	req.Header.Set("X-TC-Timestamp", tsStr)
	req.Header.Set("Authorization", authHeader)

	client := netguard.Client(turnstileTimeout, s.AllowPrivateNet)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("腾讯云验证码校验失败：%v", err)
		return tsUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		log.Printf("腾讯云验证码校验返回 HTTP %d", resp.StatusCode)
		return tsUnavailable
	}
	var out struct {
		Response struct {
			CaptchaCode int `json:"CaptchaCode"`
		} `json:"Response"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil {
		return tsUnavailable
	}
	if resp.StatusCode == 200 && out.Response.CaptchaCode == 1 {
		return tsPass
	}
	return tsFail
}

func (s *Server) verifyCaptcha(ctx context.Context, provider, secret, token, ip, siteKey string) turnstileResult {
	if provider == "aliyun" {
		return s.verifyAliyunCaptcha(ctx, secret, token, siteKey)
	}
	if provider == "tencent" {
		return s.verifyTencentCaptcha(ctx, secret, token, ip, siteKey)
	}
	endpoint := turnstileVerifyURL
	switch provider {
	case "recaptcha":
		endpoint = "https://www.google.com/recaptcha/api/siteverify"
	case "hcaptcha":
		endpoint = "https://api.hcaptcha.com/siteverify"
	case "smartcaptcha":
		endpoint = "https://smartcaptcha.cloud.yandex.ru/validate"
	case "":
		u, err := url.Parse(turnstileVerifyURL)
		if err != nil || !turnstileHosts[u.Host] {
			return tsUnavailable
		}
	default:
		return tsFail
	}
	ctx, cancel := context.WithTimeout(ctx, turnstileTimeout)
	defer cancel()
	form := url.Values{"secret": {secret}, "response": {token}}
	if ip != "" {
		form.Set("remoteip", ip)
	}
	if provider == "smartcaptcha" {
		form = url.Values{"secret": {secret}, "token": {token}, "ip": {ip}}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := netguard.Client(turnstileTimeout, s.AllowPrivateNet)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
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
		Status     string
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil {
		return tsUnavailable
	}
	if resp.StatusCode == 200 && ((provider == "smartcaptcha" && out.Status == "ok") || (provider != "smartcaptcha" && out.Success)) {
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
		if cfg.Enabled {
			writeErr(w, 503, "auth.turnstile_failed", "人机验证配置异常")
			return false
		}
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
	switch s.verifyCaptcha(r.Context(), cfg.Provider, secret, token, clientIP(r), cfg.SiteKey) {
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
func (s *Server) turnstileWidget(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := s.turnstileCfg(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		writeErr(w, http.StatusNotFound, "auth.turnstile_disabled", "未启用人机验证")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' https://challenges.cloudflare.com https://www.google.com https://www.gstatic.com https://hcaptcha.com https://*.hcaptcha.com https://smartcaptcha.cloud.yandex.ru https://o.alicdn.com https://g.alicdn.com https://turing.captcha.qcloud.com https://*.captcha.qcloud.com https://*.gtimg.com; frame-src https://challenges.cloudflare.com https://www.google.com https://www.gstatic.com https://hcaptcha.com https://*.hcaptcha.com https://smartcaptcha.cloud.yandex.ru https://*.aliyuncs.com https://*.alicdn.com https://*.captcha.qcloud.com; style-src 'unsafe-inline' https://o.alicdn.com https://g.alicdn.com https://*.captcha.qcloud.com; img-src https: data:; connect-src https://challenges.cloudflare.com https://www.google.com https://www.gstatic.com https://hcaptcha.com https://*.hcaptcha.com https://smartcaptcha.cloud.yandex.ru https://*.aliyuncs.com https://*.captcha.qcloud.com")
	w.Header().Set("Referrer-Policy", "no-referrer")

	doneJS := `function done(t){try{if(window.LunarisBridge&&window.LunarisBridge.onTurnstileToken){window.LunarisBridge.onTurnstileToken(t);return}}catch(e){}try{if(window.chrome&&window.chrome.webview){window.chrome.webview.postMessage({turnstileToken:t});return}}catch(e){}location.href='lunaris://turnstile#token='+encodeURIComponent(t)}`

	if cfg.Provider == "tencent" {
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>人机验证</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#fff;color:#191919}@media(prefers-color-scheme:dark){body{background:#262624;color:#eee}}button{padding:10px 18px;border-radius:10px;border:1px solid #ccc;background:#191919;color:#fff;font-size:14px;cursor:pointer}</style></head>
<body><div style="text-align:center"><p>请完成腾讯云安全验证</p><button id="btn" type="button">点击开始验证</button></div>
<script src="https://turing.captcha.qcloud.com/TCaptcha.js"></script>
<script>`+doneJS+`
function openCap(){try{var cap=new TencentCaptcha(`+jsJSONString(cfg.SiteKey)+`,function(res){if(res&&res.ret===0&&res.ticket){done(JSON.stringify({ticket:res.ticket,randstr:res.randstr||''}))}else{document.querySelector('p').textContent='验证未完成，请点击按钮重试'}});cap.show()}catch(e){document.querySelector('p').textContent='验证组件加载失败，请重试'}}
document.getElementById('btn').onclick=openCap;window.onload=openCap;
</script></body></html>`)
		return
	}
	if cfg.Provider == "aliyun" {
		prefix, sceneID, _ := strings.Cut(strings.TrimSpace(cfg.SiteKey), ":")
		if sceneID == "" {
			sceneID, prefix = prefix, ""
		}
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>人机验证</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#fff;color:#191919}@media(prefers-color-scheme:dark){body{background:#262624;color:#eee}}button{padding:10px 18px;border-radius:10px;border:1px solid #ccc;background:#191919;color:#fff;font-size:14px;cursor:pointer}</style>
<script>window.AliyunCaptchaConfig={region:'cn',prefix:`+jsJSONString(prefix)+`};</script>
<script src="https://o.alicdn.com/captcha-frontend/aliyunCaptcha/AliyunCaptcha.js"></script></head>
<body><div style="text-align:center"><p>请完成阿里云安全验证</p><div id="w"></div><button id="btn" type="button">点击完成验证</button></div>
<script>`+doneJS+`
window.onload=function(){if(window.initAliyunCaptcha){window.initAliyunCaptcha({SceneId:`+jsJSONString(sceneID)+`,mode:'popup',element:'#w',button:'#btn',captchaVerifyCallback:function(param){done(param);return{captchaResult:true,bizResult:true}},onBizResultCallback:function(){}})}};
</script></body></html>`)
		return
	}

	script, render := "https://challenges.cloudflare.com/turnstile/v0/api.js?onload=onTs&render=explicit", "turnstile.render(document.getElementById('w'),"
	switch cfg.Provider {
	case "recaptcha":
		script = "https://www.google.com/recaptcha/api.js?onload=onTs&render=explicit"
		render = "grecaptcha.render(document.getElementById('w'),"
	case "hcaptcha":
		script = "https://js.hcaptcha.com/1/api.js?onload=onTs&render=explicit"
		render = "hcaptcha.render(document.getElementById('w'),"
	case "smartcaptcha":
		script = "https://smartcaptcha.cloud.yandex.ru/captcha.js?render=onload&onload=onTs"
		render = "smartCaptcha.render(document.getElementById('w'),"
	}
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>人机验证</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#fff;color:#191919}@media(prefers-color-scheme:dark){body{background:#262624;color:#eee}}p{font-size:14px;text-align:center}</style></head>
<body><div><p>请完成人机验证</p><div id="w"></div></div>
<script>`+doneJS+`
window.onTs=function(){`+render+`{sitekey:`+jsJSONString(cfg.SiteKey)+`,callback:done,'error-callback':function(){document.querySelector('p').textContent='验证失败，请返回重试'}})};
</script>
<script src="`+script+`" async defer></script>
</body></html>`)
}

func jsJSONString(v string) string {
	b, _ := json.Marshal(v) // json.Marshal 会把 < > & 转成 < 等，放进 <script> 安全（站点密钥保存时也已限制字符）
	return string(b)
}
