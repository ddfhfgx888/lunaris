package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

// 白标品牌定制：允许平台管理员上传网站图标（Favicon）、浅色 / 深色 Logo，自定义产品名、副标题、主色、版权、备案号及开源白标开关。

const brandAssetMaxBytes = 2 << 20 // 2 MB

var (
	allowedBrandAssetKinds = map[string]bool{
		"logo":             true,
		"logo_dark":        true,
		"favicon":          true,
		"apple_touch_icon": true,
		"og_image":         true,
	}
	svgDangerRe = regexp.MustCompile(`(?is)<\s*script|on[a-z]+\s*=|javascript:|<\s*foreignObject|<\s*iframe`)
)

// brandConfig 返回完整规范化的白标品牌配置（供 /bootstrap 与 /branding 共用）。
func (s *Server) brandConfig(ctx context.Context) map[string]any {
	out := map[string]any{
		"name":              "Lunaris",
		"shortName":         "",
		"tagline":           "",
		"titleTemplate":     "",
		"accent":            "",
		"logoUrl":           "",
		"logoDarkUrl":       "",
		"faviconUrl":        "",
		"appleTouchIconUrl": "",
		"siteUrl":           "",
		"announcement":      "",
		"copyright":         "",
		"icp":               "",
		"supportUrl":        "",
		"docsUrl":           "",
		"communityUrl":      "",
		"hidePoweredBy":     false,
	}
	var raw json.RawMessage
	if s.DB != nil && s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='brand'`).Scan(&raw) == nil {
		var saved map[string]any
		if json.Unmarshal(raw, &saved) == nil {
			for k, v := range saved {
				out[k] = v
			}
		}
	}
	if n, _ := out["name"].(string); strings.TrimSpace(n) == "" {
		out["name"] = "Lunaris"
	}
	return out
}

// publicBrand：GET /api/v1/branding —— 公开白标品牌信息（供官网与外部页面直接拉取）。
func (s *Server) publicBrand(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, s.brandConfig(r.Context()))
}

// detectBrandAssetMIME 校验图片 / 图标魔数与安全边界。
func detectBrandAssetMIME(data []byte, filename string) (string, string) {
	if len(data) == 0 {
		return "", "文件内容为空"
	}
	if len(data) > brandAssetMaxBytes {
		return "", "图片不能超过 2 MB"
	}
	// PNG
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png", ""
	}
	// JPEG
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg", ""
	}
	// WebP
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp", ""
	}
	// ICO
	if len(data) >= 4 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 {
		return "image/x-icon", ""
	}
	// SVG（需基本 XSS 过滤，并在响应头启用 sandbox CSP）
	trim := bytes.TrimSpace(data)
	lower := strings.ToLower(string(trim[:min(len(trim), 512)]))
	if strings.HasPrefix(lower, "<svg") || (strings.HasPrefix(lower, "<?xml") && strings.Contains(lower, "<svg")) || strings.HasSuffix(strings.ToLower(filename), ".svg") {
		if !strings.Contains(strings.ToLower(string(trim)), "<svg") {
			return "", "无效的 SVG 文件"
		}
		if svgDangerRe.Match(trim) {
			return "", "SVG 包含不安全脚本或事件属性，已拒绝"
		}
		return "image/svg+xml", ""
	}
	return "", "仅支持 PNG、SVG、ICO、WebP 或 JPEG 格式图片"
}

// uploadBrandAsset：POST /platform/brand/assets（multipart form: file, kind）。
func (s *Server) uploadBrandAsset(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, brandAssetMaxBytes+(256<<10))
	if err := r.ParseMultipartForm(brandAssetMaxBytes + (128 << 10)); err != nil {
		writeErr(w, http.StatusBadRequest, "brand.upload_invalid", "上传表单解析失败或文件超过 2 MB")
		return
	}
	kind := strings.TrimSpace(r.FormValue("kind"))
	if !allowedBrandAssetKinds[kind] {
		writeErr(w, http.StatusBadRequest, "brand.kind_invalid", "kind 必须是 logo、logo_dark、favicon、apple_touch_icon 或 og_image")
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "brand.file_missing", "请选择要上传的图片文件")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, brandAssetMaxBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "brand.read_failed", "读取文件失败")
		return
	}
	mime, msg := detectBrandAssetMIME(data, hdr.Filename)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "brand.format_invalid", msg)
		return
	}
	var id string
	err = s.DB.QueryRow(r.Context(),
		`INSERT INTO brand_assets (kind, mime, filename, data) VALUES ($1,$2,$3,$4) RETURNING id::text`,
		kind, mime, hdr.Filename, data).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存品牌资源失败")
		return
	}
	url := "/api/v1/brand/assets/" + id
	s.audit(r, "brand.asset_upload", "brand_asset", id, map[string]any{"kind": kind, "mime": mime, "size": len(data)})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": id, "kind": kind, "mime": mime, "size": len(data), "url": url,
	})
}

// serveBrandAsset：GET /api/v1/brand/assets/{id}（公开读取，长缓存）。
func (s *Server) serveBrandAsset(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !uuidRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var mime string
	var data []byte
	if err := s.DB.QueryRow(r.Context(), `SELECT mime, data FROM brand_assets WHERE id=$1::uuid`, id).Scan(&mime, &data); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if mime == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
