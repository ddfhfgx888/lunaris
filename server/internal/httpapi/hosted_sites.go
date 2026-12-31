package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 站点托管（Hosted Sites）与分布式部署节点管理：
//   - 用户可将 AI 生成的网页 / 应用（HTML / SVG / Markdown / React）一键发布为可访问站点；
//   - 支持多节点分布式托管（默认节点 / 权重分配 / 远端节点 Webhook 同步推送）；
//   - 支持细粒度分享权限（私密 / 持链接可见 / 组织内可见 / 指定用户邮箱 / 公开）与沙箱 CSP 隔离。

const keyHostedSites = "hosted_sites"

var (
	siteSlugRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	siteReserved   = map[string]bool{"api": true, "app": true, "admin": true, "s": true, "sites": true, "static": true, "assets": true, "auth": true, "support": true, "health": true, "healthz": true, "readyz": true}
	siteDomainRe   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)
	siteVisAllowed = map[string]bool{"private": true, "link": true, "org": true, "users": true, "public": true}
	siteRunAllowed = map[string]bool{"html": true, "svg": true, "markdown": true, "react": true, "bundle": true}
)

type hostedSitesSettings struct {
	Enabled             bool   `json:"enabled"`
	AllowPublic         bool   `json:"allowPublic"`
	AllowCustomSlug     bool   `json:"allowCustomSlug"`
	MaxSitesPerUser     int    `json:"maxSitesPerUser"`
	MaxSizeKB           int    `json:"maxSizeKb"`
	DefaultBaseURL      string `json:"defaultBaseUrl"`
	DistributedStrategy string `json:"distributedStrategy"` // default | weighted | round_robin
	AutoPublishDefault  string `json:"autoPublishDefault"`  // link | private | public | org
	SandboxCSP          string `json:"sandboxCsp"`
}

func defaultHostedSitesSettings() hostedSitesSettings {
	return hostedSitesSettings{
		Enabled:             true,
		AllowPublic:         true,
		AllowCustomSlug:     true,
		MaxSitesPerUser:     30,
		MaxSizeKB:           2048,
		DefaultBaseURL:      "",
		DistributedStrategy: "weighted",
		AutoPublishDefault:  "link",
		SandboxCSP:          "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads; default-src 'self' https: data: blob: 'unsafe-inline' 'unsafe-eval'; frame-ancestors 'self'",
	}
}

func (s *Server) hostedSitesCfg(ctx context.Context) hostedSitesSettings {
	cfg := defaultHostedSitesSettings()
	var saved hostedSitesSettings
	if s.loadSetting(ctx, keyHostedSites, &saved) {
		cfg.Enabled = saved.Enabled
		cfg.AllowPublic = saved.AllowPublic
		cfg.AllowCustomSlug = saved.AllowCustomSlug
		if saved.MaxSitesPerUser > 0 {
			cfg.MaxSitesPerUser = saved.MaxSitesPerUser
		}
		if saved.MaxSizeKB > 0 {
			cfg.MaxSizeKB = saved.MaxSizeKB
		}
		cfg.DefaultBaseURL = strings.TrimRight(strings.TrimSpace(saved.DefaultBaseURL), "/")
		if saved.DistributedStrategy == "default" || saved.DistributedStrategy == "weighted" || saved.DistributedStrategy == "round_robin" {
			cfg.DistributedStrategy = saved.DistributedStrategy
		}
		if siteVisAllowed[saved.AutoPublishDefault] {
			cfg.AutoPublishDefault = saved.AutoPublishDefault
		}
		if strings.TrimSpace(saved.SandboxCSP) != "" {
			cfg.SandboxCSP = strings.TrimSpace(saved.SandboxCSP)
		}
	}
	return cfg
}

type siteNodeRow struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Region         string     `json:"region"`
	PublicBaseURL  string     `json:"publicBaseUrl"`
	DeployEndpoint string     `json:"deployEndpoint"`
	HasSecret      bool       `json:"hasSecret"`
	Enabled        bool       `json:"enabled"`
	IsDefault      bool       `json:"isDefault"`
	Weight         int        `json:"weight"`
	Status         string     `json:"status"`
	LastCheckedAt  *time.Time `json:"lastCheckedAt"`
	LastError      string     `json:"lastError"`
	SiteCount      int        `json:"siteCount,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type hostedSiteShare struct {
	ID          string `json:"id,omitempty"`
	TargetType  string `json:"targetType"`
	TargetValue string `json:"targetValue"`
	Role        string `json:"role"`
}

type hostedSiteView struct {
	ID                 string            `json:"id"`
	OwnerID            string            `json:"ownerId"`
	OwnerEmail         string            `json:"ownerEmail,omitempty"`
	OrgID              string            `json:"orgId,omitempty"`
	ChatID             string            `json:"chatId,omitempty"`
	ArtifactIdentifier string            `json:"artifactIdentifier,omitempty"`
	Slug               string            `json:"slug"`
	Title              string            `json:"title"`
	Description        string            `json:"description"`
	Runtime            string            `json:"runtime"`
	Content            string            `json:"content,omitempty"`
	Visibility         string            `json:"visibility"`
	Published          bool              `json:"published"`
	NodeID             string            `json:"nodeId,omitempty"`
	NodeName           string            `json:"nodeName,omitempty"`
	NodeRegion         string            `json:"nodeRegion,omitempty"`
	CustomDomain       string            `json:"customDomain,omitempty"`
	URL                string            `json:"url"`
	PreviewURL         string            `json:"previewUrl"`
	Version            int               `json:"version"`
	Views              int64             `json:"views"`
	LastViewedAt       *time.Time        `json:"lastViewedAt"`
	Shares             []hostedSiteShare `json:"shares"`
	IsOwner            bool              `json:"isOwner"`
	CreatedAt          time.Time         `json:"createdAt"`
	UpdatedAt          time.Time         `json:"updatedAt"`
}

func (s *Server) hostedSiteBaseURL(r *http.Request, cfg hostedSitesSettings, nodeBase string) string {
	if strings.TrimSpace(nodeBase) != "" {
		return strings.TrimRight(strings.TrimSpace(nodeBase), "/")
	}
	if cfg.DefaultBaseURL != "" {
		return cfg.DefaultBaseURL
	}
	return strings.TrimRight(s.integrationBaseURL(r), "/") + "/s"
}

func buildHostedSiteURL(base, slug, customDomain string) string {
	if strings.TrimSpace(customDomain) != "" {
		return "https://" + strings.TrimSpace(customDomain)
	}
	if strings.Contains(base, "{slug}") {
		return strings.ReplaceAll(base, "{slug}", slug)
	}
	return strings.TrimRight(base, "/") + "/" + slug
}

func slugifySite(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) < 3 || siteReserved[out] {
		buf := make([]byte, 4)
		_, _ = rand.Read(buf)
		out = "site-" + hex.EncodeToString(buf)
	}
	return out
}

func randomSiteSuffix() string {
	buf := make([]byte, 3)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (s *Server) pickSiteNode(ctx context.Context, requestedID string, strategy string) (id, baseURL, deployEndpoint string, secretEnc []byte, err error) {
	if requestedID != "" && uuidRe.MatchString(requestedID) {
		err = s.DB.QueryRow(ctx, `SELECT id::text, public_base_url, deploy_endpoint, api_secret_enc FROM site_nodes WHERE id=$1::uuid AND enabled`, requestedID).
			Scan(&id, &baseURL, &deployEndpoint, &secretEnc)
		if err == nil {
			return id, baseURL, deployEndpoint, secretEnc, nil
		}
	}
	rows, qerr := s.DB.Query(ctx, `
		SELECT n.id::text, n.public_base_url, n.deploy_endpoint, n.api_secret_enc, n.is_default, n.weight,
		       (SELECT count(*) FROM hosted_sites hs WHERE hs.node_id = n.id) AS cnt
		FROM site_nodes n
		WHERE n.enabled AND n.status <> 'offline'
		ORDER BY n.is_default DESC, n.weight DESC, n.created_at ASC`)
	if qerr != nil {
		return "", "", "", nil, nil
	}
	defer rows.Close()
	type cand struct {
		id, base, ep string
		sec          []byte
		isDef        bool
		weight       int
		cnt          int
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if rows.Scan(&c.id, &c.base, &c.ep, &c.sec, &c.isDef, &c.weight, &c.cnt) == nil {
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		return "", "", "", nil, nil
	}
	chosen := cands[0]
	if strategy == "round_robin" {
		best := cands[0]
		for _, c := range cands[1:] {
			if c.cnt < best.cnt {
				best = c
			}
		}
		chosen = best
	} else if strategy == "weighted" {
		// Pick node with lowest (siteCount / weight) ratio for balanced distributed placement
		best := cands[0]
		bestScore := float64(best.cnt+1) / float64(max(1, best.weight))
		for _, c := range cands[1:] {
			sc := float64(c.cnt+1) / float64(max(1, c.weight))
			if sc < bestScore {
				best = c
				bestScore = sc
			}
		}
		chosen = best
	}
	return chosen.id, chosen.base, chosen.ep, chosen.sec, nil
}

func (s *Server) pushSiteToRemoteNode(ctx context.Context, deployEndpoint string, secretEnc []byte, action string, payload map[string]any) error {
	ep := strings.TrimSpace(deployEndpoint)
	if ep == "" {
		return nil
	}
	raw, _ := json.Marshal(map[string]any{
		"action":    action,
		"timestamp": time.Now().Unix(),
		"site":      payload,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if len(secretEnc) > 0 && s.Vault != nil {
		if secret, oerr := s.Vault.Open(secretEnc); oerr == nil && secret != "" {
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(raw)
			req.Header.Set("X-Lunaris-Site-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			req.Header.Set("Authorization", "Bearer "+secret)
		}
	}
	hc := netguard.Client(12*time.Second, s.AllowPrivateNet)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("远端节点返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *Server) loadSiteShares(ctx context.Context, siteID string) []hostedSiteShare {
	out := []hostedSiteShare{}
	rows, err := s.DB.Query(ctx, `SELECT id::text, target_type, target_value, role FROM hosted_site_shares WHERE site_id=$1::uuid ORDER BY created_at ASC`, siteID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sh hostedSiteShare
		if rows.Scan(&sh.ID, &sh.TargetType, &sh.TargetValue, &sh.Role) == nil {
			out = append(out, sh)
		}
	}
	return out
}

func (s *Server) replaceSiteShares(ctx context.Context, siteID string, shares []hostedSiteShare) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM hosted_site_shares WHERE site_id=$1::uuid`, siteID); err != nil {
		return err
	}
	for _, sh := range shares {
		tt := strings.TrimSpace(sh.TargetType)
		tv := strings.TrimSpace(sh.TargetValue)
		if tt == "" {
			tt = "email"
		}
		if tt == "email" {
			tv = strings.ToLower(tv)
		}
		if (tt != "user" && tt != "email" && tt != "org") || tv == "" {
			continue
		}
		role := sh.Role
		if role != "editor" {
			role = "viewer"
		}
		_, _ = tx.Exec(ctx, `
			INSERT INTO hosted_site_shares (site_id, target_type, target_value, role)
			VALUES ($1::uuid, $2, $3, $4) ON CONFLICT (site_id, target_type, target_value) DO UPDATE SET role=EXCLUDED.role`,
			siteID, tt, tv, role)
	}
	return tx.Commit(ctx)
}

func (s *Server) loadHostedSiteView(ctx context.Context, r *http.Request, siteID, viewerID string, includeContent bool) (*hostedSiteView, error) {
	cfg := s.hostedSitesCfg(ctx)
	var v hostedSiteView
	var nodeBase string
	err := s.DB.QueryRow(ctx, `
		SELECT hs.id::text, hs.owner_id::text, COALESCE(u.email,''), COALESCE(hs.org_id::text,''), COALESCE(hs.chat_id::text,''),
		       hs.artifact_identifier, hs.slug, hs.title, hs.description, hs.runtime, hs.content, hs.visibility, hs.published,
		       COALESCE(hs.node_id::text,''), COALESCE(n.name,''), COALESCE(n.region,''), COALESCE(n.public_base_url,''),
		       hs.custom_domain, hs.version, hs.views, hs.last_viewed_at, hs.created_at, hs.updated_at
		FROM hosted_sites hs
		LEFT JOIN users u ON u.id = hs.owner_id
		LEFT JOIN site_nodes n ON n.id = hs.node_id
		WHERE hs.id = $1::uuid`, siteID).Scan(
		&v.ID, &v.OwnerID, &v.OwnerEmail, &v.OrgID, &v.ChatID,
		&v.ArtifactIdentifier, &v.Slug, &v.Title, &v.Description, &v.Runtime, &v.Content, &v.Visibility, &v.Published,
		&v.NodeID, &v.NodeName, &v.NodeRegion, &nodeBase,
		&v.CustomDomain, &v.Version, &v.Views, &v.LastViewedAt, &v.CreatedAt, &v.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if !includeContent {
		v.Content = ""
	}
	base := s.hostedSiteBaseURL(r, cfg, nodeBase)
	v.URL = buildHostedSiteURL(base, v.Slug, v.CustomDomain)
	v.PreviewURL = strings.TrimRight(s.integrationBaseURL(r), "/") + "/api/v1/sites/view/" + v.Slug
	v.IsOwner = viewerID != "" && v.OwnerID == viewerID
	v.Shares = s.loadSiteShares(ctx, v.ID)
	return &v, nil
}

// ---------- 用户站点管理接口 (/api/v1/sites/*) ----------

func (s *Server) getHostedSitesConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.hostedSitesCfg(ctx)
	nodes := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, name, region, public_base_url, is_default, status FROM site_nodes WHERE enabled ORDER BY is_default DESC, weight DESC, name ASC`); err == nil {
		for rows.Next() {
			var id, name, region, base, st string
			var isDef bool
			if rows.Scan(&id, &name, &region, &base, &isDef, &st) == nil {
				nodes = append(nodes, map[string]any{
					"id": id, "name": name, "region": region, "publicBaseUrl": base, "isDefault": isDef, "status": st,
				})
			}
		}
		rows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":            cfg.Enabled,
		"allowPublic":        cfg.AllowPublic,
		"allowCustomSlug":    cfg.AllowCustomSlug,
		"maxSitesPerUser":    cfg.MaxSitesPerUser,
		"maxSizeKb":          cfg.MaxSizeKB,
		"defaultBaseUrl":     s.hostedSiteBaseURL(r, cfg, ""),
		"autoPublishDefault": cfg.AutoPublishDefault,
		"nodes":              nodes,
	})
}

func (s *Server) listHostedSites(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope == "" {
		scope = "all"
	}
	var userEmail string
	_ = s.DB.QueryRow(ctx, `SELECT lower(email) FROM users WHERE id=$1::uuid`, c.UserID).Scan(&userEmail)

	var q string
	var args []any
	switch scope {
	case "mine":
		q = `SELECT hs.id::text FROM hosted_sites hs WHERE hs.owner_id=$1::uuid ORDER BY hs.updated_at DESC LIMIT 200`
		args = []any{c.UserID}
	case "shared":
		q = `SELECT hs.id::text FROM hosted_sites hs
		     WHERE hs.owner_id <> $1::uuid AND hs.published AND (
		       (hs.visibility='org' AND hs.org_id IS NOT NULL AND hs.org_id::text=$2)
		       OR EXISTS (
		         SELECT 1 FROM hosted_site_shares sh
		         WHERE sh.site_id = hs.id AND (
		           (sh.target_type='user' AND sh.target_value=$1::text)
		           OR (sh.target_type='email' AND sh.target_value=$3)
		           OR (sh.target_type='org' AND sh.target_value=$2)
		         )
		       )
		     )
		     ORDER BY hs.updated_at DESC LIMIT 200`
		args = []any{c.UserID, c.OrgID, userEmail}
	default:
		q = `SELECT hs.id::text FROM hosted_sites hs
		     WHERE hs.owner_id=$1::uuid OR (
		       hs.published AND (
		         (hs.visibility='org' AND hs.org_id IS NOT NULL AND hs.org_id::text=$2)
		         OR EXISTS (
		           SELECT 1 FROM hosted_site_shares sh
		           WHERE sh.site_id = hs.id AND (
		             (sh.target_type='user' AND sh.target_value=$1::text)
		             OR (sh.target_type='email' AND sh.target_value=$3)
		             OR (sh.target_type='org' AND sh.target_value=$2)
		           )
		         )
		       )
		     )
		     ORDER BY hs.updated_at DESC LIMIT 200`
		args = []any{c.UserID, c.OrgID, userEmail}
	}

	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载站点列表失败")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	includeContent := r.URL.Query().Get("content") == "1"
	out := make([]*hostedSiteView, 0, len(ids))
	for _, id := range ids {
		if v, verr := s.loadHostedSiteView(ctx, r, id, c.UserID, includeContent); verr == nil {
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	cfg := s.hostedSitesCfg(ctx)
	if !cfg.Enabled && c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "sites.disabled", "站点托管功能暂未开启")
		return
	}
	var in struct {
		ChatID             string            `json:"chatId"`
		ArtifactIdentifier string            `json:"artifactIdentifier"`
		Title              string            `json:"title"`
		Description        string            `json:"description"`
		Slug               string            `json:"slug"`
		Runtime            string            `json:"runtime"`
		Content            string            `json:"content"`
		Visibility         string            `json:"visibility"`
		Published          *bool             `json:"published"`
		NodeID             string            `json:"nodeId"`
		CustomDomain       string            `json:"customDomain"`
		Shares             []hostedSiteShare `json:"shares"`
	}
	if !decode(w, r, &in) {
		return
	}
	title := strings.TrimSpace(in.Title)
	content := in.Content
	runtime := strings.ToLower(strings.TrimSpace(in.Runtime))
	if runtime == "" {
		runtime = "html"
	}
	if !siteRunAllowed[runtime] {
		runtime = "html"
	}

	// 支持直接从对话的 Artifact 提取最新源码
	if strings.TrimSpace(content) == "" && uuidRe.MatchString(in.ChatID) && strings.TrimSpace(in.ArtifactIdentifier) != "" {
		var msgText string
		err := s.DB.QueryRow(ctx, `
			SELECT m.content->>'text'
			FROM messages m JOIN chats ch ON ch.id = m.chat_id
			WHERE m.chat_id=$1::uuid AND ch.user_id=$2::uuid AND m.role='assistant' AND m.content->>'text' LIKE '%<artifact %'
			ORDER BY m.created_at DESC LIMIT 1`, in.ChatID, c.UserID).Scan(&msgText)
		if err == nil {
			for _, a := range parseArtifacts(msgText) {
				if a.ID == in.ArtifactIdentifier {
					content = a.Content
					if title == "" {
						title = a.Title
					}
					if a.Type == "svg" || a.Type == "markdown" || a.Type == "html" {
						runtime = a.Type
					}
					break
				}
			}
		}
	}
	if strings.TrimSpace(content) == "" {
		writeErr(w, http.StatusBadRequest, "sites.empty_content", "站点内容不能为空")
		return
	}
	if len(content) > cfg.MaxSizeKB*1024 {
		writeErr(w, http.StatusRequestEntityTooLarge, "sites.too_large", fmt.Sprintf("站点内容超出上限（最大 %d KB）", cfg.MaxSizeKB))
		return
	}
	if title == "" {
		title = "未命名站点"
	}
	vis := strings.TrimSpace(in.Visibility)
	if !siteVisAllowed[vis] {
		vis = cfg.AutoPublishDefault
	}
	if vis == "public" && !cfg.AllowPublic && c.PlatformRole != "admin" {
		vis = "link"
	}
	published := true
	if in.Published != nil {
		published = *in.Published
	}
	customDomain := strings.ToLower(strings.TrimSpace(in.CustomDomain))
	if customDomain != "" && !siteDomainRe.MatchString(customDomain) {
		writeErr(w, http.StatusBadRequest, "sites.invalid_domain", "自定义域名格式无效")
		return
	}

	// 检查是否是同一 artifact 重新发布（幂等升级版本）
	var existingID string
	if uuidRe.MatchString(in.ChatID) && strings.TrimSpace(in.ArtifactIdentifier) != "" && strings.TrimSpace(in.Slug) == "" {
		_ = s.DB.QueryRow(ctx, `SELECT id::text FROM hosted_sites WHERE owner_id=$1::uuid AND chat_id=$2::uuid AND artifact_identifier=$3 ORDER BY updated_at DESC LIMIT 1`,
			c.UserID, in.ChatID, strings.TrimSpace(in.ArtifactIdentifier)).Scan(&existingID)
	}
	if existingID != "" {
		nodeID, _, deployEP, secretEnc, _ := s.pickSiteNode(ctx, in.NodeID, cfg.DistributedStrategy)
		var nidArg any
		if nodeID != "" {
			nidArg = nodeID
		}
		_, err := s.DB.Exec(ctx, `
			UPDATE hosted_sites
			SET title=$2, description=$3, runtime=$4, content=$5, visibility=$6, published=$7,
			    node_id=COALESCE($8::uuid, node_id), version=version+1, updated_at=now()
			WHERE id=$1::uuid AND owner_id=$9::uuid`,
			existingID, title, strings.TrimSpace(in.Description), runtime, content, vis, published, nidArg, c.UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "更新站点失败")
			return
		}
		if in.Shares != nil {
			_ = s.replaceSiteShares(ctx, existingID, in.Shares)
		}
		view, err := s.loadHostedSiteView(ctx, r, existingID, c.UserID, false)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "读取站点失败")
			return
		}
		if deployEP != "" {
			_ = s.pushSiteToRemoteNode(ctx, deployEP, secretEnc, "upsert", map[string]any{
				"id": view.ID, "slug": view.Slug, "title": view.Title, "runtime": view.Runtime,
				"content": content, "visibility": view.Visibility, "published": view.Published, "version": view.Version,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"site": view, "updated": true})
		return
	}

	var curCount int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM hosted_sites WHERE owner_id=$1::uuid`, c.UserID).Scan(&curCount)
	if curCount >= cfg.MaxSitesPerUser && c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "sites.quota_exceeded", fmt.Sprintf("最多可托管 %d 个站点，请先删除旧站点", cfg.MaxSitesPerUser))
		return
	}

	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug != "" {
		if !cfg.AllowCustomSlug && c.PlatformRole != "admin" {
			slug = ""
		} else if !siteSlugRe.MatchString(slug) || siteReserved[slug] {
			writeErr(w, http.StatusBadRequest, "sites.invalid_slug", "站点路径只能包含 3-63 位小写字母、数字和连字符，且不能使用保留词")
			return
		}
	}
	if slug == "" {
		baseSlug := slugifySite(title)
		slug = baseSlug
		var taken bool
		if s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM hosted_sites WHERE slug=$1)`, slug).Scan(&taken) == nil && taken {
			slug = baseSlug + "-" + randomSiteSuffix()
		}
	}

	nodeID, _, deployEP, secretEnc, _ := s.pickSiteNode(ctx, in.NodeID, cfg.DistributedStrategy)
	var orgArg, chatArg, nodeArg any
	if uuidRe.MatchString(c.OrgID) {
		orgArg = c.OrgID
	}
	if uuidRe.MatchString(in.ChatID) {
		chatArg = in.ChatID
	}
	if uuidRe.MatchString(nodeID) {
		nodeArg = nodeID
	}

	var newID string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO hosted_sites (owner_id, org_id, chat_id, artifact_identifier, slug, title, description, runtime, content, visibility, published, node_id, custom_domain)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12::uuid, $13)
		RETURNING id::text`,
		c.UserID, orgArg, chatArg, strings.TrimSpace(in.ArtifactIdentifier), slug, title, strings.TrimSpace(in.Description),
		runtime, content, vis, published, nodeArg, customDomain,
	).Scan(&newID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "sites.slug_taken", "该站点路径已被占用，请更换一个名称")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "发布站点失败")
		return
	}
	if len(in.Shares) > 0 {
		_ = s.replaceSiteShares(ctx, newID, in.Shares)
	}
	view, err := s.loadHostedSiteView(ctx, r, newID, c.UserID, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取站点失败")
		return
	}
	if deployEP != "" {
		if perr := s.pushSiteToRemoteNode(ctx, deployEP, secretEnc, "upsert", map[string]any{
			"id": view.ID, "slug": view.Slug, "title": view.Title, "runtime": view.Runtime,
			"content": content, "visibility": view.Visibility, "published": view.Published, "version": view.Version,
		}); perr != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE site_nodes SET last_error=$2, status='degraded', last_checked_at=now() WHERE id=$1::uuid`, nodeID, perr.Error())
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"site": view})
}

func (s *Server) getHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	v, err := s.loadHostedSiteView(ctx, r, id, c.UserID, true)
	if err != nil {
		writeErr(w, http.StatusNotFound, "sites.not_found", "站点不存在")
		return
	}
	if !v.IsOwner && c.PlatformRole != "admin" {
		if !s.canViewHostedSite(ctx, v.ID, v.OwnerID, v.OrgID, v.Visibility, v.Published, c) {
			writeErr(w, http.StatusForbidden, "sites.forbidden", "无权访问该站点")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"site": v})
}

func (s *Server) updateHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	cfg := s.hostedSitesCfg(ctx)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	cur, err := s.loadHostedSiteView(ctx, r, id, c.UserID, true)
	if err != nil {
		writeErr(w, http.StatusNotFound, "sites.not_found", "站点不存在")
		return
	}
	if !cur.IsOwner && c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "sites.forbidden", "只能管理自己发布的站点")
		return
	}
	var in struct {
		Title        *string            `json:"title"`
		Description  *string            `json:"description"`
		Slug         *string            `json:"slug"`
		Runtime      *string            `json:"runtime"`
		Content      *string            `json:"content"`
		Visibility   *string            `json:"visibility"`
		Published    *bool              `json:"published"`
		NodeID       *string            `json:"nodeId"`
		CustomDomain *string            `json:"customDomain"`
		Shares       *[]hostedSiteShare `json:"shares"`
	}
	if !decode(w, r, &in) {
		return
	}
	title := cur.Title
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		title = strings.TrimSpace(*in.Title)
	}
	desc := cur.Description
	if in.Description != nil {
		desc = strings.TrimSpace(*in.Description)
	}
	slug := cur.Slug
	if in.Slug != nil {
		ns := strings.ToLower(strings.TrimSpace(*in.Slug))
		if ns != "" && ns != slug {
			if !cfg.AllowCustomSlug && c.PlatformRole != "admin" {
				writeErr(w, http.StatusForbidden, "sites.slug_disabled", "平台未开放自定义路径")
				return
			}
			if !siteSlugRe.MatchString(ns) || siteReserved[ns] {
				writeErr(w, http.StatusBadRequest, "sites.invalid_slug", "站点路径格式无效")
				return
			}
			slug = ns
		}
	}
	runtime := cur.Runtime
	if in.Runtime != nil && siteRunAllowed[strings.ToLower(strings.TrimSpace(*in.Runtime))] {
		runtime = strings.ToLower(strings.TrimSpace(*in.Runtime))
	}
	content := cur.Content
	bumpVersion := false
	if in.Content != nil {
		if len(*in.Content) > cfg.MaxSizeKB*1024 {
			writeErr(w, http.StatusRequestEntityTooLarge, "sites.too_large", fmt.Sprintf("站点内容超出上限（最大 %d KB）", cfg.MaxSizeKB))
			return
		}
		if *in.Content != content {
			content = *in.Content
			bumpVersion = true
		}
	}
	vis := cur.Visibility
	if in.Visibility != nil && siteVisAllowed[*in.Visibility] {
		vis = *in.Visibility
		if vis == "public" && !cfg.AllowPublic && c.PlatformRole != "admin" {
			vis = "link"
		}
	}
	published := cur.Published
	if in.Published != nil {
		published = *in.Published
	}
	customDomain := cur.CustomDomain
	if in.CustomDomain != nil {
		cd := strings.ToLower(strings.TrimSpace(*in.CustomDomain))
		if cd != "" && !siteDomainRe.MatchString(cd) {
			writeErr(w, http.StatusBadRequest, "sites.invalid_domain", "自定义域名格式无效")
			return
		}
		customDomain = cd
	}
	var nodeArg any
	nodeID := cur.NodeID
	if in.NodeID != nil {
		nodeID = strings.TrimSpace(*in.NodeID)
	}
	if uuidRe.MatchString(nodeID) {
		nodeArg = nodeID
	}
	inc := 0
	if bumpVersion {
		inc = 1
	}
	_, err = s.DB.Exec(ctx, `
		UPDATE hosted_sites
		SET title=$2, description=$3, slug=$4, runtime=$5, content=$6, visibility=$7, published=$8,
		    node_id=$9::uuid, custom_domain=$10, version=version+$11, updated_at=now()
		WHERE id=$1::uuid`,
		id, title, desc, slug, runtime, content, vis, published, nodeArg, customDomain, inc)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "sites.slug_taken", "该站点路径已被占用")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "更新站点失败")
		return
	}
	if in.Shares != nil {
		_ = s.replaceSiteShares(ctx, id, *in.Shares)
	}
	view, err := s.loadHostedSiteView(ctx, r, id, c.UserID, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取站点失败")
		return
	}
	if nodeID != "" {
		var dep string
		var sec []byte
		if s.DB.QueryRow(ctx, `SELECT deploy_endpoint, api_secret_enc FROM site_nodes WHERE id=$1::uuid AND enabled`, nodeID).Scan(&dep, &sec) == nil && dep != "" {
			_ = s.pushSiteToRemoteNode(ctx, dep, sec, "upsert", map[string]any{
				"id": view.ID, "slug": view.Slug, "title": view.Title, "runtime": view.Runtime,
				"content": content, "visibility": view.Visibility, "published": view.Published, "version": view.Version,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"site": view})
}

func (s *Server) deleteHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	var ownerID, slug, nodeID string
	if s.DB.QueryRow(ctx, `SELECT owner_id::text, slug, COALESCE(node_id::text,'') FROM hosted_sites WHERE id=$1::uuid`, id).Scan(&ownerID, &slug, &nodeID) != nil {
		writeErr(w, http.StatusNotFound, "sites.not_found", "站点不存在")
		return
	}
	if ownerID != c.UserID && c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "sites.forbidden", "无权删除该站点")
		return
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM hosted_sites WHERE id=$1::uuid`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "删除站点失败")
		return
	}
	if nodeID != "" {
		var dep string
		var sec []byte
		if s.DB.QueryRow(ctx, `SELECT deploy_endpoint, api_secret_enc FROM site_nodes WHERE id=$1::uuid`, nodeID).Scan(&dep, &sec) == nil && dep != "" {
			_ = s.pushSiteToRemoteNode(ctx, dep, sec, "delete", map[string]any{"id": id, "slug": slug})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) republishHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	cur, err := s.loadHostedSiteView(ctx, r, id, c.UserID, true)
	if err != nil {
		writeErr(w, http.StatusNotFound, "sites.not_found", "站点不存在")
		return
	}
	if !cur.IsOwner && c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "sites.forbidden", "无权操作该站点")
		return
	}
	content := cur.Content
	if cur.ChatID != "" && cur.ArtifactIdentifier != "" {
		var msgText string
		if s.DB.QueryRow(ctx, `SELECT m.content->>'text' FROM messages m WHERE m.chat_id=$1::uuid AND m.role='assistant' AND m.content->>'text' LIKE '%<artifact %' ORDER BY m.created_at DESC LIMIT 1`, cur.ChatID).Scan(&msgText) == nil {
			for _, a := range parseArtifacts(msgText) {
				if a.ID == cur.ArtifactIdentifier {
					content = a.Content
					break
				}
			}
		}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE hosted_sites SET content=$2, published=true, version=version+1, updated_at=now() WHERE id=$1::uuid`, id, content)
	view, _ := s.loadHostedSiteView(ctx, r, id, c.UserID, false)
	if view != nil && view.NodeID != "" {
		var dep string
		var sec []byte
		if s.DB.QueryRow(ctx, `SELECT deploy_endpoint, api_secret_enc FROM site_nodes WHERE id=$1::uuid AND enabled`, view.NodeID).Scan(&dep, &sec) == nil && dep != "" {
			_ = s.pushSiteToRemoteNode(ctx, dep, sec, "upsert", map[string]any{
				"id": view.ID, "slug": view.Slug, "title": view.Title, "runtime": view.Runtime,
				"content": content, "visibility": view.Visibility, "published": true, "version": view.Version,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"site": view})
}

// ---------- 站点渲染与访问控制 (/s/{slug} & /api/v1/sites/view/{slug}) ----------

func (s *Server) optionalClaims(r *http.Request) *auth.Claims {
	tok := ""
	if h := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(h, "Bearer ") {
		tok = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	} else if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
		tok = q
	} else if ck, err := r.Cookie("lx_token"); err == nil && ck.Value != "" {
		tok = ck.Value
	}
	if tok == "" || s.Signer == nil {
		return nil
	}
	c, err := s.Signer.Parse(tok)
	if err != nil {
		return nil
	}
	return c
}

func (s *Server) canViewHostedSite(ctx context.Context, siteID, ownerID, orgID, visibility string, published bool, c *auth.Claims) bool {
	if c != nil && (c.UserID == ownerID || c.PlatformRole == "admin") {
		return true
	}
	if !published {
		return false
	}
	switch visibility {
	case "public", "link":
		return true
	case "private":
		return false
	case "org":
		return c != nil && orgID != "" && c.OrgID == orgID
	case "users":
		if c == nil {
			return false
		}
		var email string
		_ = s.DB.QueryRow(ctx, `SELECT lower(email) FROM users WHERE id=$1::uuid`, c.UserID).Scan(&email)
		var ok bool
		_ = s.DB.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM hosted_site_shares
				WHERE site_id=$1::uuid AND (
					(target_type='user' AND target_value=$2)
					OR (target_type='email' AND target_value=$3)
					OR (target_type='org' AND target_value=$4)
				)
			)`, siteID, c.UserID, email, c.OrgID).Scan(&ok)
		return ok
	default:
		return false
	}
}

func renderHostedSiteDocument(title, runtime, content string) string {
	switch runtime {
	case "svg":
		return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
			html.EscapeString(title) + `</title><style>html,body{margin:0;min-height:100vh;display:grid;place-items:center;background:#faf9f6}</style></head><body>` + content + `</body></html>`
	case "markdown":
		return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
			html.EscapeString(title) + `</title><style>body{max-width:780px;margin:40px auto;padding:0 20px;font:16px/1.75 -apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC',sans-serif;color:#1f1e1c;background:#faf9f6}pre{background:#f0eee9;padding:16px;border-radius:10px;overflow:auto;white-space:pre-wrap}</style></head><body><h1>` +
			html.EscapeString(title) + `</h1><pre>` + html.EscapeString(content) + `</pre></body></html>`
	default:
		return content
	}
}

func (s *Server) serveHostedSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "slug")))
	if slug == "" {
		http.NotFound(w, r)
		return
	}
	var id, ownerID, orgID, title, runtime, content, visibility string
	var published bool
	err := s.DB.QueryRow(ctx, `
		SELECT id::text, owner_id::text, COALESCE(org_id::text,''), title, runtime, content, visibility, published
		FROM hosted_sites WHERE slug=$1`, slug).Scan(&id, &ownerID, &orgID, &title, &runtime, &content, &visibility, &published)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	c := s.optionalClaims(r)
	if !s.canViewHostedSite(ctx, id, ownerID, orgID, visibility, published, c) {
		if visibility == "org" || visibility == "users" || visibility == "private" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>需要访问权限</title><style>body{font-family:-apple-system,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;background:#faf9f6;color:#1f1e1c}.card{max-width:420px;padding:32px;border-radius:16px;background:#fff;border:1px solid #e5e2dc;text-align:center}a{display:inline-block;margin-top:16px;padding:8px 18px;border-radius:999px;background:#c96442;color:#fff;text-decoration:none}</style></head><body><div class="card"><h2>需要访问权限</h2><p>该托管站点未公开，仅限作者或已获分享的成员访问。</p><a href="/app/">前往 Lunaris 登录</a></div></body></html>`))
			return
		}
		http.NotFound(w, r)
		return
	}

	cfg := s.hostedSitesCfg(ctx)
	doc := renderHostedSiteDocument(title, runtime, content)
	// 严格 CSP 沙箱隔离（不授予 allow-same-origin），防止用户站点读取主站 Cookie / Token
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", cfg.SandboxCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if visibility != "public" {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(doc))
	}
	if r.URL.Query().Get("preview") != "1" {
		go func(siteID string) {
			bctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = s.DB.Exec(bctx, `UPDATE hosted_sites SET views=views+1, last_viewed_at=now() WHERE id=$1::uuid`, siteID)
		}(id)
	}
}

// ---------- 管理后台：站点托管设置、分布式节点与全站站点审核 (/api/v1/platform/sites/*) ----------

func (s *Server) adminGetSiteSettings(w http.ResponseWriter, r *http.Request) {
	cfg := s.hostedSitesCfg(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":         cfg,
		"effectiveBaseUrl": s.hostedSiteBaseURL(r, cfg, ""),
	})
}

func (s *Server) adminPutSiteSettings(w http.ResponseWriter, r *http.Request) {
	var in hostedSitesSettings
	if !decode(w, r, &in) {
		return
	}
	if in.MaxSitesPerUser <= 0 || in.MaxSitesPerUser > 5000 {
		in.MaxSitesPerUser = 30
	}
	if in.MaxSizeKB < 32 || in.MaxSizeKB > 20480 {
		in.MaxSizeKB = 2048
	}
	if in.DistributedStrategy != "default" && in.DistributedStrategy != "weighted" && in.DistributedStrategy != "round_robin" {
		in.DistributedStrategy = "weighted"
	}
	if !siteVisAllowed[in.AutoPublishDefault] {
		in.AutoPublishDefault = "link"
	}
	in.DefaultBaseURL = strings.TrimRight(strings.TrimSpace(in.DefaultBaseURL), "/")
	if in.DefaultBaseURL != "" {
		if u, err := url.Parse(strings.ReplaceAll(in.DefaultBaseURL, "{slug}", "sample")); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "默认托管基础地址需为有效的 http(s) URL（可含 {slug} 占位符）")
			return
		}
	}
	if err := s.saveSetting(r.Context(), keyHostedSites, in); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存站点托管设置失败")
		return
	}
	s.audit(r, "sites.settings_update", "setting", keyHostedSites, map[string]any{
		"enabled": in.Enabled, "strategy": in.DistributedStrategy, "defaultBaseUrl": in.DefaultBaseURL,
	})
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.hostedSitesCfg(r.Context())})
}

func (s *Server) adminListSiteNodes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `
		SELECT n.id::text, n.name, n.region, n.public_base_url, n.deploy_endpoint,
		       (n.api_secret_enc IS NOT NULL AND octet_length(n.api_secret_enc) > 0),
		       n.enabled, n.is_default, n.weight, n.status, n.last_checked_at, n.last_error,
		       (SELECT count(*) FROM hosted_sites hs WHERE hs.node_id = n.id),
		       n.created_at, n.updated_at
		FROM site_nodes n
		ORDER BY n.is_default DESC, n.weight DESC, n.created_at ASC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载分布式节点失败")
		return
	}
	defer rows.Close()
	out := []siteNodeRow{}
	for rows.Next() {
		var n siteNodeRow
		if rows.Scan(&n.ID, &n.Name, &n.Region, &n.PublicBaseURL, &n.DeployEndpoint, &n.HasSecret,
			&n.Enabled, &n.IsDefault, &n.Weight, &n.Status, &n.LastCheckedAt, &n.LastError, &n.SiteCount,
			&n.CreatedAt, &n.UpdatedAt) == nil {
			out = append(out, n)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) adminCreateSiteNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name           string `json:"name"`
		Region         string `json:"region"`
		PublicBaseURL  string `json:"publicBaseUrl"`
		DeployEndpoint string `json:"deployEndpoint"`
		APISecret      string `json:"apiSecret"`
		Enabled        *bool  `json:"enabled"`
		IsDefault      bool   `json:"isDefault"`
		Weight         int    `json:"weight"`
	}
	if !decode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	base := strings.TrimRight(strings.TrimSpace(in.PublicBaseURL), "/")
	if name == "" || base == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请填写节点名称与对外访问基础地址")
		return
	}
	if u, err := url.Parse(strings.ReplaceAll(base, "{slug}", "sample")); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "对外访问基础地址无效")
		return
	}
	ep := strings.TrimSpace(in.DeployEndpoint)
	if ep != "" {
		if u, err := url.Parse(ep); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "远端同步接口地址无效")
			return
		}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	weight := in.Weight
	if weight <= 0 || weight > 10000 {
		weight = 100
	}
	var secEnc []byte
	if strings.TrimSpace(in.APISecret) != "" && s.Vault != nil {
		secEnc = s.Vault.Seal(strings.TrimSpace(in.APISecret))
	}
	ctx := r.Context()
	if in.IsDefault {
		_, _ = s.DB.Exec(ctx, `UPDATE site_nodes SET is_default=false WHERE is_default`)
	}
	var id string
	if err := s.DB.QueryRow(ctx, `
		INSERT INTO site_nodes (name, region, public_base_url, deploy_endpoint, api_secret_enc, enabled, is_default, weight)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id::text`,
		name, strings.TrimSpace(in.Region), base, ep, secEnc, enabled, in.IsDefault, weight).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "新增站点节点失败")
		return
	}
	s.audit(r, "sites.node_create", "site_node", id, map[string]any{"name": name, "base": base})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) adminPatchSiteNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "节点 ID 无效")
		return
	}
	var in struct {
		Name           *string `json:"name"`
		Region         *string `json:"region"`
		PublicBaseURL  *string `json:"publicBaseUrl"`
		DeployEndpoint *string `json:"deployEndpoint"`
		APISecret      *string `json:"apiSecret"`
		Enabled        *bool   `json:"enabled"`
		IsDefault      *bool   `json:"isDefault"`
		Weight         *int    `json:"weight"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if in.IsDefault != nil && *in.IsDefault {
		_, _ = s.DB.Exec(ctx, `UPDATE site_nodes SET is_default=false WHERE is_default AND id<>$1::uuid`, id)
	}
	sets := []string{"updated_at=now()"}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, col+"=$"+strconv.Itoa(len(args)))
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		add("name", strings.TrimSpace(*in.Name))
	}
	if in.Region != nil {
		add("region", strings.TrimSpace(*in.Region))
	}
	if in.PublicBaseURL != nil && strings.TrimSpace(*in.PublicBaseURL) != "" {
		add("public_base_url", strings.TrimRight(strings.TrimSpace(*in.PublicBaseURL), "/"))
	}
	if in.DeployEndpoint != nil {
		add("deploy_endpoint", strings.TrimSpace(*in.DeployEndpoint))
	}
	if in.APISecret != nil && strings.TrimSpace(*in.APISecret) != "" && s.Vault != nil {
		add("api_secret_enc", s.Vault.Seal(strings.TrimSpace(*in.APISecret)))
	}
	if in.Enabled != nil {
		add("enabled", *in.Enabled)
	}
	if in.IsDefault != nil {
		add("is_default", *in.IsDefault)
	}
	if in.Weight != nil && *in.Weight >= 1 && *in.Weight <= 10000 {
		add("weight", *in.Weight)
	}
	args = append(args, id)
	if _, err := s.DB.Exec(ctx, `UPDATE site_nodes SET `+strings.Join(sets, ",")+` WHERE id=$`+strconv.Itoa(len(args))+`::uuid`, args...); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新节点失败")
		return
	}
	s.audit(r, "sites.node_update", "site_node", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminDeleteSiteNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "节点 ID 无效")
		return
	}
	if _, err := s.DB.Exec(r.Context(), `DELETE FROM site_nodes WHERE id=$1::uuid`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "删除节点失败")
		return
	}
	s.audit(r, "sites.node_delete", "site_node", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminTestSiteNode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "节点 ID 无效")
		return
	}
	var base, ep string
	var sec []byte
	if s.DB.QueryRow(ctx, `SELECT public_base_url, deploy_endpoint, api_secret_enc FROM site_nodes WHERE id=$1::uuid`, id).Scan(&base, &ep, &sec) != nil {
		writeErr(w, http.StatusNotFound, "not_found", "节点不存在")
		return
	}
	start := time.Now()
	var testErr error
	if ep != "" {
		testErr = s.pushSiteToRemoteNode(ctx, ep, sec, "ping", map[string]any{"ping": true})
	} else {
		probeURL := strings.ReplaceAll(base, "{slug}", "healthz")
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, probeURL, nil)
		if err != nil {
			testErr = err
		} else {
			resp, err := netguard.Client(8*time.Second, s.AllowPrivateNet).Do(req)
			if err != nil {
				testErr = err
			} else {
				resp.Body.Close()
				if resp.StatusCode >= 500 {
					testErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				}
			}
		}
	}
	latency := time.Since(start).Milliseconds()
	if testErr != nil {
		_, _ = s.DB.Exec(ctx, `UPDATE site_nodes SET status='offline', last_error=$2, last_checked_at=now() WHERE id=$1::uuid`, id, testErr.Error())
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latencyMs": latency, "error": testErr.Error()})
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE site_nodes SET status='healthy', last_error='', last_checked_at=now() WHERE id=$1::uuid`, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "latencyMs": latency})
}

func (s *Server) adminListHostedSites(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	rows, err := s.DB.Query(ctx, `
		SELECT hs.id::text
		FROM hosted_sites hs
		LEFT JOIN users u ON u.id = hs.owner_id
		WHERE ($1 = '' OR hs.title ILIKE '%' || $1 || '%' OR hs.slug ILIKE '%' || $1 || '%' OR COALESCE(u.email,'') ILIKE '%' || $1 || '%')
		ORDER BY hs.updated_at DESC LIMIT 200`, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载站点列表失败")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	out := make([]*hostedSiteView, 0, len(ids))
	for _, id := range ids {
		if v, verr := s.loadHostedSiteView(ctx, r, id, "", false); verr == nil {
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) adminPatchHostedSite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	var in struct {
		Published  *bool   `json:"published"`
		Visibility *string `json:"visibility"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Published != nil {
		_, _ = s.DB.Exec(r.Context(), `UPDATE hosted_sites SET published=$2, updated_at=now() WHERE id=$1::uuid`, id, *in.Published)
	}
	if in.Visibility != nil && siteVisAllowed[*in.Visibility] {
		_, _ = s.DB.Exec(r.Context(), `UPDATE hosted_sites SET visibility=$2, updated_at=now() WHERE id=$1::uuid`, id, *in.Visibility)
	}
	s.audit(r, "sites.admin_update", "hosted_site", id, map[string]any{"published": in.Published, "visibility": in.Visibility})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminDeleteHostedSite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "站点 ID 无效")
		return
	}
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM hosted_sites WHERE id=$1::uuid`, id)
	s.audit(r, "sites.admin_delete", "hosted_site", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
