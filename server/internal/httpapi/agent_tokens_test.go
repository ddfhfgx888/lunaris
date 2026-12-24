package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type agentTok struct {
	ID, Token, RefreshToken, Scope, Kind string
	ChatID                               *string
	CapAmount                            float64
	ExpiresIn                            int
}

func TestAgentTokenLifecycle(t *testing.T) {
	e, _, tok, chat := scriptEnv(t)
	var uid string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&uid)

	// 校验：chatId 必须是自己的 Code 会话；deviceId 格式；ttl 范围
	if c, b := e.call("POST", api5+"/agent/tokens", tok, map[string]any{"chatId": "00000000-0000-0000-0000-000000000000"}); c != 404 {
		t.Fatalf("不存在的会话应 404: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/agent/tokens", tok, map[string]any{"deviceId": "bad id!"}); c != 400 {
		t.Fatal("非法 deviceId 应 400")
	}
	if c, _ := e.call("POST", api5+"/agent/tokens", tok, map[string]any{"ttlMinutes": 100000}); c != 400 {
		t.Fatal("ttl 超范围应 400")
	}
	c, b := e.call("POST", api5+"/agent/tokens", tok, map[string]any{"chatId": chat, "deviceId": "win-dev-1", "clientName": "Lunaris Desktop"})
	if c != 201 {
		t.Fatalf("签发: %d %s", c, b)
	}
	at := jsonOf[agentTok](b)
	if !strings.HasPrefix(at.Token, "lxa-") || !strings.HasPrefix(at.RefreshToken, "lxr-") || at.Scope != "v1:chat" || at.Kind != "session" || at.ChatID == nil || *at.ChatID != chat || at.ExpiresIn < 7000 {
		t.Fatalf("签发结果不对: %s", b)
	}
	// 库里只存哈希
	var n int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM agent_tokens WHERE token_hash=$1 OR token_hash=$2`, at.Token, hashAPIKey(at.Token)).Scan(&n)
	var plainHits int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM agent_tokens WHERE token_hash=$1`, at.Token).Scan(&plainHits)
	if n != 1 || plainHits != 0 {
		t.Fatal("令牌应只以哈希形式入库")
	}
	// 审计
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_logs WHERE action='agent_token.issue' AND target_id=$1`, at.ID).Scan(&n)
	if n != 1 {
		t.Fatal("签发应写审计")
	}

	// 作用域：能调 /v1/models 与 /v1/chat/completions，不能调账户接口
	if c, b := e.call("GET", "/v1/models", at.Token, nil); c != 200 || !strings.Contains(string(b), `"gp"`) {
		t.Fatalf("/v1/models: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/me", at.Token, nil); c != 401 {
		t.Fatalf("代理令牌不能访问账户接口，得到 %d", c)
	}
	if c, _ := e.call("GET", api5+"/agent/tokens", at.Token, nil); c != 401 {
		t.Fatal("代理令牌不能管理令牌")
	}
	_, _ = e.s.DB.Exec(t.Context(), `DELETE FROM usage_records`)
	if c, s := e.v1Do("/v1/chat/completions", at.Token, map[string]any{"model": "gp", "stream": true, "messages": userMsg("hi")}, nil); c != 200 || !strings.Contains(s, "plain:hi") {
		t.Fatalf("代理令牌调用对话: %d %s", c, s)
	}
	var src, tokID, chatID string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT source, agent_token_id::text, chat_id::text FROM usage_records WHERE user_id=$1`, uid).Scan(&src, &tokID, &chatID); err != nil {
		t.Fatal(err)
	}
	if src != "agent" || tokID != at.ID || chatID != chat {
		t.Fatalf("用量应标 source=agent 并关联令牌与会话: %s %s %s", src, tokID, chatID)
	}

	// 列表：带累计金额、会话
	list := jsonOf[struct {
		Data []struct {
			ID, Kind, ChatTitle, DeviceID, ClientName string
			Active                                    bool
		}
	}](mustBody(e.call("GET", api5+"/agent/tokens", tok, nil)))
	if len(list.Data) != 1 || list.Data[0].ID != at.ID || list.Data[0].DeviceID != "win-dev-1" || !list.Data[0].Active {
		t.Fatalf("列表不对: %+v", list)
	}

	// 刷新：旧令牌作废，新令牌可用；刷新令牌轮换
	c, b = e.call("POST", api5+"/agent/tokens/refresh", "", map[string]any{"refreshToken": at.RefreshToken})
	if c != 200 {
		t.Fatalf("刷新: %d %s", c, b)
	}
	nt := jsonOf[agentTok](b)
	if nt.ID != at.ID || nt.Token == at.Token {
		t.Fatalf("刷新结果不对: %s", b)
	}
	if c, _ := e.call("GET", "/v1/models", at.Token, nil); c != 401 {
		t.Fatal("刷新后旧令牌应失效")
	}
	if c, _ := e.call("GET", "/v1/models", nt.Token, nil); c != 200 {
		t.Fatal("新令牌应可用")
	}
	if c, _ := e.call("POST", api5+"/agent/tokens/refresh", "", map[string]any{"refreshToken": at.RefreshToken}); c != 401 {
		t.Fatal("旧刷新令牌应失效")
	}

	// 撤销（按会话）
	if c, b := e.call("DELETE", api5+"/agent/tokens?chatId="+chat, tok, nil); c != 200 || !strings.Contains(string(b), `"revoked":1`) {
		t.Fatalf("按会话撤销: %d %s", c, b)
	}
	if c, _ := e.call("GET", "/v1/models", nt.Token, nil); c != 401 {
		t.Fatal("撤销后应失效")
	}
	if c, _ := e.call("POST", api5+"/agent/tokens/refresh", "", map[string]any{"refreshToken": nt.RefreshToken}); c != 401 {
		t.Fatal("撤销后不能刷新")
	}
	// 撤销单个
	at2 := jsonOf[agentTok](mustBody(e.call("POST", api5+"/agent/tokens", tok, map[string]any{})))
	if c, _ := e.call("DELETE", api5+"/agent/tokens/"+at2.ID, tok, nil); c != 204 {
		t.Fatal("撤销单个应 204")
	}
	if c, _ := e.call("GET", "/v1/models", at2.Token, nil); c != 401 {
		t.Fatal("撤销单个后应失效")
	}
}

func TestAgentTokenCapAndPlanGate(t *testing.T) {
	e, _, tok, _ := scriptEnv(t)
	var uid string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id FROM users LIMIT 1`).Scan(&uid)
	// 有价模型 + 足够余额；令牌上限 0.01，已累计 0.02 → 429 agent_token.cap_reached
	mid := modelIDOf(t, e, tok, "gp")
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, tok, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8}); c != 204 {
		t.Fatalf("设置价格: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(t.Context(), `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 100000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`, uid)
	at := jsonOf[agentTok](mustBody(e.call("POST", api5+"/agent/tokens", tok, map[string]any{"capAmount": 0.01})))
	if at.CapAmount != 0.01 {
		t.Fatalf("capAmount 不对: %+v", at)
	}
	if c, s := e.v1Do("/v1/chat/completions", at.Token, map[string]any{"model": "gp", "messages": userMsg("hi")}, nil); c != 200 {
		t.Fatalf("上限内应可调用: %d %s", c, s)
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE usage_records SET cost_micro=20000 WHERE agent_token_id=$1`, at.ID)
	if c, s := e.v1Do("/v1/chat/completions", at.Token, map[string]any{"model": "gp", "messages": userMsg("hi")}, nil); c != 429 || !strings.Contains(s, "agent_token.cap_reached") {
		t.Fatalf("超过令牌上限应 429: %d %s", c, s)
	}

	// 套餐关闭 codeAgent：不能签发，已签发的令牌也不能用
	if _, err := e.s.DB.Exec(t.Context(), `INSERT INTO plans (name, is_default, features) VALUES ('d', true, '{"codeAgent": false}')`); err != nil {
		t.Fatal(err)
	}
	if c, b := e.call("POST", api5+"/agent/tokens", tok, map[string]any{}); c != 403 || !strings.Contains(string(b), "codeAgent") {
		t.Fatalf("套餐关闭时签发应 403: %d %s", c, b)
	}
	if c, _ := e.call("GET", "/v1/models", at.Token, nil); c != 403 {
		t.Fatal("套餐关闭后令牌应 403")
	}
}

func (e *env) form(path string, v url.Values) (int, map[string]any) {
	resp, err := http.PostForm(e.srv.URL+path, v)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestAgentDeviceFlow(t *testing.T) {
	e, _, tok, _ := scriptEnv(t)
	c, b := e.call("POST", api5+"/agent/device/code", "", map[string]any{"client_name": "Lunaris Code CLI"})
	if c != 200 {
		t.Fatalf("设备码: %d %s", c, b)
	}
	dc := jsonOf[struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}](b)
	if len(dc.UserCode) != 9 || !strings.HasSuffix(dc.VerificationURI, "/device") || !strings.Contains(dc.VerificationURIComplete, "user_code=") || dc.Interval != 5 || dc.ExpiresIn != 600 {
		t.Fatalf("设备码响应不对: %s", b)
	}
	poll := url.Values{"grant_type": {grantDeviceCode}, "device_code": {dc.DeviceCode}}
	if c, m := e.form(api5+"/agent/device/token", poll); c != 400 || m["error"] != "authorization_pending" {
		t.Fatalf("未授权应 authorization_pending: %d %v", c, m)
	}
	if c, m := e.form(api5+"/agent/device/token", poll); c != 400 || m["error"] != "slow_down" {
		t.Fatalf("轮询过快应 slow_down: %d %v", c, m)
	}
	// 授权页：查信息（大小写 / 短横不敏感）、批准
	if c, b := e.call("GET", api5+"/agent/device?userCode="+strings.ToLower(strings.ReplaceAll(dc.UserCode, "-", "")), tok, nil); c != 200 || !strings.Contains(string(b), "Lunaris Code CLI") {
		t.Fatalf("授权页信息: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/agent/device?userCode="+dc.UserCode, "", nil); c != 401 {
		t.Fatal("授权页需要登录")
	}
	if c, b := e.call("POST", api5+"/agent/device/approve", tok, map[string]any{"userCode": dc.UserCode, "approve": true}); c != 200 {
		t.Fatalf("批准: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/agent/device/approve", tok, map[string]any{"userCode": dc.UserCode, "approve": true}); c != 404 {
		t.Fatal("重复批准应 404")
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE agent_device_codes SET last_poll_at=now()-interval '1 minute'`)
	c, m := e.form(api5+"/agent/device/token", poll)
	if c != 200 || m["token_type"] != "Bearer" || !strings.HasPrefix(m["access_token"].(string), "lxa-") || m["scope"] != "v1:chat" || m["expires_in"].(float64) < 40000 {
		t.Fatalf("换令牌: %d %v", c, m)
	}
	if c, _ := e.call("GET", "/v1/models", m["access_token"].(string), nil); c != 200 {
		t.Fatal("设备令牌应可调用 /v1")
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE agent_device_codes SET last_poll_at=now()-interval '1 minute'`)
	if c, m2 := e.form(api5+"/agent/device/token", poll); c != 400 || m2["error"] != "invalid_grant" {
		t.Fatalf("设备码只能换一次: %d %v", c, m2)
	}
	// OAuth 风格刷新
	c, m3 := e.form(api5+"/agent/device/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m["refresh_token"].(string)}})
	if c != 200 || m3["access_token"] == m["access_token"] {
		t.Fatalf("refresh_token 授权: %d %v", c, m3)
	}
	var kind string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT kind FROM agent_tokens WHERE token_hash=$1`, hashAPIKey(m3["access_token"].(string))).Scan(&kind)
	if kind != "device" {
		t.Fatalf("应为 device 令牌: %q", kind)
	}
	// 拒绝 / 过期 / 不支持的 grant
	c, b = e.call("POST", api5+"/agent/device/code", "", map[string]any{})
	d2 := jsonOf[struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}](b)
	e.call("POST", api5+"/agent/device/approve", tok, map[string]any{"userCode": d2.UserCode, "approve": false})
	if c, m := e.form(api5+"/agent/device/token", url.Values{"grant_type": {grantDeviceCode}, "device_code": {d2.DeviceCode}}); c != 400 || m["error"] != "access_denied" {
		t.Fatalf("拒绝后应 access_denied: %d %v", c, m)
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE agent_device_codes SET expires_at=now()-interval '1 second'`)
	if c, m := e.form(api5+"/agent/device/token", url.Values{"grant_type": {grantDeviceCode}, "device_code": {d2.DeviceCode}}); c != 400 || m["error"] != "expired_token" {
		t.Fatalf("过期应 expired_token: %d %v", c, m)
	}
	if c, m := e.form(api5+"/agent/device/token", url.Values{"grant_type": {"password"}}); c != 400 || m["error"] != "unsupported_grant_type" {
		t.Fatalf("不支持的 grant: %d %v", c, m)
	}
}
