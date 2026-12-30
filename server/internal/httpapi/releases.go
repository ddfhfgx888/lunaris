package httpapi

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 客户端更新：管理员登记 / 上传各端的新版本，客户端用公开接口查询最新版本并下载。
// Windows 兼容 electron-updater 的 generic provider（latest.yml），Android 用 JSON。

const maxReleaseFile = 800 << 20

var (
	versionRe  = regexp.MustCompile(`^\d+(\.\d+){0,3}(-[0-9A-Za-z.-]+)?$`)
	fileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ +()-]{0,120}$`)
)

func releaseDir() string {
	if d := os.Getenv("LUNARIS_RELEASE_DIR"); d != "" {
		return d
	}
	return filepath.Join("data", "releases")
}

// cmpVersion 比较两个版本号：数字段按数值比，带预发布后缀的小于同号正式版。返回 -1 / 0 / 1。
func cmpVersion(a, b string) int {
	split := func(v string) ([]int, string) {
		core, pre, _ := strings.Cut(strings.TrimPrefix(v, "v"), "-")
		var n []int
		for _, p := range strings.Split(core, ".") {
			x, _ := strconv.Atoi(p)
			n = append(n, x)
		}
		return n, pre
	}
	an, ap := split(a)
	bn, bp := split(b)
	for i := 0; i < len(an) || i < len(bn); i++ {
		var x, y int
		if i < len(an) {
			x = an[i]
		}
		if i < len(bn) {
			y = bn[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	case ap < bp:
		return -1
	}
	return 1
}

type releaseRow struct {
	ID, Platform, Channel, Version, Notes, MinSupported, DownloadURL, FileName, SHA256, SHA512 string
	Force, Published                                                                           bool
	Size                                                                                       int64
	PublishedAt                                                                                *time.Time
	CreatedAt                                                                                  time.Time
}

const releaseCols = `id, platform, channel, version, notes, force_update, min_supported, download_url, file_name, size, sha256, sha512, published, published_at, created_at`

type scanner interface{ Scan(dest ...any) error }

func scanRelease(r scanner) (*releaseRow, error) {
	var x releaseRow
	err := r.Scan(&x.ID, &x.Platform, &x.Channel, &x.Version, &x.Notes, &x.Force, &x.MinSupported, &x.DownloadURL, &x.FileName, &x.Size, &x.SHA256, &x.SHA512, &x.Published, &x.PublishedAt, &x.CreatedAt)
	return &x, err
}

func releaseJSON(x *releaseRow) map[string]any {
	return map[string]any{
		"id": x.ID, "platform": x.Platform, "channel": x.Channel, "version": x.Version, "notes": x.Notes,
		"force": x.Force, "minSupported": x.MinSupported, "downloadUrl": x.DownloadURL, "fileName": x.FileName,
		"size": x.Size, "sha256": x.SHA256, "sha512": x.SHA512, "published": x.Published, "publishedAt": x.PublishedAt, "createdAt": x.CreatedAt,
		"hasFile": x.FileName != "",
	}
}

// ---------- 管理端 ----------

type releaseIn struct {
	Platform     *string `json:"platform"`
	Channel      *string `json:"channel"`
	Version      *string `json:"version"`
	Notes        *string `json:"notes"`
	Force        *bool   `json:"force"`
	MinSupported *string `json:"minSupported"`
	DownloadURL  *string `json:"downloadUrl"`
	SHA256       *string `json:"sha256"`
	SHA512       *string `json:"sha512"`
	Size         *int64  `json:"size"`
	Published    *bool   `json:"published"`
}

func validRelease(in *releaseIn, create bool) string {
	if create {
		if in.Platform == nil || (*in.Platform != "windows" && *in.Platform != "macos" && *in.Platform != "android") {
			return "platform 只能是 windows、macos 或 android"
		}
		if in.Version == nil {
			return "version 必填"
		}
	}
	if in.Version != nil && !versionRe.MatchString(*in.Version) {
		return "version 应形如 1.2.3 或 1.2.3-beta.1"
	}
	if in.MinSupported != nil && *in.MinSupported != "" && !versionRe.MatchString(*in.MinSupported) {
		return "minSupported 应形如 1.2.0，或留空"
	}
	if in.Channel != nil && !regexp.MustCompile(`^[a-z0-9-]{1,20}$`).MatchString(*in.Channel) {
		return "channel 只能含小写字母、数字和连字符"
	}
	if in.Notes != nil && len(*in.Notes) > 20000 {
		return "更新说明太长"
	}
	if in.DownloadURL != nil && *in.DownloadURL != "" {
		u, err := url.Parse(*in.DownloadURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return "downloadUrl 需要是 http(s) 地址"
		}
	}
	if in.SHA256 != nil && *in.SHA256 != "" && !regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString(*in.SHA256) {
		return "sha256 应为 64 位十六进制"
	}
	if in.SHA512 != nil && *in.SHA512 != "" {
		if b, err := base64.StdEncoding.DecodeString(*in.SHA512); err != nil || len(b) != 64 {
			return "sha512 应为 base64 编码的 64 字节摘要"
		}
	}
	return ""
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+releaseCols+` FROM app_releases ORDER BY platform, created_at DESC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if x, err := scanRelease(rows); err == nil {
			out = append(out, releaseJSON(x))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createRelease(w http.ResponseWriter, r *http.Request) {
	var in releaseIn
	if !decode(w, r, &in) {
		return
	}
	if msg := validRelease(&in, true); msg != "" {
		writeErr(w, http.StatusBadRequest, "release.invalid", msg)
		return
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	ch := str(in.Channel)
	if ch == "" {
		ch = "stable"
	}
	var size int64
	if in.Size != nil {
		size = *in.Size
	}
	var id string
	err := s.DB.QueryRow(r.Context(),
		`INSERT INTO app_releases (platform,channel,version,notes,force_update,min_supported,download_url,size,sha256,sha512,created_by)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
		*in.Platform, ch, strings.TrimPrefix(*in.Version, "v"), str(in.Notes), in.Force != nil && *in.Force, str(in.MinSupported), str(in.DownloadURL),
		size, strings.ToLower(str(in.SHA256)), str(in.SHA512), claimsOf(r).UserID).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusConflict, "release.conflict", "这个平台和渠道下已经有该版本号")
		return
	}
	s.audit(r, "release.create", "release", id, map[string]any{"platform": *in.Platform, "version": *in.Version})
	if in.Published != nil && *in.Published {
		if code, msg := s.setPublished(r, id, true); code != 0 {
			writeErr(w, code, "release.invalid", msg)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// setPublished 发布前要求有可下载的内容（上传了文件或登记了下载地址）。
func (s *Server) setPublished(r *http.Request, id string, v bool) (int, string) {
	if v {
		var ok bool
		_ = s.DB.QueryRow(r.Context(), `SELECT file_name<>'' OR download_url<>'' FROM app_releases WHERE id=$1`, id).Scan(&ok)
		if !ok {
			return http.StatusBadRequest, "发布前请先上传安装包，或填写下载地址"
		}
	}
	_, _ = s.DB.Exec(r.Context(), `UPDATE app_releases SET published=$2, published_at=CASE WHEN $2 THEN COALESCE(published_at, now()) ELSE published_at END WHERE id=$1`, id, v)
	return 0, ""
}

func (s *Server) patchRelease(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in releaseIn
	if !decode(w, r, &in) {
		return
	}
	in.Platform = nil // 平台和版本号创建后不可改
	in.Version = nil
	if msg := validRelease(&in, false); msg != "" {
		writeErr(w, http.StatusBadRequest, "release.invalid", msg)
		return
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE app_releases SET notes=COALESCE($2,notes), force_update=COALESCE($3,force_update), min_supported=COALESCE($4,min_supported),
		   download_url=COALESCE($5,download_url), channel=COALESCE($6,channel), sha256=COALESCE(lower($7),sha256), sha512=COALESCE($8,sha512), size=COALESCE($9,size) WHERE id=$1`,
		id, in.Notes, in.Force, in.MinSupported, in.DownloadURL, in.Channel, in.SHA256, in.SHA512, in.Size)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "release.not_found", "版本不存在")
		return
	}
	if in.Published != nil {
		if code, msg := s.setPublished(r, id, *in.Published); code != 0 {
			writeErr(w, code, "release.invalid", msg)
			return
		}
	}
	s.audit(r, "release.update", "release", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteRelease(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var name string
	_ = s.DB.QueryRow(r.Context(), `DELETE FROM app_releases WHERE id=$1 RETURNING file_name`, id).Scan(&name)
	if name != "" {
		if s.storageManager().IsRemote() {
			_ = s.storageManager().Delete(r.Context(), releaseObjectKey(id, name))
		}
		_ = os.Remove(filepath.Join(releaseDir(), id, name))
		_ = os.Remove(filepath.Join(releaseDir(), id))
	}
	s.audit(r, "release.delete", "release", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// uploadReleaseFile：请求体就是安装包本身（流式写盘，边写边算 sha256 / sha512），文件名放在 X-File-Name（或 ?name=）。
func (s *Server) uploadReleaseFile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var plat string
	if s.DB.QueryRow(r.Context(), `SELECT platform FROM app_releases WHERE id=$1`, id).Scan(&plat) != nil {
		writeErr(w, http.StatusNotFound, "release.not_found", "版本不存在")
		return
	}
	name := r.Header.Get("X-File-Name")
	if name == "" {
		name = r.URL.Query().Get("name")
	}
	if !fileNameRe.MatchString(name) || strings.Contains(name, "..") {
		writeErr(w, http.StatusBadRequest, "release.invalid", "文件名不合法（只允许字母、数字、空格和 ._+()-，最长 120）")
		return
	}
	dir := filepath.Join(releaseDir(), id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "无法创建发布目录")
		return
	}
	tmp, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "无法写入发布目录")
		return
	}
	defer os.Remove(tmp.Name())
	h256, h512 := sha256.New(), sha512.New()
	r.Body = http.MaxBytesReader(w, r.Body, maxReleaseFile)
	n, err := io.Copy(io.MultiWriter(tmp, h256, h512), r.Body)
	_ = tmp.Close()
	if err != nil || n == 0 {
		writeErr(w, http.StatusRequestEntityTooLarge, "release.too_large", fmt.Sprintf("上传失败或文件超过 %dMB", maxReleaseFile>>20))
		return
	}
	var old string
	_ = s.DB.QueryRow(r.Context(), `SELECT file_name FROM app_releases WHERE id=$1`, id).Scan(&old)
	if s.storageManager().IsRemote() {
		rf, openErr := os.Open(tmp.Name())
		if openErr != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
			return
		}
		putErr := s.storageManager().Put(r.Context(), releaseObjectKey(id, name), rf, n, "application/octet-stream")
		_ = rf.Close()
		if putErr != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "上传安装包至对象存储失败")
			return
		}
		if old != "" && old != name {
			_ = s.storageManager().Delete(r.Context(), releaseObjectKey(id, old))
		}
	} else {
		if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
			return
		}
		if old != "" && old != name {
			_ = os.Remove(filepath.Join(dir, old))
		}
	}
	sum256, sum512 := hex.EncodeToString(h256.Sum(nil)), base64.StdEncoding.EncodeToString(h512.Sum(nil))
	if _, err := s.DB.Exec(r.Context(), `UPDATE app_releases SET file_name=$2, size=$3, sha256=$4, sha512=$5, download_url='' WHERE id=$1`, id, name, n, sum256, sum512); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新版本记录失败")
		return
	}
	s.audit(r, "release.upload", "release", id, map[string]any{"file": name, "size": n})
	writeJSON(w, http.StatusOK, map[string]any{"fileName": name, "size": n, "sha256": sum256, "sha512": sum512})
}

// ---------- 公开接口（不需要登录）----------

func (s *Server) latestRelease(r *http.Request, platform, channel string) (*releaseRow, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+releaseCols+` FROM app_releases WHERE platform=$1 AND channel=$2 AND published`, platform, channel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var best *releaseRow
	for rows.Next() {
		x, err := scanRelease(rows)
		if err == nil && (best == nil || cmpVersion(x.Version, best.Version) > 0) {
			best = x
		}
	}
	if best == nil {
		return nil, http.ErrMissingFile
	}
	return best, nil
}

func relChannel(r *http.Request) string {
	if c := r.URL.Query().Get("channel"); regexp.MustCompile(`^[a-z0-9-]{1,20}$`).MatchString(c) {
		return c
	}
	return "stable"
}

func (s *Server) releaseURL(r *http.Request, x *releaseRow) string {
	if x.DownloadURL != "" {
		return x.DownloadURL
	}
	return fmt.Sprintf("/api/v1/updates/%s/files/%s", x.Platform, url.PathEscape(x.FileName))
}

// checkUpdate: GET /updates/{platform}/latest?current=1.0.0&channel=stable
func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	platform := chi.URLParam(r, "platform")
	if platform != "windows" && platform != "macos" && platform != "android" {
		writeErr(w, http.StatusNotFound, "release.not_found", "未知平台")
		return
	}
	x, err := s.latestRelease(r, platform, relChannel(r))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"updateAvailable": false, "force": false})
		return
	}
	cur := r.URL.Query().Get("current")
	has := cur != "" && versionRe.MatchString(cur)
	avail := !has || cmpVersion(x.Version, cur) > 0
	force := avail && has && (x.Force || (x.MinSupported != "" && cmpVersion(cur, x.MinSupported) < 0))
	writeJSON(w, http.StatusOK, map[string]any{
		"updateAvailable": avail, "force": force, "version": x.Version, "notes": x.Notes, "publishedAt": x.PublishedAt,
		"minSupported": x.MinSupported, "url": s.releaseURL(r, x), "size": x.Size, "sha256": x.SHA256, "sha512": x.SHA512,
	})
}

// latestYML 输出 Windows electron-updater generic provider 需要的 latest.yml。
func (s *Server) latestYML(w http.ResponseWriter, r *http.Request) {
	s.serveLatestYML(w, r, "windows")
}

// latestMacYML 输出 macOS electron-updater generic provider 需要的 latest-mac.yml（支持 ?channel=intel 区分 Intel 芯片）。
func (s *Server) latestMacYML(w http.ResponseWriter, r *http.Request) {
	s.serveLatestYML(w, r, "macos")
}

func (s *Server) serveLatestYML(w http.ResponseWriter, r *http.Request, platform string) {
	x, err := s.latestRelease(r, platform, relChannel(r))
	if err != nil || (x.FileName == "" && x.DownloadURL == "") {
		http.NotFound(w, r)
		return
	}
	file := ""
	if x.FileName != "" {
		// electron-updater 会把相对路径拼到 feedUrl（/api/v1/updates/<platform>）后面；指向 files/<name> 与下载路由一致
		file = "files/" + x.FileName
	} else { // 外部下载地址：electron-updater 允许 url 是绝对地址
		file = x.DownloadURL
	}
	date := time.Now()
	if x.PublishedAt != nil {
		date = *x.PublishedAt
	}
	q := func(v string) string { return strconv.Quote(v) }
	var b strings.Builder
	fmt.Fprintf(&b, "version: %s\nfiles:\n  - url: %s\n    sha512: %s\n    size: %d\npath: %s\nsha512: %s\nreleaseDate: %s\n",
		x.Version, q(file), x.SHA512, x.Size, q(file), x.SHA512, q(date.UTC().Format(time.RFC3339)))
	if x.Notes != "" {
		fmt.Fprintf(&b, "releaseNotes: %s\n", q(x.Notes))
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) downloadMacReleaseFile(w http.ResponseWriter, r *http.Request) {
	s.serveReleaseFile(w, r, "macos", chi.URLParam(r, "name"))
}

// downloadReleaseFile：按文件名下载已发布版本的安装包，支持 Range（断点续传和差分更新需要）。
func (s *Server) downloadReleaseFile(w http.ResponseWriter, r *http.Request) {
	platform, name := chi.URLParam(r, "platform"), chi.URLParam(r, "name")
	if platform == "" {
		platform = "windows"
	}
	s.serveReleaseFile(w, r, platform, name)
}

func (s *Server) serveReleaseFile(w http.ResponseWriter, r *http.Request, platform, name string) {
	var id string
	if s.DB.QueryRow(r.Context(), `SELECT id FROM app_releases WHERE platform=$1 AND file_name=$2 AND published ORDER BY published_at DESC LIMIT 1`, platform, name).Scan(&id) != nil {
		http.NotFound(w, r)
		return
	}
	disp := `attachment; filename="` + strings.ReplaceAll(name, `"`, "") + `"`
	if s.storageManager().IsRemote() {
		if s.serveStoredObject(w, r, releaseObjectKey(id, name), "application/octet-stream", disp, "public, max-age=3600", true) {
			return
		}
	}
	f, err := os.Open(filepath.Join(releaseDir(), id, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", disp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, st.ModTime(), f)
}
