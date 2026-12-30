package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 客服坐席头像系统 + 互联网二次元/多风格头像库代理 + 话术模板更新/恢复预设。

const (
	maxSupportAvatarBytes = 5 << 20 // 5 MB
	avatarProxyTTL        = 20 * time.Minute
)

var avatarProxyFallbackSecret = func() []byte {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return b[:]
}()

// avatarProxyKey 从共享集群密钥派生稳定 HMAC 密钥，确保多副本签名互通。
func (s *Server) avatarProxyKey() []byte {
	if secret := strings.TrimSpace(os.Getenv("LUNARIS_JWT_SECRET")); secret != "" {
		sum := sha256.Sum256([]byte("lunaris-avatar-proxy|" + secret))
		return sum[:]
	}
	if secret := strings.TrimSpace(os.Getenv("LUNARIS_SECRET_KEY")); secret != "" {
		sum := sha256.Sum256([]byte("lunaris-avatar-proxy|" + secret))
		return sum[:]
	}
	return avatarProxyFallbackSecret
}

func signAvatarProxyURL(rawURL string, now time.Time) string {
	return ((*Server)(nil)).signAvatarProxyURL(rawURL, now)
}

func verifyAvatarProxySig(rawURL string, exp int64, sig string, now time.Time) bool {
	return ((*Server)(nil)).verifyAvatarProxySig(rawURL, exp, sig, now)
}

var safeRasterImageMIME = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

type avatarGalleryStyle struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Group    string `json:"group"` // anime | illust | minimal | custom
	Provider string `json:"provider"`
}

var builtinAvatarGalleryStyles = []avatarGalleryStyle{
	{ID: "anime_neko", Label: "二次元 · 猫娘", Group: "anime", Provider: "nekos.best"},
	{ID: "anime_waifu", Label: "二次元 · 少女", Group: "anime", Provider: "nekos.best"},
	{ID: "anime_kitsune", Label: "二次元 · 狐娘", Group: "anime", Provider: "nekos.best"},
	{ID: "anime_husbando", Label: "二次元 · 少年", Group: "anime", Provider: "nekos.best"},
	{ID: "illust_lorelei", Label: "手绘插画", Group: "illust", Provider: "DiceBear Lorelei"},
	{ID: "illust_adventurer", Label: "元气卡通", Group: "illust", Provider: "DiceBear Adventurer"},
	{ID: "minimal_notionists", Label: "极简线稿", Group: "minimal", Provider: "DiceBear Notionists"},
	{ID: "minimal_micah", Label: "现代潮玩", Group: "minimal", Provider: "DiceBear Micah"},
}

type avatarGalleryItem struct {
	URL        string `json:"url"`
	PreviewURL string `json:"previewUrl"`
	Artist     string `json:"artist,omitempty"`
	SourceURL  string `json:"sourceUrl,omitempty"`
	Label      string `json:"label,omitempty"`
}

func (s *Server) signAvatarProxyURL(rawURL string, now time.Time) string {
	exp := now.Add(avatarProxyTTL).Unix()
	mac := hmac.New(sha256.New, s.avatarProxyKey())
	fmt.Fprintf(mac, "%d|%s", exp, rawURL)
	sig := hex.EncodeToString(mac.Sum(nil))[:32]
	q := url.Values{}
	q.Set("u", rawURL)
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", sig)
	return "/api/v1/support/avatar-proxy?" + q.Encode()
}

func (s *Server) verifyAvatarProxySig(rawURL string, exp int64, sig string, now time.Time) bool {
	if rawURL == "" || exp <= now.Unix() || len(sig) != 32 {
		return false
	}
	mac := hmac.New(sha256.New, s.avatarProxyKey())
	fmt.Fprintf(mac, "%d|%s", exp, rawURL)
	want := hex.EncodeToString(mac.Sum(nil))[:32]
	return hmac.Equal([]byte(want), []byte(sig))
}

func validateExternalAvatarURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("仅支持有效的 HTTP/HTTPS 图片链接")
	}
	if u.User != nil {
		return nil, errors.New("链接不能包含账号凭据")
	}
	return u, nil
}

func (s *Server) fetchExternalBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	u, err := validateExternalAvatarURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	client := netguard.Client(12*time.Second, s.AllowPrivateNet)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Lunaris-SupportAvatar/1.0")
	req.Header.Set("Accept", "image/*, application/json;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("无法拉取远程资源：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("远程服务返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", errors.New("图片体积超过 5MB 上限")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func supportAvatarPath(id string) string { return "/api/v1/support/avatars/" + id }

// storeSupportAvatar 解码、裁方、去 EXIF 并存入 support_avatar_assets，返回公开读取路径。
func (s *Server) storeSupportAvatar(ctx context.Context, raw []byte) (string, error) {
	out, mime, err := processAvatar(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(out)
	id := newAvatarID()
	etag := hex.EncodeToString(sum[:8])
	if _, err := s.DB.Exec(ctx,
		`INSERT INTO support_avatar_assets (id, mime, data, etag) VALUES ($1,$2,$3,$4)`,
		id, mime, out, etag); err != nil {
		return "", err
	}
	return supportAvatarPath(id), nil
}

// serveSupportAvatar：GET/HEAD /api/v1/support/avatars/{id}（公开只读，不可枚举随机 ID，长缓存）。
func (s *Server) serveSupportAvatar(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !avatarIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var mime, etag string
	var data []byte
	if err := s.DB.QueryRow(r.Context(), `SELECT mime, etag, data FROM support_avatar_assets WHERE id=$1`, id).Scan(&mime, &etag, &data); err != nil {
		http.NotFound(w, r)
		return
	}
	if etag != "" {
		tag := `"` + etag + `"`
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

// serveSupportAvatarProxy：GET /api/v1/support/avatar-proxy?u=...&exp=...&sig=...
// 仅对本服务短时 HMAC 签发的画廊预览图做服务端中转，避免前端跨域/网络不可达，严格校验 SSRF。
func (s *Server) serveSupportAvatarProxy(w http.ResponseWriter, r *http.Request) {
	rawURL := r.URL.Query().Get("u")
	exp, _ := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	sig := r.URL.Query().Get("sig")
	if !s.verifyAvatarProxySig(rawURL, exp, sig, time.Now()) {
		http.Error(w, "invalid signature", http.StatusForbidden)
		return
	}
	data, _, err := s.fetchExternalBytes(r.Context(), rawURL, maxSupportAvatarBytes)
	if err != nil {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	// 仅信任字节嗅探出的光栅位图格式，彻底阻断 image/svg+xml 同源 XSS
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	if !safeRasterImageMIME[detected] {
		http.Error(w, "unsupported image type", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", detected)
	w.Header().Set("Cache-Control", "private, max-age=600")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// parseCustomGalleryPayload 解析管理员自定义的互联网头像库接口响应（支持多种常见 JSON 结构或直接图片地址）。
func parseCustomGalleryPayload(raw []byte, ct, sourceURL string) []avatarGalleryItem {
	if strings.HasPrefix(strings.ToLower(ct), "image/") {
		return []avatarGalleryItem{{URL: sourceURL, Label: "自定义接口图片"}}
	}
	var obj any
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	out := []avatarGalleryItem{}
	seen := map[string]bool{}
	add := func(u, artist, src string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		if _, err := validateExternalAvatarURL(u); err != nil {
			return
		}
		seen[u] = true
		out = append(out, avatarGalleryItem{URL: u, Artist: strings.TrimSpace(artist), SourceURL: strings.TrimSpace(src)})
	}
	var walk func(v any)
	walk = func(v any) {
		if len(out) >= 16 {
			return
		}
		switch x := v.(type) {
		case string:
			if strings.HasPrefix(x, "http://") || strings.HasPrefix(x, "https://") {
				add(x, "", "")
			}
		case []any:
			for _, it := range x {
				walk(it)
			}
		case map[string]any:
			for _, k := range []string{"url", "imgurl", "pic", "image", "avatar", "src"} {
				if sv, ok := x[k].(string); ok {
					artist, _ := x["artist_name"].(string)
					if artist == "" {
						artist, _ = x["artist"].(string)
					}
					src, _ := x["source_url"].(string)
					add(sv, artist, src)
				}
			}
			for _, k := range []string{"results", "data", "items", "images", "list"} {
				if sub, ok := x[k]; ok {
					walk(sub)
				}
			}
		}
	}
	walk(obj)
	return out
}

// supportAvatarGalleryHandler：GET /support-desk/avatar-gallery & /platform/support/avatar-gallery
func (s *Server) supportAvatarGalleryHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.supportCfg(ctx)
	style := strings.TrimSpace(r.URL.Query().Get("style"))
	if style == "" {
		style = "anime_neko"
	}
	seedBase := strings.TrimSpace(r.URL.Query().Get("seed"))
	if seedBase == "" {
		seedBase = randToken(6)
	}
	styles := make([]avatarGalleryStyle, 0, len(builtinAvatarGalleryStyles)+1)
	styles = append(styles, builtinAvatarGalleryStyles...)
	if strings.TrimSpace(cfg.CustomAvatarGalleryURL) != "" {
		styles = append(styles, avatarGalleryStyle{ID: "custom", Label: "自定义头像库", Group: "custom", Provider: "Custom API"})
	}

	now := time.Now()
	items := []avatarGalleryItem{}
	var fetchErr string

	switch style {
	case "anime_neko", "anime_waifu", "anime_kitsune", "anime_husbando":
		cat := strings.TrimPrefix(style, "anime_")
		endpoint := fmt.Sprintf("https://nekos.best/api/v2/%s?amount=12", cat)
		raw, _, err := s.fetchExternalBytes(ctx, endpoint, 2<<20)
		if err != nil {
			fetchErr = "二次元头像库暂时不可达：" + err.Error()
		} else {
			var parsed struct {
				Results []struct {
					URL        string `json:"url"`
					ArtistName string `json:"artist_name"`
					SourceURL  string `json:"source_url"`
				} `json:"results"`
			}
			if json.Unmarshal(raw, &parsed) == nil {
				for _, it := range parsed.Results {
					if _, err := validateExternalAvatarURL(it.URL); err != nil {
						continue
					}
					items = append(items, avatarGalleryItem{
						URL:        it.URL,
						PreviewURL: s.signAvatarProxyURL(it.URL, now),
						Artist:     it.ArtistName,
						SourceURL:  it.SourceURL,
					})
				}
			}
		}
	case "illust_lorelei", "illust_adventurer", "minimal_notionists", "minimal_micah":
		diceMap := map[string]string{
			"illust_lorelei":     "lorelei",
			"illust_adventurer":  "adventurer",
			"minimal_notionists": "notionists",
			"minimal_micah":      "micah",
		}
		bgs := []string{"f6ebe1", "e8efe7", "eae8f5", "f5ece6", "e7eff4", "f3efe4"}
		dStyle := diceMap[style]
		for i := 0; i < 12; i++ {
			sd := fmt.Sprintf("%s-%d", seedBase, i+1)
			bg := bgs[i%len(bgs)]
			u := fmt.Sprintf("https://api.dicebear.com/9.x/%s/png?seed=%s&size=256&backgroundColor=%s", dStyle, url.QueryEscape(sd), bg)
			items = append(items, avatarGalleryItem{
				URL:        u,
				PreviewURL: s.signAvatarProxyURL(u, now),
				Label:      fmt.Sprintf("%s #%d", dStyle, i+1),
			})
		}
	case "custom":
		customURL := strings.TrimSpace(cfg.CustomAvatarGalleryURL)
		if customURL == "" {
			fetchErr = "管理员尚未配置自定义头像库接口"
		} else {
			raw, ct, err := s.fetchExternalBytes(ctx, customURL, maxSupportAvatarBytes)
			if err != nil {
				fetchErr = "自定义头像库请求失败：" + err.Error()
			} else {
				parsed := parseCustomGalleryPayload(raw, ct, customURL)
				for _, it := range parsed {
					it.PreviewURL = s.signAvatarProxyURL(it.URL, now)
					items = append(items, it)
				}
				if len(items) == 0 {
					fetchErr = "未能从自定义接口解析到有效图片地址"
				}
			}
		}
	default:
		writeErr(w, http.StatusBadRequest, "support.invalid_style", "不支持的头像库分类")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"style":  style,
		"styles": styles,
		"items":  items,
		"error":  fetchErr,
	})
}

// applyAgentAvatar 根据是否需要管理员审批来应用或暂存客服头像。
func (s *Server) applyAgentAvatar(ctx context.Context, agent *supportAgentInfo, newURL string, forceDirect bool) (pending bool, err error) {
	requireApproval := !forceDirect && s.supportCfg(ctx).AvatarRequireApproval
	if requireApproval {
		_, err = s.DB.Exec(ctx,
			`UPDATE support_agents SET pending_avatar_url=$2, pending_avatar_at=now(), updated_at=now() WHERE id=$1::uuid`,
			agent.ID, newURL)
		return true, err
	}
	_, err = s.DB.Exec(ctx,
		`UPDATE support_agents SET avatar_url=$2, pending_avatar_url='', pending_avatar_at=NULL, updated_at=now() WHERE id=$1::uuid`,
		agent.ID, newURL)
	return false, err
}

// supportDeskUploadAvatar：POST /support-desk/me/avatar（multipart file）。
func (s *Server) supportDeskUploadAvatar(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSupportAvatarBytes+1<<20)
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "support.invalid_avatar", "请上传图片文件（字段 file）")
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSupportAvatarBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "support.invalid_avatar", "读取文件失败")
		return
	}
	if len(raw) > maxSupportAvatarBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "support.avatar_too_large", "头像图片不能超过 5MB")
		return
	}
	u, err := s.storeSupportAvatar(r.Context(), raw)
	if err != nil {
		avatarErr(w, err)
		return
	}
	a := agentOf(r)
	pending, err := s.applyAgentAvatar(r.Context(), a, u, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存头像失败")
		return
	}
	s.logSupportAudit(r.Context(), a, "", "", "agent.avatar_change", "坐席上传头像", map[string]any{"pending": pending, "url": u})
	writeJSON(w, http.StatusOK, map[string]any{
		"pending":          pending,
		"avatarUrl":        chooseStr(pending, a.AvatarURL, u),
		"pendingAvatarUrl": chooseStr(pending, u, ""),
	})
}

// supportDeskSetAvatarFromURL：POST /support-desk/me/avatar/from-url（从二次元/网络头像库选取或输入图片链接，服务端安全拉取并转存本地）。
func (s *Server) supportDeskSetAvatarFromURL(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	raw, _, err := s.fetchExternalBytes(r.Context(), in.URL, maxSupportAvatarBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "support.avatar_fetch_failed", err.Error())
		return
	}
	u, err := s.storeSupportAvatar(r.Context(), raw)
	if err != nil {
		avatarErr(w, err)
		return
	}
	a := agentOf(r)
	pending, err := s.applyAgentAvatar(r.Context(), a, u, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存头像失败")
		return
	}
	s.logSupportAudit(r.Context(), a, "", "", "agent.avatar_change", "坐席从头像库选取头像", map[string]any{"pending": pending, "url": u})
	writeJSON(w, http.StatusOK, map[string]any{
		"pending":          pending,
		"avatarUrl":        chooseStr(pending, a.AvatarURL, u),
		"pendingAvatarUrl": chooseStr(pending, u, ""),
	})
}

// supportDeskDeleteAvatar：DELETE /support-desk/me/avatar（清除当前或待审批头像）。
func (s *Server) supportDeskDeleteAvatar(w http.ResponseWriter, r *http.Request) {
	a := agentOf(r)
	onlyPending := r.URL.Query().Get("pendingOnly") == "1"
	if onlyPending {
		_, _ = s.DB.Exec(r.Context(), `UPDATE support_agents SET pending_avatar_url='', pending_avatar_at=NULL, updated_at=now() WHERE id=$1::uuid`, a.ID)
	} else {
		_, _ = s.DB.Exec(r.Context(), `UPDATE support_agents SET avatar_url='', pending_avatar_url='', pending_avatar_at=NULL, updated_at=now() WHERE id=$1::uuid`, a.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 管理员端：坐席头像审批与直接设置 ----------

func (s *Server) adminApproveSupportAgentAvatar(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	var nextURL string
	err := s.DB.QueryRow(r.Context(), `
		UPDATE support_agents
		SET avatar_url = pending_avatar_url, pending_avatar_url = '', pending_avatar_at = NULL, updated_at = now()
		WHERE id = $1::uuid AND pending_avatar_url <> ''
		RETURNING avatar_url`, id).Scan(&nextURL)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.no_pending_avatar", "该坐席当前没有待审批的头像")
		return
	}
	s.audit(r, "support.avatar_approve", "support_agent", id, map[string]any{"avatarUrl": nextURL})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "avatarUrl": nextURL})
}

func (s *Server) adminRejectSupportAgentAvatar(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `
		UPDATE support_agents
		SET pending_avatar_url = '', pending_avatar_at = NULL, updated_at = now()
		WHERE id = $1::uuid AND pending_avatar_url <> ''`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.no_pending_avatar", "该坐席当前没有待审批的头像")
		return
	}
	s.audit(r, "support.avatar_reject", "support_agent", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminSetSupportAgentAvatarFromURL(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	raw, _, err := s.fetchExternalBytes(r.Context(), in.URL, maxSupportAvatarBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "support.avatar_fetch_failed", err.Error())
		return
	}
	u, err := s.storeSupportAvatar(r.Context(), raw)
	if err != nil {
		avatarErr(w, err)
		return
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE support_agents SET avatar_url=$2, pending_avatar_url='', pending_avatar_at=NULL, updated_at=now() WHERE id=$1::uuid`,
		id, u)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.agent_not_found", "客服账号不存在")
		return
	}
	s.audit(r, "support.avatar_set", "support_agent", id, map[string]any{"avatarUrl": u})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "avatarUrl": u})
}

func (s *Server) adminUploadSupportAgentAvatar(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSupportAvatarBytes+1<<20)
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "support.invalid_avatar", "请上传图片文件（字段 file）")
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSupportAvatarBytes+1))
	if err != nil || len(raw) > maxSupportAvatarBytes {
		writeErr(w, http.StatusBadRequest, "support.avatar_too_large", "头像图片不能超过 5MB")
		return
	}
	u, err := s.storeSupportAvatar(r.Context(), raw)
	if err != nil {
		avatarErr(w, err)
		return
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE support_agents SET avatar_url=$2, pending_avatar_url='', pending_avatar_at=NULL, updated_at=now() WHERE id=$1::uuid`,
		id, u)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.agent_not_found", "客服账号不存在")
		return
	}
	s.audit(r, "support.avatar_set", "support_agent", id, map[string]any{"avatarUrl": u})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "avatarUrl": u})
}

func chooseStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

// ---------- 话术模板更新 & 补全预设 ----------

func (s *Server) updateSupportQuickReply(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "话术模板 ID 无效")
		return
	}
	var in struct {
		Title    string `json:"title"`
		Shortcut string `json:"shortcut"`
		Category string `json:"category"`
		Content  string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Content) == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "标题和话术内容不能为空")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `
		UPDATE support_quick_replies
		SET title=$2, shortcut=$3, category=$4, content=$5, updated_at=now()
		WHERE id=$1::uuid`,
		id, trunc(strings.TrimSpace(in.Title), 60), trunc(strings.TrimSpace(in.Shortcut), 24),
		validSupportCategory(in.Category), strings.TrimSpace(in.Content))
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.template_not_found", "话术模板不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type supportTemplatePreset struct {
	Title, Shortcut, Category, Content string
	Sort                               int
}

var builtinSupportTemplates = []supportTemplatePreset{
	{"欢迎人工接入", "/hi", "general", "你好 {{用户昵称}}，我是 {{品牌名}} 人工客服「{{客服昵称}}」，已接手你的工单 #{{工单号}}。刚才 AI 助手记录的问题我已了解，正在为你进一步核查，请稍等片刻。", 10},
	{"核查未到账订单", "/order", "billing", "{{用户昵称}} 你好，关于订单 {{订单号}} 支付后未到账的情况，我这边正在向支付网关同步状态。若网关确认已扣款，系统会自动补发对应权益；预计 {{预计时间}} 内会有结果，完成后第一时间通知你。", 20},
	{"订单补发完成通知", "/orderok", "billing", "{{用户昵称}} 你好，你的订单 {{最近订单号}} 已核对并补发完成！现在可以刷新个人中心查看最新状态（当前套餐：{{当前套餐}}，到期时间：{{到期时间}}）。如有其他问题随时告诉我。", 30},
	{"限额窗口与额外用量说明", "/limit", "billing", "{{用户昵称}} 你好，{{品牌名}} 套餐包含 5 小时与 7 天滚动使用窗口，达到上限后随时间自动释放。如需继续无缝使用，可在「设置 → 套餐与用量」中开启「额外用量」（你当前额外用量余额为 {{额外用量余额}}），超额部分将按量自动扣减。", 40},
	{"已重置限额窗口", "/resetok", "billing", "{{用户昵称}} 你好，已为你临时重置 5 小时 / 7 天限额窗口（工单 #{{工单号}}）。请刷新页面后重新发起对话即可恢复使用；若仍有异常欢迎随时告知。", 50},
	{"签发补偿兑换码通知", "/comp", "billing", "{{用户昵称}} 你好，非常抱歉给你带来不便！针对 {{补偿说明}}，已为你签发专属补偿兑换码：{{兑换码}}。请在「设置 → 套餐与用量 → 兑换码」中直接输入兑换生效。", 60},
	{"额外用量补发通知", "/creditok", "billing", "{{用户昵称}} 你好，已为你的账号（{{用户邮箱}}）补发 {{补发金额}} 额外用量余额，目前可用余额为 {{额外用量余额}}。感谢你的理解与支持！", 70},
	{"模型报错排查引导", "/model", "model", "{{用户昵称}} 你好，为了更快定位模型报错原因，麻烦补充一下：1）使用的模型名称；2）完整报错提示或截图；3）大致发生时间（{{补充说明}}）。收到后我会立刻核查对应上游渠道日志。", 80},
	{"临时密码重置通知", "/pwd", "account", "{{用户昵称}} 你好，已为你的账号 {{用户邮箱}} 生成一次性临时密码：{{临时密码}}。为保障账号安全，使用临时密码登录后系统会引导你立即设置新密码。", 90},
	{"桌面端与本地 Agent 排查", "/desktop", "desktop", "{{用户昵称}} 你好，桌面端与本地 Agent 异常可按三步排查：1）确认右上角「本地 Agent」在线；2）访问新目录时请在权限设置中授权或在确认卡中点击允许；3）如仍报错，请告知操作系统与客户端版本（{{版本号}}）。", 100},
	{"稍候核实反馈", "/wait", "general", "{{用户昵称}} 你好，你的问题涉及 {{核查事项}}，我需要联系技术或财务同学进一步确认，预计在 {{预计时间}} 内回复你。期间你可以放心离开页面，有进展后这里会自动提醒。", 110},
	{"结单道别与邀请评价", "/bye", "general", "{{用户昵称}} 你好，很高兴为你解决问题！本次工单 #{{工单号}} 我先标记为已解决。后续使用 {{品牌名}} 遇到任何疑问，随时点击右下角联系我们，也欢迎对本次服务进行评价，祝使用愉快！", 120},
}

func (s *Server) restoreSupportPresetTemplates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	added := 0
	for _, p := range builtinSupportTemplates {
		tag, err := s.DB.Exec(ctx, `
			INSERT INTO support_quick_replies (title, shortcut, category, content, created_by, is_preset, sort)
			SELECT $1,$2,$3,$4,'system',true,$5
			WHERE NOT EXISTS (SELECT 1 FROM support_quick_replies WHERE shortcut=$2)`,
			p.Title, p.Shortcut, p.Category, p.Content, p.Sort)
		if err == nil && tag.RowsAffected() > 0 {
			added++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "added": added})
}
