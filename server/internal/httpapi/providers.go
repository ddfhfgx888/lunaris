package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 渠道的上游协议类型（channels.provider）。OpenRouter 不是单独的协议：它是 provider=openai 加 upstream_type=openrouter。
// 各协议的附加配置存在 channels.extra.cfg；密钥在 keys_enc。详见 docs/PROVIDERS.md。

var validProviders = []string{gateway.ProviderOpenAI, gateway.ProviderGemini, gateway.ProviderAnthropic, gateway.ProviderVertex, gateway.ProviderAzure, gateway.ProviderBedrock}

// provCfg 是 extra.cfg：只填所选协议用得到的字段。
type provCfg struct {
	Region           string            `json:"region,omitempty"`           // bedrock
	Project          string            `json:"project,omitempty"`          // vertex
	Location         string            `json:"location,omitempty"`         // vertex
	APIVersion       string            `json:"apiVersion,omitempty"`       // azure（空 = v1 路由）
	AnthropicVersion string            `json:"anthropicVersion,omitempty"` // anthropic
	AnthropicBeta    string            `json:"anthropicBeta,omitempty"`    // anthropic
	Deployments      map[string]string `json:"deployments,omitempty"`      // azure：上游模型名 → 部署名
	API              string            `json:"api,omitempty"`              // openai / azure：auto（空）| responses | chat
	// Caps：模型能力覆盖规则（优先于内置能力表，见 gateway/caps.go）：该渠道上哪类模型接受什么思考写法、是否接受 temperature 等
	Caps []gateway.CapRule `json:"caps,omitempty"`
}

func (c *provCfg) gw() gateway.ProviderCfg {
	if c == nil {
		return gateway.ProviderCfg{}
	}
	return gateway.ProviderCfg{Region: c.Region, Project: c.Project, Location: c.Location, APIVersion: c.APIVersion,
		AnthropicVersion: c.AnthropicVersion, AnthropicBeta: c.AnthropicBeta, Deployments: c.Deployments, API: c.API}
}

var (
	reRegion   = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d$`)
	reLocation = regexp.MustCompile(`^(global|[a-z]+-[a-z]+\d+|[a-z]+(-[a-z]+)*\d*)$`)
	reProject  = regexp.MustCompile(`^[a-z][a-z0-9-]{4,60}[a-z0-9]$`)
	reAPIVer   = regexp.MustCompile(`^[0-9A-Za-z._-]{1,40}$`)
	reDeploy   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reHeaderV  = regexp.MustCompile(`^[\x20-\x7e]{1,200}$`)
)

// validate 校验并规整配置；返回中文错误说明。provider 为空视为 openai。
func (c *provCfg) validate(provider string) string {
	if c == nil {
		return ""
	}
	c.Region, c.Project, c.Location = strings.TrimSpace(c.Region), strings.TrimSpace(c.Project), strings.ToLower(strings.TrimSpace(c.Location))
	c.APIVersion, c.AnthropicVersion, c.AnthropicBeta = strings.TrimSpace(c.APIVersion), strings.TrimSpace(c.AnthropicVersion), strings.TrimSpace(c.AnthropicBeta)
	if c.Region != "" && !reRegion.MatchString(c.Region) {
		return "cfg.region 不是有效的 AWS 区域（如 us-east-1）"
	}
	if c.Project != "" && !reProject.MatchString(c.Project) {
		return "cfg.project 不是有效的 GCP 项目 ID"
	}
	if c.Location != "" && !reLocation.MatchString(c.Location) {
		return "cfg.location 不是有效的 Vertex 区域（如 global、us-central1）"
	}
	if c.APIVersion != "" && !reAPIVer.MatchString(c.APIVersion) {
		return "cfg.apiVersion 格式不正确（如 2024-10-21；留空使用 v1 路由）"
	}
	if c.AnthropicVersion != "" && !reAPIVer.MatchString(c.AnthropicVersion) {
		return "cfg.anthropicVersion 格式不正确（如 2023-06-01）"
	}
	if c.AnthropicBeta != "" && !reHeaderV.MatchString(c.AnthropicBeta) {
		return "cfg.anthropicBeta 格式不正确"
	}
	c.API = strings.ToLower(strings.TrimSpace(c.API))
	if c.API == "auto" {
		c.API = ""
	}
	if c.API != "" && c.API != gateway.APIResponses && c.API != gateway.APIChat {
		return "cfg.api 只能是 auto、responses 或 chat"
	}
	if len(c.Caps) > 50 {
		return "cfg.caps 最多 50 条规则"
	}
	for i, r := range c.Caps {
		if err := gateway.ValidateCapRule(r); err != nil {
			return fmt.Sprintf("cfg.caps[%d]：%v", i, err)
		}
	}
	if len(c.Deployments) > 200 {
		return "cfg.deployments 最多 200 项"
	}
	for k, v := range c.Deployments {
		if strings.TrimSpace(k) == "" || len(k) > 200 || !reDeploy.MatchString(strings.TrimSpace(v)) {
			return "cfg.deployments 里的部署名只能是字母、数字与 . _ -（不超过 64 字）"
		}
	}
	other := func(name string, set bool, allowed ...string) string {
		if set && !slices.Contains(allowed, provider) {
			return "cfg." + name + " 只适用于 " + strings.Join(allowed, " / ") + " 渠道"
		}
		return ""
	}
	for _, m := range []string{
		other("api", c.API != "", gateway.ProviderOpenAI, gateway.ProviderAzure),
			other("region", c.Region != "", gateway.ProviderBedrock),
		other("project", c.Project != "", gateway.ProviderVertex),
		other("location", c.Location != "", gateway.ProviderVertex),
		other("apiVersion", c.APIVersion != "", gateway.ProviderAzure),
		other("deployments", len(c.Deployments) > 0, gateway.ProviderAzure),
		other("anthropicVersion", c.AnthropicVersion != "", gateway.ProviderAnthropic),
		other("anthropicBeta", c.AnthropicBeta != "", gateway.ProviderAnthropic),
	} {
		if m != "" {
			return m
		}
	}
	return ""
}

// validateProviderKey 在保存前校验某协议的密钥形状（不连网、不回显密钥内容）。
func validateProviderKey(provider, key string, cfg *provCfg) string {
	key = strings.TrimSpace(key)
	switch provider {
	case gateway.ProviderVertex:
		if strings.HasPrefix(key, "{") {
			sa, err := gateway.ParseServiceAccount(key)
			if err != nil {
				return "Vertex 服务账号 JSON 无效：" + err.Error()
			}
			if sa.ProjectID == "" && (cfg == nil || cfg.Project == "") {
				return "服务账号 JSON 里没有 project_id，请在渠道配置里填写项目 ID"
			}
		} else if strings.HasPrefix(key, "ya29.") && (cfg == nil || cfg.Project == "") {
			return "使用访问令牌时需要填写项目 ID"
		}
	case gateway.ProviderBedrock:
		creds, _, err := gateway.ParseAWSCreds(key)
		if err != nil {
			return "Bedrock 凭据无效：" + err.Error()
		}
		if creds != nil && (cfg == nil || cfg.Region == "") {
			return "使用 AWS 访问密钥时需要填写区域"
		}
	}
	return ""
}

// providerBaseRequired 报告该协议是否必须填 Base URL：OpenAI 兼容与 Azure 需要；其余有官方默认地址。
func providerBaseRequired(provider string) bool {
	return provider == "" || provider == gateway.ProviderOpenAI || provider == gateway.ProviderAzure
}

// checkProviderBase 校验管理员填的 Base URL。Azure 必须是 https；所有新协议的地址不能是内网 / 保留 IP 字面量（与模型列表请求用同一套 netguard 判断；
// 域名解析到内网的情况在实际发请求（拉模型列表、测试渠道）时由 netguard 拦截）。
func (s *Server) checkProviderBase(provider, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		if providerBaseRequired(provider) {
			return "该类型的渠道需要填写 Base URL（Azure 填资源端点，如 https://名称.openai.azure.com）"
		}
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "Base URL 必须是 http/https 地址"
	}
	if provider == gateway.ProviderAzure && u.Scheme != "https" && !s.AllowPrivateNet { // 开发 / 内网测试环境（AllowPrivateNet）才允许 http
		return "Azure 端点必须使用 https"
	}
	if provider != "" && provider != gateway.ProviderOpenAI && !s.AllowPrivateNet {
		if ip, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil && netguard.IsBlocked(ip) {
			return "Base URL 指向内网或保留地址，已被安全策略拒绝；如果是你自己的内网服务，请在服务器设置 LUNARIS_ALLOW_PRIVATE_NET=1 并重启"
		}
	}
	return ""
}

// ---------- 模型列表 / 测试渠道 ----------

type chanFull struct {
	ID, Name, Base, Provider, UpType string
	Keys                             [][]byte
	Extra                            chanExtra
}

func (s *Server) loadChanFull(ctx context.Context, id string) (*chanFull, error) {
	var c chanFull
	var extra []byte
	if err := s.DB.QueryRow(ctx, `SELECT id::text, name, base_url, provider, upstream_type, keys_enc, extra FROM channels WHERE id=$1`, id).
		Scan(&c.ID, &c.Name, &c.Base, &c.Provider, &c.UpType, &c.Keys, &extra); err != nil {
		return nil, err
	}
	c.Extra = parseChanExtra(extra)
	return &c, nil
}

func (s *Server) firstKey(c *chanFull) (string, error) {
	for _, k := range c.Keys {
		if v, err := s.Vault.Open(k); err == nil {
			return v, nil
		}
	}
	return "", errors.New("渠道没有可用的 Key")
}

// providerGET 向上游发一个 GET（走 netguard），返回响应体。headers 里的密钥不会进入错误信息。
func (s *Server) providerGET(ctx context.Context, rawURL string, hdr map[string]string, signer func(*http.Request) error) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchModelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("渠道的 Base URL 无效")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	if signer != nil {
		if err := signer(req); err != nil {
			return nil, err
		}
	}
	resp, err := netguard.Client(fetchModelsTimeout, s.AllowPrivateNet).Do(req)
	if err != nil {
		switch {
		case errors.Is(err, netguard.ErrBlocked):
			return nil, errors.New(msgPrivateNet)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, errors.New("请求上游超时（15 秒），请检查渠道地址是否可达")
		}
		return nil, errors.New("无法连接上游：" + trunc(err.Error(), 160))
	}
	defer resp.Body.Close()
	body := make([]byte, 0, 4096)
	buf := make([]byte, 32<<10)
	for len(body) < 8<<20 {
		n, rerr := resp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if rerr != nil {
			break
		}
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("上游拒绝了渠道的凭据（HTTP %d），请检查密钥与权限", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return nil, fmt.Errorf("上游不支持该模型列表接口（HTTP %d），请手动添加模型", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("上游返回 HTTP %d：%s", resp.StatusCode, trunc(scrubSecretsForLog(string(body)), 160))
	}
	return body, nil
}

// listProviderModels 取渠道可用的上游模型名。没有模型列表接口的协议（Azure、Vertex）返回说明，管理员手动添加模型。
func (s *Server) listProviderModels(ctx context.Context, c *chanFull, key string) ([]string, error) {
	switch c.Provider {
	case gateway.ProviderGemini:
		base := strings.TrimRight(strings.TrimSpace(c.Base), "/")
		if base == "" {
			base = gateway.GeminiDefaultBase
		}
		var names []string
		token := ""
		for page := 0; page < 10; page++ {
			u := base + "/models?pageSize=1000"
			if token != "" {
				u += "&pageToken=" + url.QueryEscape(token)
			}
			body, err := s.providerGET(ctx, u, map[string]string{"x-goog-api-key": key}, nil)
			if err != nil {
				return nil, err
			}
			var d struct {
				Models []struct {
					Name    string   `json:"name"`
					Methods []string `json:"supportedGenerationMethods"`
				} `json:"models"`
				Next string `json:"nextPageToken"`
			}
			if json.Unmarshal(body, &d) != nil {
				return nil, errors.New("上游返回的模型列表无法解析")
			}
			for _, m := range d.Models {
				if len(m.Methods) == 0 || slices.Contains(m.Methods, "generateContent") {
					names = append(names, strings.TrimPrefix(m.Name, "models/"))
				}
			}
			if token = d.Next; token == "" {
				break
			}
		}
		return names, nil
	case gateway.ProviderAnthropic:
		base := strings.TrimRight(strings.TrimSpace(c.Base), "/")
		if base == "" {
			base = gateway.AnthropicDefaultBase
		}
		ver := c.Extra.Cfg.gw().AnthropicVersion
		if ver == "" {
			ver = "2023-06-01"
		}
		var names []string
		after := ""
		for page := 0; page < 20; page++ {
			u := base + "/models?limit=1000"
			if after != "" {
				u += "&after_id=" + url.QueryEscape(after)
			}
			body, err := s.providerGET(ctx, u, map[string]string{"x-api-key": key, "anthropic-version": ver}, nil)
			if err != nil {
				return nil, err
			}
			var d struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
				HasMore bool   `json:"has_more"`
				LastID  string `json:"last_id"`
			}
			if json.Unmarshal(body, &d) != nil {
				return nil, errors.New("上游返回的模型列表无法解析")
			}
			for _, m := range d.Data {
				names = append(names, m.ID)
			}
			if !d.HasMore || d.LastID == "" {
				break
			}
			after = d.LastID
		}
		return names, nil
	case gateway.ProviderBedrock:
		creds, bearer, err := gateway.ParseAWSCreds(key)
		if err != nil {
			return nil, err
		}
		region := c.Extra.Cfg.gw().Region
		host := strings.TrimRight(strings.TrimSpace(c.Base), "/")
		if host == "" {
			host = "https://bedrock." + region + ".amazonaws.com" // 控制面主机（与 bedrock-runtime 不同）
		} else if strings.Contains(host, "bedrock-runtime.") {
			host = strings.Replace(host, "bedrock-runtime.", "bedrock.", 1)
		}
		signer := func(req *http.Request) error {
			if bearer != "" {
				req.Header.Set("Authorization", "Bearer "+bearer)
				return nil
			}
			req.Header.Set("Content-Type", "application/json")
			gateway.SignV4(req, nil, creds, region, "bedrock", time.Now())
			return nil
		}
		var names []string
		body, err := s.providerGET(ctx, host+"/foundation-models?byOutputModality=TEXT", nil, signer)
		if err != nil {
			return nil, err
		}
		var d struct {
			Models []struct {
				ID string `json:"modelId"`
			} `json:"modelSummaries"`
		}
		if json.Unmarshal(body, &d) != nil {
			return nil, errors.New("上游返回的模型列表无法解析")
		}
		for _, m := range d.Models {
			names = append(names, m.ID)
		}
		// 跨区域推理配置文件（us.… / eu.… 等）；取不到不算失败
		if pb, err := s.providerGET(ctx, host+"/inference-profiles?maxResults=1000", nil, signer); err == nil {
			var p struct {
				Profiles []struct {
					ID string `json:"inferenceProfileId"`
				} `json:"inferenceProfileSummaries"`
			}
			if json.Unmarshal(pb, &p) == nil {
				for _, x := range p.Profiles {
					names = append(names, x.ID)
				}
			}
		}
		return names, nil
	case gateway.ProviderVertex:
		return nil, errors.New("Vertex AI 没有可供这里调用的模型列表接口，请在“添加模型”里手动填写模型名（如 gemini-2.5-flash、claude-sonnet-4-6）")
	case gateway.ProviderAzure:
		return nil, errors.New("Azure 的数据面没有文档化的部署列表接口，请手动添加模型：模型名填部署名，或在渠道配置的部署名映射里对应")
	}
	return s.fetchUpstreamModels(ctx, c.Base, key)
}

// testChannel：POST /platform/channels/{id}/test  {"model":"上游模型名"}
// 用渠道自己的协议发一次最小的真实对话请求，返回是否成功、耗时、回复片段与用量。不写入用户数据，不计费。
func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	var in struct {
		Model string `json:"model"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Model = strings.TrimSpace(in.Model)
	if in.Model == "" || len(in.Model) > 200 {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "请填写要测试的上游模型名")
		return
	}
	c, err := s.loadChanFull(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	key, err := s.firstKey(c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key")
		return
	}
	cand := routeCand{ChannelID: c.ID, ChannelName: c.Name, BaseURL: c.Base, Upstream: in.Model, Provider: c.Provider, UpstreamType: c.UpType, Extra: c.Extra}
	req := decorateRequest(gateway.Request{BaseURL: c.Base, APIKey: key, Model: in.Model, MaxTokens: 64,
		Messages: []gateway.Message{{Role: "user", Content: "Reply with the single word: OK"}}}, cand)
	if c.Provider != gateway.ProviderOpenAI && s.checkProviderBase(c.Provider, c.Base) != "" && strings.TrimSpace(c.Base) != "" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", s.checkProviderBase(c.Provider, c.Base))
		return
	}
	// 测试请求本身只带最少的参数，所以另外算一遍：聊天里设置了采样 / 思考参数时，这个模型会省略哪些
	dropped := gateway.DroppedParams(req)
	for i, d := range dropped {
		param, why, _ := strings.Cut(d, "：")
		dropped[i] = i18n.For(w, param) + ": " + i18n.For(w, why)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	start := time.Now()
	events := make(chan gateway.Event, 16)
	go gateway.Stream(ctx, req, events)
	var text strings.Builder
	var usage *gateway.Usage
	var ferr error
	for e := range events {
		if e.Err != nil && ferr == nil {
			ferr = e.Err
		}
		text.WriteString(e.Text)
		if e.Usage != nil {
			usage = e.Usage
		}
	}
	out := map[string]any{"latencyMs": time.Since(start).Milliseconds(), "provider": c.Provider, "dropped": nonNil(dropped)}
	if ferr != nil {
		// 管理员能看到完整的上游错误（已截断，不含密钥）
		msg := i18n.For(w, friendlyUpstreamError(ferr, in.Model, c.Name))
		if !errors.Is(ferr, netguard.ErrBlocked) {
			msg += " | " + i18n.For(w, scrubSecretsForLog(strings.ReplaceAll(ferr.Error(), key, "[REDACTED]")))
		}
		out["ok"], out["error"] = false, trunc(msg, 400)
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["ok"], out["reply"] = true, trunc(strings.TrimSpace(text.String()), 200)
	if usage != nil {
		out["usage"] = map[string]any{"input": usage.Input, "output": usage.Output, "cachedInput": usage.CachedInput}
	}
	s.audit(r, "channel.test", "channel", id, map[string]any{"model": in.Model, "provider": c.Provider})
	writeJSON(w, http.StatusOK, out)
}

// openaiWireCands 过滤出走 OpenAI 协议的候选（provider 为空或 openai）。
func openaiWireCands(in []routeCand) []routeCand {
	out := in[:0:0]
	for _, c := range in {
		if c.Provider == "" || c.Provider == gateway.ProviderOpenAI {
			out = append(out, c)
		}
	}
	return out
}

// listChannelNames：自动分流用的模型名读取；非 OpenAI 协议走各自的列表接口。
func (s *Server) listChannelNames(ctx context.Context, id, base, key string) ([]string, error) {
	if cf, err := s.loadChanFull(ctx, id); err == nil && cf.Provider != gateway.ProviderOpenAI {
		return s.listProviderModels(ctx, cf, key)
	}
	return s.fetchUpstreamModels(ctx, base, key)
}

// providerCaps：GET /platform/provider-caps —— 内置的模型能力表（只读），管理端据此展示并让管理员写覆盖规则。
func (s *Server) providerCaps(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": gateway.BuiltinCapRules()})
}