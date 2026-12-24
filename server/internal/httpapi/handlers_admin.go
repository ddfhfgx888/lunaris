package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 渠道（只有平台管理员；Key 加密保存，永不回显）----------

type channelIn struct {
	Name     string   `json:"name"`
	BaseURL  string   `json:"baseUrl"`
	Keys     []string `json:"keys"`
	Priority int      `json:"priority"`
	Weight   int      `json:"weight"`
	// Provider：上游协议（openai 默认 | gemini | anthropic | vertex | azure | bedrock）
	Provider *string `json:"provider"`
	upstreamIn
}

// upstreamIn 是渠道上与上游同步相关的可选字段。
type upstreamIn struct {
	UpstreamType   *string         `json:"upstreamType"`
	UpstreamToken  *string         `json:"upstreamToken"` // 只写不读；空字符串 = 清除
	UpstreamUserID *string         `json:"upstreamUserId"`
	SyncSettings   json.RawMessage `json:"syncSettings"`
	// Extra：渠道附加配置（OpenRouter 的 httpReferer / xTitle / provider 偏好），整体替换；null 或不传 = 不改
	Extra json.RawMessage `json:"extra"`
}

// resolve 校验并生成要写库的值：tokenSet 表示要改令牌；settings 为合并后的同步设置（未提交则为 nil）。
func (u *upstreamIn) resolve(s *Server, old syncSettings) (typ *string, tokenSet bool, token []byte, userID *string, settings []byte, msg string) {
	if u.UpstreamType != nil {
		if !slices.Contains(validUpstreamTypes, *u.UpstreamType) {
			return nil, false, nil, nil, nil, "upstreamType 只能是 openai、newapi、oneapi 或 openrouter"
		}
		typ = u.UpstreamType
	}
	if u.UpstreamToken != nil {
		tokenSet = true
		if t := strings.TrimSpace(*u.UpstreamToken); t != "" {
			token = s.Vault.Seal(t)
		}
	}
	if u.UpstreamUserID != nil {
		v := strings.TrimSpace(*u.UpstreamUserID)
		if len(v) > 40 {
			return nil, false, nil, nil, nil, "upstreamUserId 过长"
		}
		userID = &v
	}
	if len(u.SyncSettings) > 0 && string(u.SyncSettings) != "null" {
		ns, m := validateSyncSettings(u.SyncSettings, old)
		if m != "" {
			return nil, false, nil, nil, nil, m
		}
		settings, _ = json.Marshal(ns)
	}
	return
}

func (s *Server) createChannel(w http.ResponseWriter, r *http.Request) {
	var in channelIn
	if !decode(w, r, &in) {
		return
	}
	provider := gateway.ProviderOpenAI
	if in.Provider != nil && *in.Provider != "" {
		provider = *in.Provider
	}
	if !slices.Contains(validProviders, provider) {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "provider 只能是 openai、gemini、anthropic、vertex、azure 或 bedrock")
		return
	}
	if provider != gateway.ProviderOpenAI && in.UpstreamType != nil && *in.UpstreamType != "" && *in.UpstreamType != "openai" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "非 OpenAI 协议的渠道不能同时设置 New API / One API / OpenRouter 上游类型")
		return
	}
	if msg := s.checkProviderBase(provider, in.BaseURL); msg != "" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.BaseURL))
	if err != nil || len(in.Keys) == 0 || strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "名称和至少一个 Key 必填")
		return
	}
	var cfgIn *provCfg
	if len(in.Extra) > 0 && string(in.Extra) != "null" {
		cfgIn = parseChanExtra(in.Extra).Cfg
	}
	enc := make([][]byte, 0, len(in.Keys))
	for _, k := range in.Keys {
		if k = strings.TrimSpace(k); k != "" {
			if cfgIn != nil {
				_ = cfgIn.validate(provider)
			}
			if msg := validateProviderKey(provider, k, cfgIn); msg != "" {
				writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
				return
			}
			enc = append(enc, s.Vault.Seal(k))
		}
	}
	if in.Weight < 1 {
		in.Weight = 1
	}
	typ, tokenSet, token, upUser, settings, msg := in.upstreamIn.resolve(s, syncSettings{}.withDefaults())
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
		return
	}
	extra := []byte("{}")
	if len(in.Extra) > 0 && string(in.Extra) != "null" {
		if extra, msg = validateChanExtra(in.Extra, provider); msg != "" {
			writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
			return
		}
	}
	if typ == nil {
		d := "openai"
		typ = &d
	}
	if settings == nil {
		settings = []byte("{}")
	}
	var tokenArg any
	if tokenSet && token != nil {
		tokenArg = token
	}
	var id string
	err = s.DB.QueryRow(r.Context(),
		`INSERT INTO channels (name,base_url,keys_enc,priority,weight,upstream_type,upstream_token_enc,upstream_user_id,sync_settings,extra,provider)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($8,''),$9,$10,$11) RETURNING id`,
		in.Name, strings.TrimRight(strings.TrimSpace(u.String()), "/"), enc, in.Priority, in.Weight, *typ, tokenArg, upUser, settings, extra, provider).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "channel.create", "channel", id, map[string]any{"name": in.Name, "baseUrl": in.BaseURL, "keys": len(enc), "upstreamType": *typ, "provider": provider})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// ---------- 设置（品牌、注册策略）----------

var allowedSettings = map[string]bool{"brand": true, "registration": true, "sandbox": true, "security": true, "defaults": true, "auto_effort": true, "video_generation": true, "video_understanding": true, "billing": true, "claude_nostream_after_tools": true, "identity_prompt": true, "personalization": true, "routing_purpose": true, "line_select": true, "code_engine_pi": true, "invite_rewards": true, "org_creation": true, "support": true, "team": true, "hybrid_routing": true, "website": true}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT key, value FROM settings`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v json.RawMessage
		if rows.Scan(&k, &v) == nil && !hiddenSettings[k] { // 邮件 / Google / Turnstile 含加密密钥，只走 /platform/auth-settings
			out[k] = v
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	if !allowedSettings[key] {
		writeErr(w, http.StatusNotFound, "setting.unknown", "未知设置项")
		return
	}
	var v json.RawMessage
	if !decode(w, r, &v) {
		return
	}
	if key == "registration" {
		var p string
		if json.Unmarshal(v, &p) != nil || (p != "open" && p != "approval" && p != "invite_only" && p != "closed") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "注册策略只能是 open / approval / invite_only / closed")
			return
		}
	}
	if key == "invite_rewards" {
		if msg := validInviteRewards(v); msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
	}
	if key == "team" {
		nv, msg := validateTeamSettings(v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = nv
	}
	if key == "org_creation" {
		nv, msg := validateOrgCreation(v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = nv
	}
	if key == "security" {
		var m struct {
			AllowAutoApproval *bool `json:"allowAutoApproval"`
		}
		if json.Unmarshal(v, &m) != nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "security 必须是对象，如 {\"allowAutoApproval\": true}")
			return
		}
	}
	if key == "video_generation" || key == keyVideoUnderstanding || key == "website" {
		var m struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", key+" 应形如 {\"enabled\": false}")
			return
		}
		if key == keyVideoUnderstanding {
			v, _ = json.Marshal(map[string]bool{"enabled": *m.Enabled}) // 只存 enabled，丢掉多余字段
		}
	}
	if key == "claude_nostream_after_tools" {
		var m struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "claude_nostream_after_tools 应形如 {\"enabled\": true}")
			return
		}
	}
	if key == "code_engine_pi" {
		var m struct {
			Cloud *bool `json:"cloud"`
		}
		if json.Unmarshal(v, &m) != nil || m.Cloud == nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "code_engine_pi 应形如 {\"cloud\": true}")
			return
		}
	}
	if key == "personalization" {
		var m struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "personalization 应形如 {\"enabled\": true}")
			return
		}
	}
	if key == "identity_prompt" {
		var m struct {
			Enabled *bool `json:"enabled"`
		}
		if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "identity_prompt 应形如 {\"enabled\": true}")
			return
		}
	}
	if key == "auto_effort" {
		var m struct {
			Enabled     *bool  `json:"enabled"`
			Sensitivity string `json:"sensitivity"`
		}
		if json.Unmarshal(v, &m) != nil || (m.Sensitivity != "" && m.Sensitivity != "low" && m.Sensitivity != "balanced" && m.Sensitivity != "high") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "auto_effort 应形如 {\"enabled\": true, \"sensitivity\": \"balanced\"}，sensitivity 只能是 low / balanced / high")
			return
		}
	}
	if key == "billing" {
		prev := s.billingCfg(r.Context())
		var asked map[string]any
		if json.Unmarshal(v, &asked) == nil && asked != nil && asked["disabled"] == nil && prev.Disabled { // 旧客户端保存币种时保持开放模式
			asked["disabled"] = true
			v, _ = json.Marshal(asked)
		}
		norm, msg := validateBillingKeep(v, prev.CostBasis, prev.UsdRateMode)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = norm
	}
	if key == "routing_purpose" {
		norm, msg := validateRoutingPurpose(v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = norm
	}
	if key == "hybrid_routing" {
		norm, msg := validateHybridRouting(v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = norm
	}
	if key == "line_select" {
		norm, msg := validateLineSelect(v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = norm
	}
	if key == "defaults" {
		norm, msg := s.validateDefaults(r.Context(), v)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
			return
		}
		v = norm
	}
	_, err := s.DB.Exec(r.Context(),
		`INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, key, []byte(v))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if key == "billing" {
		s.invalidateBilling()
	}
	s.audit(r, "setting.update", "setting", key, v)
	w.WriteHeader(http.StatusNoContent)
}

// validateDefaults 校验平台默认模型：{chat,title,summary,research,transcribe,speech,image,video} 的模型 slug（空字符串表示清除）。
func (s *Server) validateDefaults(ctx context.Context, v json.RawMessage) (json.RawMessage, string) {
	var in map[string]string
	if json.Unmarshal(v, &in) != nil {
		return nil, "defaults 必须是对象，如 {\"chat\": \"gpt-4o\"}，值为模型 slug"
	}
	out := map[string]string{}
	for k, slug := range in {
		if !slices.Contains(defaultModelKinds, k) {
			return nil, "defaults 不支持的键：" + k + "（可用：chat、title、summary、research、transcribe、speech、image、video）"
		}
		if slug = strings.TrimSpace(slug); slug == "" {
			continue
		}
		var caps []string
		if s.DB.QueryRow(ctx, `SELECT capabilities FROM models WHERE slug=$1 AND enabled`, slug).Scan(&caps) != nil {
			return nil, "模型 " + slug + " 不存在或未启用"
		}
		if !modelFitsKind(caps, k) {
			if need := kindCapability(k); need != "" {
				return nil, "模型 " + slug + " 不具备 " + need + " 能力，不能作为 " + k + " 的默认模型"
			}
			return nil, "听写或朗读专用模型不能作为 " + k + " 的默认模型"
		}
		out[k] = slug
	}
	b, _ := json.Marshal(out)
	return b, ""
}
