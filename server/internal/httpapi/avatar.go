package httpapi

// 头像：上传后服务端解码、居中裁成正方形、缩到不超过 512×512、重新编码（PNG / JPEG，丢掉 EXIF 等元数据），
// 存进 user_avatars。读取走 GET /avatars/{publicId}，不需要登录——网页 <img src> 带不了 Authorization 头，
// 旧的 /files/{id} 地址在网页里直接显示必然 401（头像“有时不显示”的根因之一）。
// publicId 是 128 位随机数，与用户 ID / 邮箱无关、不可枚举；每次更换头像都重新生成，旧地址立即 404，
// 所以它同时是缓存版本号：地址不变内容就不变，可以长缓存。见 api/CHANGES.md 第 76 节。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif" // 注册解码器：动图只取第一帧
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	avatarSide      = 512      // 输出最大边长
	avatarMaxPixels = 40 << 20 // 解码前按头信息拒绝超大图（防解压炸弹）
	avatarMaxSide   = 12000
)

var (
	avatarIDRe        = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errAvatarNotImage = errors.New("not an image")
	errAvatarTooLarge = errors.New("image too large")
)

// processAvatar 解码并重编码头像。只接受 JPEG / PNG / WebP / GIF；不是正方形时居中裁切（“自动缩放”）。
func processAvatar(data []byte) ([]byte, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", errAvatarNotImage
	}
	switch format {
	case "jpeg", "png", "webp", "gif":
	default:
		return nil, "", errAvatarNotImage
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > avatarMaxSide || cfg.Height > avatarMaxSide || cfg.Width*cfg.Height > avatarMaxPixels {
		return nil, "", errAvatarTooLarge
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errAvatarNotImage
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2, 0, 0)
	crop.Max = crop.Min.Add(image.Pt(side, side))
	out := min(side, avatarSide)
	dst := image.NewNRGBA(image.Rect(0, 0, out, out))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, xdraw.Src, nil)
	var buf bytes.Buffer
	if dst.Opaque() {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	// 有透明：PNG。完全透明的像素统一成透明黑，压得更小
	for i := 3; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] == 0 {
			dst.Pix[i-3], dst.Pix[i-2], dst.Pix[i-1] = 0, 0, 0
		}
	}
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

func newAvatarID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func avatarPath(publicID string) string { return "/api/v1/avatars/" + publicID }

// avatarURLPtr：列表接口里按 public_id 生成地址（只读新存储，不做旧数据转换）
func avatarURLPtr(publicID *string) any {
	if publicID == nil {
		return nil
	}
	return avatarPath(*publicID)
}

// storeAvatar 写入重编码后的头像，返回新的 avatarUrl。sourceFileID 为 PATCH /me avatarFileId 转换时的来源文件。
func (s *Server) storeAvatar(ctx context.Context, userID string, raw []byte, sourceFileID *string) (string, error) {
	out, mime, err := processAvatar(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(out)
	pid := newAvatarID()
	if _, err := s.DB.Exec(ctx,
		`INSERT INTO user_avatars (user_id, public_id, mime, data, etag, source_file_id, updated_at) VALUES ($1,$2,$3,$4,$5,$6::uuid,now())
		 ON CONFLICT (user_id) DO UPDATE SET public_id=EXCLUDED.public_id, mime=EXCLUDED.mime, data=EXCLUDED.data, etag=EXCLUDED.etag,
		   source_file_id=EXCLUDED.source_file_id, updated_at=now()`,
		userID, pid, mime, out, hex.EncodeToString(sum[:8]), sourceFileID); err != nil {
		return "", err
	}
	return avatarPath(pid), nil
}

// avatarURLOf 返回用户当前的头像地址（没有则 nil）。
// 旧数据只有 users.avatar_file_id（第 11 节的 PATCH /me）时，首次读取顺便转换成新格式；转换失败当作没有头像。
func (s *Server) avatarURLOf(ctx context.Context, userID string) any {
	var pid, fid *string
	if s.DB.QueryRow(ctx, `SELECT (SELECT public_id FROM user_avatars WHERE user_id=u.id), u.avatar_file_id::text FROM users u WHERE u.id=$1`, userID).Scan(&pid, &fid) != nil {
		return nil
	}
	if pid != nil {
		return avatarPath(*pid)
	}
	if fid == nil {
		return nil
	}
	var data []byte
	if s.DB.QueryRow(ctx, `SELECT data FROM files WHERE id=$1::uuid AND owner_id=$2`, *fid, userID).Scan(&data) != nil {
		return nil
	}
	u, err := s.storeAvatar(ctx, userID, data, fid)
	if err != nil {
		return nil
	}
	return u
}

func avatarErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errAvatarTooLarge):
		writeErr(w, http.StatusBadRequest, "profile.invalid_avatar", "图片尺寸过大（单边不超过 12000 像素）")
	case errors.Is(err, errAvatarNotImage):
		writeErr(w, http.StatusBadRequest, "profile.invalid_avatar", "头像必须是 JPEG、PNG、WebP 或 GIF 图片")
	default:
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
	}
}

// uploadAvatar：POST /me/avatar（multipart，字段 file，≤ 5MB）。返回 {avatarUrl}。
func (s *Server) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarSize+1<<20)
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "profile.invalid_avatar", "请用 multipart 上传 file 字段，且不超过 5MB")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAvatarSize+1))
	if err != nil || len(data) > maxAvatarSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "profile.avatar_too_large", "头像不能超过 5MB")
		return
	}
	c := claimsOf(r)
	u, err := s.storeAvatar(r.Context(), c.UserID, data, nil)
	if err != nil {
		avatarErr(w, err)
		return
	}
	// 新头像以 user_avatars 为准；旧的文件指针清掉，免得以后被当作“待转换”再读一次
	_, _ = s.DB.Exec(r.Context(), `UPDATE users SET avatar_file_id=NULL WHERE id=$1`, c.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"avatarUrl": u})
}

// deleteAvatar：DELETE /me/avatar，清除头像（旧地址随即 404）。
func (s *Server) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM user_avatars WHERE user_id=$1`, c.UserID)
	_, _ = s.DB.Exec(r.Context(), `UPDATE users SET avatar_file_id=NULL WHERE id=$1`, c.UserID)
	w.WriteHeader(http.StatusNoContent)
}

// serveAvatar：GET /avatars/{publicId}，公开读取（不需要登录）。地址随内容变化，所以可以长缓存；同时给 ETag 支持条件请求。
func (s *Server) serveAvatar(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "publicId")
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	if !avatarIDRe.MatchString(pid) {
		writeErr(w, http.StatusNotFound, "avatar.not_found", "头像不存在")
		return
	}
	var mime, etag string
	var data []byte
	if s.DB.QueryRow(r.Context(), `SELECT mime, etag, data FROM user_avatars WHERE public_id=$1`, pid).Scan(&mime, &etag, &data) != nil {
		h.Set("Cache-Control", "no-store")
		writeErr(w, http.StatusNotFound, "avatar.not_found", "头像不存在")
		return
	}
	tag := `"` + etag + `"`
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, max-age=2592000, immutable")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", mime)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}
