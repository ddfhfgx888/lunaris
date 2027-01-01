package httpapi

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// 编码代理令牌（api/CHANGES.md §65）：给内嵌的编码代理（桌面端 / 云端沙箱里的 Pi）与未来的 Lunaris Code CLI 调用 /v1 用。
//
//   - 不透明令牌 lxa-…，库里只存 SHA-256；scope 固定 v1:chat：只能调用 /v1/chat/completions 与 /v1/models，
//     不能访问 /api/v1 的任何账户接口（requireAuth 只认 JWT，lxa- 令牌解析不了）。
//   - 用量照常计入用户（套餐窗口、余额、RPM、并发都沿用），用量记录标 source=agent、agent_token_id，绑定了会话时记 chat_id。
//   - 另有本令牌累计金额上限 cap_micro（缺省 = 签发时套餐窗口的剩余额度；0 = 不另设上限）。
//   - 刷新令牌 lxr-… 每次刷新轮换；会话令牌默认 2 小时、刷新令牌 24 小时；设备码换出的令牌 12 小时、刷新令牌 30 天（滑动）。
//   - 设备码授权（RFC 8628 风格）：POST /agent/device/code → 用户在网页 /device 输入 user_code 批准 → POST /agent/device/token 轮询换令牌。

const (
	agentTokenPrefix   = "lxa-"
	agentRefreshPrefix = "lxr-"
	agentDevicePrefix  = "lxd-"
	agentScopeChat     = "v1:chat"

	agentSessionTTL        = 2 * time.Hour
	agentSessionMaxTTL     = 12 * time.Hour
	agentSessionRefreshTTL = 24 * time.Hour
	agentDeviceTTL         = 12 * time.Hour
	agentDeviceRefreshTTL  = 30 * 24 * time.Hour
	agentDeviceCodeTTL     = 10 * time.Minute
	agentDeviceInterval    = 5 // 秒
	agentMaxActiveTokens   = 50
)

const grantDeviceCode = "urn:ietf:params:oauth:grant-type:device_code"

var deviceIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// agentAllowed：套餐同时开着 code 与 codeAgent（codeAgent 缺省开启，即缺省随 code）。
func agentAllowed(g effPlan) bool { return g.feature("code") && g.feature("codeAgent") }

func agentFeatureOff(g effPlan) string {
	if !g.feature("code") {
		return "code"
	}
	return "codeAgent"
}

// agentDefaultCap：缺省的本令牌额度上限 = 套餐各窗口剩余额度里最小的那个；没有窗口限额（余额计费）或已用完时为 0（不另设上限，仍受 billGate 约束）。
func (s *Server) agentDefaultCap(ctx context.Context, uid string, g effPlan) int64 {
	if !g.planLimited() {
		return 0
	}
	q := s.quotaOf(ctx, uid, g)
	var cap int64
	for _, w := range []windowStat{q.W5, q.W7} {
		if w.LimitMicro <= 0 {
			continue
		}
		if rem := w.LimitMicro - w.UsedMicro; cap == 0 || rem < cap {
			cap = rem
		}
	}
	return max(cap, 0)
}

// agentTokenSpent：本令牌累计的用量金额（标价口径 cost_micro）。
func (s *Server) agentTokenSpent(ctx context.Context, id string) int64 {
	var n int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(cost_micro),0)::bigint FROM usage_records WHERE agent_token_id=$1`, id).Scan(&n)
	return n
}

type agentIssue struct {
	UserID, OrgID, Kind, Name, ChatID, DeviceID, ClientName, IP string
	TTL, RefreshTTL                                             time.Duration
	CapMicro                                                    int64
}

type agentIssued struct {
	OrgID string
	ID, Token, Refresh        string
	ExpiresAt, RefreshExpires time.Time
	CapMicro                  int64
	ChatID, Kind              string
}

func (s *Server) insertAgentToken(ctx context.Context, in agentIssue) (*agentIssued, error) {
	tok, ref := agentTokenPrefix+newToken(), agentRefreshPrefix+newToken()+newToken()
	now := time.Now()
	out := &agentIssued{Token: tok, Refresh: ref, ExpiresAt: now.Add(in.TTL), RefreshExpires: now.Add(in.RefreshTTL), CapMicro: in.CapMicro, ChatID: in.ChatID, Kind: in.Kind}
	err := s.DB.QueryRow(ctx,
		`INSERT INTO agent_tokens (user_id,org_id,kind,name,prefix,token_hash,refresh_hash,scope,chat_id,device_id,client_name,cap_micro,expires_at,refresh_expires_at,created_ip)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::uuid,$10,$11,$12,$13,$14,$15) RETURNING id`,
		in.UserID, in.OrgID, in.Kind, in.Name, tok[:10], hashAPIKey(tok), hashAPIKey(ref), agentScopeChat, nullIfEmpty(in.ChatID), in.DeviceID, in.ClientName,
		in.CapMicro, out.ExpiresAt, out.RefreshExpires, in.IP).Scan(&out.ID)
	return out, err
}

func (s *Server) agentIssuedJSON(ctx context.Context, t *agentIssued) map[string]any {
	return map[string]any{"id": t.ID, "token": t.Token, "tokenType": "Bearer", "expiresAt": t.ExpiresAt, "expiresIn": int(time.Until(t.ExpiresAt).Seconds()),
		"refreshToken": t.Refresh, "refreshExpiresAt": t.RefreshExpires, "scope": agentScopeChat, "kind": t.Kind, "chatId": nullIfEmpty(t.ChatID),
		"capAmount": amtOf(t.CapMicro), "currency": s.currencyOf(ctx), "baseUrl": "/v1"}
}

// requireAgentToken 是 /v1 对代理令牌的认证（由 requireAPIKey 按前缀分派）。
func (s *Server) requireAgentToken(next http.Handler, w http.ResponseWriter, r *http.Request, tok string) {
	ctx := r.Context()
	k := keyInfo{Source: "agent"}
	var scope string
	var lastUsed *time.Time
	err := s.DB.QueryRow(ctx,
		`SELECT t.id, t.user_id, t.org_id, COALESCE(t.chat_id::text,''), t.cap_micro, t.scope, t.last_used_at FROM agent_tokens t JOIN users u ON u.id=t.user_id
		 WHERE t.token_hash=$1 AND t.revoked_at IS NULL AND t.expires_at>now() AND u.status='active' AND `+activeMember("t"), hashAPIKey(tok)).
		Scan(&k.AgentTokenID, &k.UserID, &k.OrgID, &k.ChatID, &k.CapMicro, &scope, &lastUsed)
	if err != nil {
		oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "代理令牌无效、已过期或已撤销")
		return
	}
	ctx, done, ok := s.trackKeyUser(w, r, k.UserID)
	if !ok {
		return
	}
	defer done()
	if scope != agentScopeChat || (r.URL.Path != "/v1/chat/completions" && r.URL.Path != "/v1/models" && r.URL.Path != "/v1/account") {
		oaiErr(w, http.StatusForbidden, "insufficient_scope", "代理令牌只能调用 /v1/chat/completions、/v1/models 与 /v1/account")
		return
	}
	if !s.teamAccessOK(ctx, k.UserID, k.OrgID) {
		oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "代理令牌所属的团队已不可用，或你已不是该团队成员")
		return
	}
	if s.teamLocked(ctx, k.OrgID) {
		oaiErr(w, http.StatusForbidden, codeTeamPlanRequired, msgTeamPlanRequired)
		return
	}
	if g := s.planGate(ctx, k.UserID, k.OrgID); !agentAllowed(g) {
		f := agentFeatureOff(g)
		oaiErr(w, http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含"+featureLabel(f))
		return
	}
	if lastUsed == nil || time.Since(*lastUsed) > time.Minute {
		_, _ = s.DB.Exec(ctx, `UPDATE agent_tokens SET last_used_at=now() WHERE id=$1`, k.AgentTokenID)
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, keyCtx{}, &k)))
}

// ---------- 登录用户：签发 / 列表 / 撤销 ----------

func (s *Server) issueAgentToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChatID     string   `json:"chatId"`
		DeviceID   string   `json:"deviceId"`
		Name       string   `json:"name"`
		ClientName string   `json:"clientName"`
		TTLMinutes int      `json:"ttlMinutes"`
		CapAmount  *float64 `json:"capAmount"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, c := r.Context(), claimsOf(r)
	if !s.riskGate(w, r, "chat", c.UserID, "") {
		return
	}
	g := s.planGate(ctx, c.UserID, c.OrgID)
	if !agentAllowed(g) {
		writeFeatureOff(w, agentFeatureOff(g))
		return
	}
	in.ChatID, in.DeviceID = strings.TrimSpace(in.ChatID), strings.TrimSpace(in.DeviceID)
	if in.ChatID != "" {
		var mode string
		if !uuidRe.MatchString(in.ChatID) || s.DB.QueryRow(ctx, `SELECT mode FROM chats WHERE id=$1 AND user_id=$2`, in.ChatID, c.UserID).Scan(&mode) != nil {
			writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
			return
		}
		if mode != "code" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "chatId 必须是 Code 会话")
			return
		}
	}
	if in.DeviceID != "" && !deviceIDRe.MatchString(in.DeviceID) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "deviceId 只能含字母、数字和 ._:-，最长 64")
		return
	}
	ttl := agentSessionTTL
	if in.TTLMinutes != 0 {
		if in.TTLMinutes < 5 || time.Duration(in.TTLMinutes)*time.Minute > agentSessionMaxTTL {
			writeErr(w, http.StatusBadRequest, "request.invalid", "ttlMinutes 范围 5 到 720")
			return
		}
		ttl = time.Duration(in.TTLMinutes) * time.Minute
	}
	cap := s.agentDefaultCap(ctx, c.UserID, g)
	if in.CapAmount != nil {
		if *in.CapAmount < 0 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "capAmount 不能为负")
			return
		}
		cap = microOf(*in.CapAmount)
	}
	var active int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM agent_tokens WHERE user_id=$1 AND revoked_at IS NULL AND (expires_at>now() OR refresh_expires_at>now())`, c.UserID).Scan(&active)
	if active >= agentMaxActiveTokens {
		writeErr(w, http.StatusTooManyRequests, "agent_token.too_many", fmt.Sprintf("有效的代理令牌已达 %d 个，请先在设置里撤销不用的令牌", agentMaxActiveTokens))
		return
	}
	t, err := s.insertAgentToken(ctx, agentIssue{UserID: c.UserID, OrgID: c.OrgID, Kind: "session", Name: trunc(strings.TrimSpace(in.Name), 60),
		ChatID: in.ChatID, DeviceID: in.DeviceID, ClientName: trunc(strings.TrimSpace(in.ClientName), 60), IP: clientIP(r),
		TTL: ttl, RefreshTTL: max(ttl, agentSessionRefreshTTL), CapMicro: cap})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "agent_token.issue", "agent_token", t.ID, map[string]any{"kind": "session", "chatId": in.ChatID, "deviceId": in.DeviceID, "ttlMinutes": int(ttl.Minutes()), "capAmount": amtOf(cap)})
	writeJSON(w, http.StatusCreated, s.agentIssuedJSON(ctx, t))
}

func (s *Server) listAgentTokens(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cur := s.currencyOf(ctx)
	rows, err := s.DB.Query(ctx,
		`SELECT t.id, t.kind, t.name, t.prefix, COALESCE(t.chat_id::text,''), COALESCE(ch.title,''), t.device_id, t.client_name, t.scope, t.cap_micro,
		        (SELECT COALESCE(sum(u.cost_micro),0)::bigint FROM usage_records u WHERE u.agent_token_id=t.id),
		        t.created_at, t.expires_at, t.refresh_expires_at, t.last_used_at
		 FROM agent_tokens t LEFT JOIN chats ch ON ch.id=t.chat_id
		 WHERE t.user_id=$1 AND t.revoked_at IS NULL AND (t.expires_at>now() OR t.refresh_expires_at>now())
		 ORDER BY t.created_at DESC LIMIT 200`, claimsOf(r).UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, kind, name, prefix, chatID, title, dev, client, scope string
		var cap, spent int64
		var created, exp time.Time
		var rexp, used *time.Time
		if rows.Scan(&id, &kind, &name, &prefix, &chatID, &title, &dev, &client, &scope, &cap, &spent, &created, &exp, &rexp, &used) != nil {
			continue
		}
		out = append(out, map[string]any{"id": id, "kind": kind, "name": name, "prefix": prefix, "chatId": nullIfEmpty(chatID), "chatTitle": title,
			"deviceId": dev, "clientName": client, "scope": scope, "capAmount": amtOf(cap), "spentAmount": amtOf(spent), "currency": cur,
			"createdAt": created, "expiresAt": exp, "refreshExpiresAt": rexp, "lastUsedAt": used, "active": exp.After(time.Now())})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// revokeAgentToken：DELETE /agent/tokens/{id}。
func (s *Server) revokeAgentToken(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "agent_token.not_found", "令牌不存在")
		return
	}
	tag, _ := s.DB.Exec(r.Context(), `UPDATE agent_tokens SET revoked_at=now() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, claimsOf(r).UserID)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "agent_token.not_found", "令牌不存在")
		return
	}
	s.audit(r, "agent_token.revoke", "agent_token", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// revokeAgentTokens：DELETE /agent/tokens?chatId=…（会话结束时撤销该会话的全部令牌）或 ?all=1（撤销全部）。
func (s *Server) revokeAgentTokens(w http.ResponseWriter, r *http.Request) {
	q, uid := r.URL.Query(), claimsOf(r).UserID
	var n int64
	switch chatID := q.Get("chatId"); {
	case chatID != "" && uuidRe.MatchString(chatID):
		tag, _ := s.DB.Exec(r.Context(), `UPDATE agent_tokens SET revoked_at=now() WHERE user_id=$1 AND chat_id=$2 AND revoked_at IS NULL`, uid, chatID)
		n = tag.RowsAffected()
	case q.Get("all") == "1":
		tag, _ := s.DB.Exec(r.Context(), `UPDATE agent_tokens SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, uid)
		n = tag.RowsAffected()
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "需要 chatId 或 all=1")
		return
	}
	s.audit(r, "agent_token.revoke_many", "agent_token", "", map[string]any{"chatId": q.Get("chatId"), "count": n})
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

// ---------- 刷新（公开接口：凭刷新令牌） ----------

// rotateAgentToken 用刷新令牌换新的访问令牌与刷新令牌（旧的同时作废）。返回 nil 表示刷新令牌无效。
func (s *Server) rotateAgentToken(ctx context.Context, refresh string) (*agentIssued, string, error) {
	if !strings.HasPrefix(refresh, agentRefreshPrefix) {
		return nil, "", errors.New("invalid")
	}
	tok, ref := agentTokenPrefix+newToken(), agentRefreshPrefix+newToken()+newToken()
	out := &agentIssued{Token: tok, Refresh: ref}
	var uid string
	err := s.DB.QueryRow(ctx,
		`UPDATE agent_tokens t SET token_hash=$2, refresh_hash=$3, prefix=$4,
		        expires_at = now() + CASE WHEN t.kind='device' THEN $5::interval ELSE $6::interval END,
		        refresh_expires_at = CASE WHEN t.kind='device' THEN now() + $7::interval ELSE t.refresh_expires_at END
		   FROM users u
		  WHERE t.refresh_hash=$1 AND t.revoked_at IS NULL AND t.refresh_expires_at>now() AND u.id=t.user_id AND u.status='active'
		 RETURNING t.id, t.user_id, t.kind, COALESCE(t.chat_id::text,''), t.cap_micro, t.expires_at, t.refresh_expires_at, t.org_id::text`,
		hashAPIKey(refresh), hashAPIKey(tok), hashAPIKey(ref), tok[:10],
		fmt.Sprintf("%d seconds", int(agentDeviceTTL.Seconds())), fmt.Sprintf("%d seconds", int(agentSessionTTL.Seconds())), fmt.Sprintf("%d seconds", int(agentDeviceRefreshTTL.Seconds()))).
		Scan(&out.ID, &uid, &out.Kind, &out.ChatID, &out.CapMicro, &out.ExpiresAt, &out.RefreshExpires, &out.OrgID)
	if err != nil {
		return nil, "", err
	}
	return out, uid, nil
}

// refreshAgentToken：POST /agent/tokens/refresh {refreshToken}（公开，桌面端 / CLI 用）。
func (s *Server) refreshAgentToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refreshToken"`
	}
	if !decode(w, r, &in) {
		return
	}
	if ok, retry := s.limiter.allow("agentref:"+clientIP(r), 60); !ok {
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁")
		return
	}
	t, uid, err := s.rotateAgentToken(r.Context(), strings.TrimSpace(in.RefreshToken))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "agent_token.invalid_refresh", "刷新令牌无效、已过期或已撤销")
		return
	}
	if g := s.planGate(r.Context(), uid, t.OrgID); !agentAllowed(g) {
		writeFeatureOff(w, agentFeatureOff(g))
		return
	}
	if !s.riskGate(w, r, "chat", uid, "") {
		return
	}
	writeJSON(w, http.StatusOK, s.agentIssuedJSON(r.Context(), t))
}

// ---------- 设备码授权（RFC 8628 风格） ----------

const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ" // 去掉元音与易混字符

func newUserCode() string {
	var sb strings.Builder
	for i := 0; i < 8; i++ {
		if i == 4 {
			sb.WriteByte('-')
		}
		n, _ := crand.Int(crand.Reader, big.NewInt(int64(len(userCodeAlphabet))))
		sb.WriteByte(userCodeAlphabet[n.Int64()])
	}
	return sb.String()
}

// normUserCode：大小写、空格、短横都不敏感，统一成 XXXX-XXXX。
func normUserCode(s string) string {
	var b []byte
	for _, ch := range strings.ToUpper(s) {
		if ch >= 'A' && ch <= 'Z' {
			b = append(b, byte(ch))
		}
	}
	if len(b) != 8 {
		return ""
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// publicOrigin：网页地址。优先环境变量 LUNARIS_PUBLIC_URL，其次品牌设置里的 siteUrl，否则按反向代理头 / 请求推断。
func (s *Server) publicOrigin(r *http.Request) string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("LUNARIS_PUBLIC_URL")), "/"); v != "" {
		return v
	}
	if u, err := url.Parse(s.siteURL(r.Context())); err == nil && u.Host != "" {
		return u.Scheme + "://" + u.Host // 首次设置向导里填写的访问地址
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		proto = "http"
		if r.TLS != nil {
			proto = "https"
		}
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return proto + "://" + host
}

// oauthForm 读取 JSON 或 application/x-www-form-urlencoded 的请求体。
func oauthForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if r.ParseForm() != nil {
			return nil, false
		}
		return r.PostForm, true
	}
	var m map[string]any
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil && err.Error() != "EOF" {
		return nil, false
	}
	v := url.Values{}
	for k, x := range m {
		if s, ok := x.(string); ok {
			v.Set(k, s)
		}
	}
	return v, true
}

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

// deviceCode：POST /agent/device/code（公开）{client_name?} → RFC 8628 设备授权响应。
func (s *Server) deviceCode(w http.ResponseWriter, r *http.Request) {
	if !s.riskGate(w, r, "login", "", "") {
		return
	}
	f, ok := oauthForm(w, r)
	if !ok {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "请求格式不正确")
		return
	}
	if ok, retry := s.limiter.allow("agentdev:"+clientIP(r), 10); !ok {
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		oauthErr(w, http.StatusTooManyRequests, "slow_down", "请求过于频繁")
		return
	}
	if sc := f.Get("scope"); sc != "" && sc != agentScopeChat {
		oauthErr(w, http.StatusBadRequest, "invalid_scope", "只支持 scope=v1:chat")
		return
	}
	ctx := r.Context()
	_, _ = s.DB.Exec(ctx, `DELETE FROM agent_device_codes WHERE expires_at < now() - interval '1 hour'`)
	dc := agentDevicePrefix + newToken() + newToken()
	var uc string
	for i := 0; i < 5; i++ {
		uc = newUserCode()
		_, err := s.DB.Exec(ctx, `INSERT INTO agent_device_codes (device_hash,user_code,client_name,scope,interval_sec,created_ip,expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			hashAPIKey(dc), uc, trunc(strings.TrimSpace(f.Get("client_name")), 60), agentScopeChat, agentDeviceInterval, clientIP(r), time.Now().Add(agentDeviceCodeTTL))
		if err == nil {
			break
		}
		if i == 4 {
			oauthErr(w, http.StatusInternalServerError, "server_error", "服务器错误")
			return
		}
	}
	vu := s.publicOrigin(r) + "/device"
	writeJSON(w, http.StatusOK, map[string]any{"device_code": dc, "user_code": uc, "verification_uri": vu,
		"verification_uri_complete": vu + "?user_code=" + url.QueryEscape(uc), "expires_in": int(agentDeviceCodeTTL.Seconds()), "interval": agentDeviceInterval})
}

// deviceInfo：GET /agent/device?userCode=…（登录用户，授权页展示请求方信息）。
func (s *Server) deviceInfo(w http.ResponseWriter, r *http.Request) {
	uc := normUserCode(r.URL.Query().Get("userCode"))
	var client, scope, status string
	var exp time.Time
	if uc == "" || s.DB.QueryRow(r.Context(), `SELECT client_name, scope, status, expires_at FROM agent_device_codes WHERE user_code=$1 AND expires_at>now()`, uc).
		Scan(&client, &scope, &status, &exp) != nil {
		writeErr(w, http.StatusNotFound, "device.not_found", "授权码不存在或已过期")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"userCode": uc, "clientName": client, "scope": scope, "status": status, "expiresAt": exp})
}

// deviceApprove：POST /agent/device/approve {userCode, approve}（登录用户）。
func (s *Server) deviceApprove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserCode string `json:"userCode"`
		Approve  bool   `json:"approve"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, c := r.Context(), claimsOf(r)
	if in.Approve {
		if !s.riskGate(w, r, "chat", c.UserID, "") {
			return
		}
		if g := s.planGate(ctx, c.UserID, c.OrgID); !agentAllowed(g) {
			writeFeatureOff(w, agentFeatureOff(g))
			return
		}
	}
	status := "denied"
	if in.Approve {
		status = "approved"
	}
	var id string
	err := s.DB.QueryRow(ctx, `UPDATE agent_device_codes SET status=$2, user_id=$3, org_id=$4 WHERE user_code=$1 AND status='pending' AND expires_at>now() RETURNING id`,
		normUserCode(in.UserCode), status, c.UserID, c.OrgID).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "device.not_found", "授权码不存在、已过期或已处理")
		return
	}
	s.audit(r, "agent_device."+map[bool]string{true: "approve", false: "deny"}[in.Approve], "agent_device_code", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": status})
}

// deviceToken：POST /agent/device/token（公开）。grant_type = device_code（轮询）或 refresh_token（刷新）；错误为 OAuth 风格。
func (s *Server) deviceToken(w http.ResponseWriter, r *http.Request) {
	f, ok := oauthForm(w, r)
	if !ok {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "请求格式不正确")
		return
	}
	if ok, _ := s.limiter.allow("agenttok:"+clientIP(r), 120); !ok {
		oauthErr(w, http.StatusTooManyRequests, "slow_down", "请求过于频繁")
		return
	}
	ctx := r.Context()
	oauthOK := func(t *agentIssued) {
		writeJSON(w, http.StatusOK, map[string]any{"access_token": t.Token, "token_type": "Bearer", "expires_in": int(time.Until(t.ExpiresAt).Seconds()),
			"refresh_token": t.Refresh, "scope": agentScopeChat})
	}
	switch f.Get("grant_type") {
	case "refresh_token":
		t, uid, err := s.rotateAgentToken(ctx, strings.TrimSpace(f.Get("refresh_token")))
		if err != nil {
			oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌无效、已过期或已撤销")
			return
		}
		if !agentAllowed(s.planGate(ctx, uid, t.OrgID)) {
			oauthErr(w, http.StatusForbidden, "access_denied", "当前套餐不包含编码代理")
			return
		}
		if !s.riskGate(w, r, "chat", uid, "") {
			return
		}
		oauthOK(t)
		return
	case grantDeviceCode:
	default:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type 只支持 device_code 与 refresh_token")
		return
	}
	hash := hashAPIKey(f.Get("device_code"))
	var id, status, client string
	var uid, orgID *string
	var interval int
	var exp time.Time
	var lastPoll *time.Time
	err := s.DB.QueryRow(ctx, `SELECT id, status, client_name, user_id::text, org_id::text, interval_sec, expires_at, last_poll_at FROM agent_device_codes WHERE device_hash=$1`, hash).
		Scan(&id, &status, &client, &uid, &orgID, &interval, &exp, &lastPoll)
	if err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "设备码无效")
		return
	}
	if time.Now().After(exp) {
		oauthErr(w, http.StatusBadRequest, "expired_token", "设备码已过期，请重新发起授权")
		return
	}
	if lastPoll != nil && time.Since(*lastPoll) < time.Duration(interval)*time.Second && status == "pending" {
		_, _ = s.DB.Exec(ctx, `UPDATE agent_device_codes SET interval_sec=interval_sec+5, last_poll_at=now() WHERE id=$1`, id)
		oauthErr(w, http.StatusBadRequest, "slow_down", "轮询过快，请把间隔增加 5 秒")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE agent_device_codes SET last_poll_at=now() WHERE id=$1`, id)
	switch status {
	case "pending":
		oauthErr(w, http.StatusBadRequest, "authorization_pending", "等待用户在网页上确认授权")
		return
	case "denied":
		oauthErr(w, http.StatusBadRequest, "access_denied", "用户拒绝了授权")
		return
	case "consumed":
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "设备码已使用")
		return
	}
	// approved：原子地标记为已使用，保证只换出一个令牌
	if err := s.DB.QueryRow(ctx, `UPDATE agent_device_codes SET status='consumed' WHERE id=$1 AND status='approved' RETURNING id`, id).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			oauthErr(w, http.StatusBadRequest, "invalid_grant", "设备码已使用")
			return
		}
		oauthErr(w, http.StatusInternalServerError, "server_error", "服务器错误")
		return
	}
	if uid == nil || orgID == nil || !agentAllowed(s.planGate(ctx, *uid, *orgID)) {
		oauthErr(w, http.StatusForbidden, "access_denied", "当前套餐不包含编码代理")
		return
	}
	if !s.riskGate(w, r, "chat", *uid, "") {
		return
	}
	t, err := s.insertAgentToken(ctx, agentIssue{UserID: *uid, OrgID: *orgID, Kind: "device", Name: client, ClientName: client, IP: clientIP(r),
		TTL: agentDeviceTTL, RefreshTTL: agentDeviceRefreshTTL})
	if err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "服务器错误")
		return
	}
	s.auditUser(r, *uid, "agent_token.issue", "agent_token", t.ID, map[string]any{"kind": "device", "clientName": client})
	oauthOK(t)
}

// agentPublicRoutes / agentRoutes 在 router.go 里挂载（前者不需要登录，后者在 requireAuth 组内）。
func (s *Server) agentPublicRoutes(r chi.Router) {
	r.Post("/agent/tokens/refresh", s.refreshAgentToken)
	r.Post("/agent/device/code", s.deviceCode)
	r.Post("/agent/device/token", s.deviceToken)
}

func (s *Server) agentRoutes(r chi.Router) {
	r.Post("/agent/tokens", s.issueAgentToken)
	r.Get("/agent/tokens", s.listAgentTokens)
	r.Delete("/agent/tokens", s.revokeAgentTokens)
	r.Delete("/agent/tokens/{id}", s.revokeAgentToken)
	r.Get("/agent/device", s.deviceInfo)
	r.Post("/agent/device/approve", s.deviceApprove)
	r.Post("/chats/{id}/engine-messages", s.engineMessages) // 本机高级编码（桌面端运行 Pi）每轮结果写回，见 pi_engine.go
}
