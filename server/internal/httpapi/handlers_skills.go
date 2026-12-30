package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"gopkg.in/yaml.v3"
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

const (
	maxSkillZip    = 5 << 20
	maxSkillUnzip  = 10 << 20
	maxSkillFiles  = 200
	maxSkillBodyKB = 100
)

type skillFile struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	Text bool   `json:"text"`
}

type parsedSkill struct {
	Name, Description, Body string
	Files                   []skillFile
	Findings                []string // 安全扫描发现的需要留意的内容
}

// normalizeSkillUpload 接受 .zip / .skill（本质是 zip）以及单个带 frontmatter 的 .md，统一成 zip 字节。
func normalizeSkillUpload(filename string, data []byte) ([]byte, error) {
	if len(data) >= 4 && bytes.Equal(data[:2], []byte("PK")) {
		return data, nil
	}
	lower := strings.ToLower(filename)
	if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") || (strings.HasPrefix(strings.TrimPrefix(string(data), "\uFEFF"), "---") && utf8.Valid(data)) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create("SKILL.md")
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(data); err != nil {
			return nil, err
		}
		if err = zw.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("只支持 .zip、.skill 或带 name / description 的 .md 文件")
}

// parseSkillZip 校验并解析 Agent Skills 包：根目录（或唯一的顶层目录）下必须有带 frontmatter 的 SKILL.md。
func parseSkillZip(data []byte) (*parsedSkill, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("不是有效的 zip 文件")
	}
	if len(zr.File) > maxSkillFiles {
		return nil, fmt.Errorf("文件数超过 %d", maxSkillFiles)
	}
	// 判断是否有唯一顶层目录
	prefix := ""
	tops := map[string]bool{}
	for _, f := range zr.File {
		n := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "./")
		if n == "." || n == "" || strings.HasPrefix(n, "__MACOSX") {
			continue
		}
		tops[strings.SplitN(n, "/", 2)[0]] = true
	}
	hasRootSkill := false
	for _, f := range zr.File {
		if strings.EqualFold(path.Clean(f.Name), "SKILL.md") {
			hasRootSkill = true
		}
	}
	if !hasRootSkill && len(tops) == 1 {
		for t := range tops {
			prefix = t + "/"
		}
	}
	var total int64
	out := &parsedSkill{}
	var skillMD []byte
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if strings.HasPrefix(name, "__MACOSX") || path.Base(name) == ".DS_Store" {
			continue
		}
		if path.IsAbs(name) || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") {
			return nil, fmt.Errorf("包含不安全的路径：%s", f.Name)
		}
		if !strings.HasPrefix(name, prefix) {
			return nil, fmt.Errorf("压缩包必须只有一个顶层目录或直接放在根目录")
		}
		rel := strings.TrimPrefix(name, prefix)
		remain := maxSkillUnzip - total
		if remain < 0 {
			return nil, fmt.Errorf("解压后超过 %dMB", maxSkillUnzip>>20)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, remain+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		total += int64(len(b))
		if total > maxSkillUnzip {
			return nil, fmt.Errorf("解压后超过 %dMB", maxSkillUnzip>>20)
		}
		if strings.EqualFold(rel, "SKILL.md") {
			skillMD = b
		}
		if utf8.Valid(b) && len(b) < 1<<20 {
			out.Findings = append(out.Findings, scanSkillText(rel, b)...)
		}
		out.Files = append(out.Files, skillFile{Path: rel, Size: len(b), Text: utf8.Valid(b) && len(b) < 1<<20})
	}
	if skillMD == nil {
		return nil, fmt.Errorf("缺少 SKILL.md")
	}
	meta, body, err := parseSkillMD(skillMD)
	if err != nil {
		return nil, err
	}
	out.Name, out.Description, out.Body = meta.Name, meta.Description, body
	return out, nil
}

type skillMeta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	License     string `yaml:"license"`
}

// parseSkillMD 解析并校验 SKILL.md 的 frontmatter，返回元数据与正文；上传、市场安装与 GitHub 扫描共用同一套规则。
func parseSkillMD(skillMD []byte) (*skillMeta, string, error) {
	text := strings.TrimPrefix(string(skillMD), "\uFEFF")
	rest, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n")
	if !ok {
		return nil, "", fmt.Errorf("SKILL.md 需要以 --- 包围的 frontmatter 开头")
	}
	fm, body, ok := strings.Cut(rest, "\n---")
	if !ok {
		return nil, "", fmt.Errorf("SKILL.md 的 frontmatter 没有结束标记 ---")
	}
	var meta skillMeta
	if err := yaml.Unmarshal([]byte(fm), &meta); err != nil {
		return nil, "", fmt.Errorf("frontmatter 无法解析：%v", err)
	}
	meta.Name, meta.Description, meta.License = strings.TrimSpace(meta.Name), strings.TrimSpace(meta.Description), strings.TrimSpace(meta.License)
	if !skillNameRe.MatchString(meta.Name) {
		return nil, "", fmt.Errorf("name 只能含小写字母、数字和连字符（最长 64）")
	}
	if meta.Description == "" || len([]rune(meta.Description)) > 1024 {
		return nil, "", fmt.Errorf("description 必填且不超过 1024 字")
	}
	body = strings.TrimLeft(strings.TrimPrefix(body, "\n"), "\n")
	if len(body) > maxSkillBodyKB<<10 {
		return nil, "", fmt.Errorf("SKILL.md 正文超过 %dKB", maxSkillBodyKB)
	}
	return &meta, body, nil
}

func (s *Server) saveSkill(w http.ResponseWriter, r *http.Request, scope string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSkillZip+1<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "skill.invalid", "请用 multipart 上传 .zip / .skill / .md（file 字段，不超过 5MB）")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillZip+1))
	if err != nil || len(data) > maxSkillZip {
		writeErr(w, http.StatusRequestEntityTooLarge, "skill.too_large", "压缩包不能超过 5MB")
		return
	}
	data, err = normalizeSkillUpload(hdr.Filename, data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "skill.invalid", err.Error())
		return
	}
	id, ps, ae := s.storeSkill(r.Context(), claimsOf(r), scope, data, "", nil)
	if ae != nil {
		writeErr(w, ae.status, ae.code, ae.msg)
		return
	}
	s.audit(r, "skill.upload", "skill", id, map[string]any{"name": ps.Name, "scope": scope})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": ps.Name, "description": ps.Description, "files": ps.Files, "scan": skillScan(ps)})
}

type opError struct {
	status    int
	code, msg string
}

// storeSkill 校验技能包（zip 字节）并保存；手动上传与市场安装共用。catalogID 为空表示手动上传。
func (s *Server) storeSkill(ctx context.Context, c *auth.Claims, scope string, data []byte, catalogID string, source []byte) (string, *parsedSkill, *opError) {
	ps, err := parseSkillZip(data)
	if err != nil {
		return "", nil, &opError{http.StatusBadRequest, "skill.invalid", err.Error()}
	}
	sum := sha256.Sum256(data)
	files, _ := json.Marshal(ps.Files)
	var owner, org any
	switch scope {
	case "user":
		owner = c.UserID
	case "org":
		org = c.OrgID
		owner = c.UserID
	default:
		owner = c.UserID
	}
	var cid any
	if catalogID != "" {
		cid = catalogID
		// 市场安装不覆盖同名的手动上传 / 其它来源技能；重复安装同一条目则更新到当前版本
		var existing *string
		err := s.DB.QueryRow(ctx,
			`SELECT catalog_id FROM skills WHERE scope=$1 AND name=$2 AND (($1='user' AND owner_id=$3) OR ($1='org' AND org_id=$4) OR $1='platform')`,
			scope, ps.Name, c.UserID, c.OrgID).Scan(&existing)
		if err == nil && (existing == nil || *existing != catalogID) {
			return "", nil, &opError{http.StatusConflict, "catalog.name_conflict", "已有同名技能「" + ps.Name + "」，请先删除或改名后再安装"}
		}
	}
	var src any
	if source != nil {
		src = source
	}
	var id string
	var q string
	switch scope {
	case "user":
		q = `INSERT INTO skills (scope,owner_id,org_id,name,description,sha256,archive,body,files,catalog_id,source) VALUES ('user',$1,NULL,$2,$3,$4,$5,$6,$7,$8,$9)
		     ON CONFLICT (owner_id,name) WHERE scope='user' DO UPDATE SET description=$3, sha256=$4, archive=$5, body=$6, files=$7, catalog_id=$8, source=$9, version=skills.version+1, updated_at=now() RETURNING id`
	case "org":
		q = `INSERT INTO skills (scope,owner_id,org_id,name,description,sha256,archive,body,files,catalog_id,source) VALUES ('org',$1,$10,$2,$3,$4,$5,$6,$7,$8,$9)
		     ON CONFLICT (org_id,name) WHERE scope='org' DO UPDATE SET description=$3, sha256=$4, archive=$5, body=$6, files=$7, catalog_id=$8, source=$9, version=skills.version+1, updated_at=now() RETURNING id`
	default:
		q = `INSERT INTO skills (scope,owner_id,org_id,name,description,sha256,archive,body,files,catalog_id,source) VALUES ('platform',$1,NULL,$2,$3,$4,$5,$6,$7,$8,$9)
		     ON CONFLICT (name) WHERE scope='platform' DO UPDATE SET description=$3, sha256=$4, archive=$5, body=$6, files=$7, catalog_id=$8, source=$9, version=skills.version+1, updated_at=now() RETURNING id`
	}
	args := []any{owner, ps.Name, ps.Description, hex.EncodeToString(sum[:]), data, ps.Body, files, cid, src}
	if scope == "org" {
		args = append(args, org)
	}
	if err := s.DB.QueryRow(ctx, q, args...).Scan(&id); err != nil {
		return "", nil, &opError{http.StatusInternalServerError, "internal", "服务器错误"}
	}
	if scope == "user" {
		_, _ = s.DB.Exec(ctx, `INSERT INTO skill_installs (user_id,skill_id,enabled) VALUES ($1,$2,true) ON CONFLICT DO NOTHING`, c.UserID, id)
	}
	return id, ps, nil
}

func skillScan(ps *parsedSkill) map[string]any {
	st := "ok"
	if len(ps.Findings) > 0 {
		st = "warn"
	}
	f := ps.Findings
	if f == nil {
		f = []string{}
	}
	return map[string]any{"status": st, "findings": f, "fileCount": len(ps.Files)}
}

// scanSkillUpload 只解析并扫描，不保存；上传前给界面展示“安全扫描”结果。
func (s *Server) scanSkillUpload(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "skills") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSkillZip+1<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "skill.invalid", "请用 multipart 上传 .zip / .skill / .md（file 字段，不超过 5MB）")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillZip+1))
	if err != nil || len(data) > maxSkillZip {
		writeErr(w, http.StatusRequestEntityTooLarge, "skill.too_large", "文件不能超过 5MB")
		return
	}
	if data, err = normalizeSkillUpload(hdr.Filename, data); err != nil {
		writeErr(w, http.StatusBadRequest, "skill.invalid", err.Error())
		return
	}
	ps, err := parseSkillZip(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "skill.invalid", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": ps.Name, "description": ps.Description, "files": ps.Files, "scan": skillScan(ps)})
}

func (s *Server) uploadSkill(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "skills") {
		return
	}
	scope := "user"
	if r.URL.Query().Get("scope") == "org" {
		c := claimsOf(r)
		if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); !ok || !slices.Contains(p, "org:write") {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "共享给组织需要组织管理权限")
			return
		}
		scope = "org"
	}
	s.saveSkill(w, r, scope)
}

func (s *Server) uploadPlatformSkill(w http.ResponseWriter, r *http.Request) {
	s.saveSkill(w, r, "platform")
}

func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT k.id, k.scope, k.name, k.description, k.version, k.files, COALESCE(i.enabled,false), k.owner_id=$1
		 FROM skills k LEFT JOIN skill_installs i ON i.skill_id=k.id AND i.user_id=$1
		 WHERE (k.scope='user' AND k.owner_id=$1) OR (k.scope='org' AND k.org_id=$2) OR k.scope='platform' ORDER BY k.scope, k.name`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, scope, name, desc string
		var ver int
		var files json.RawMessage
		var en, mine bool
		if rows.Scan(&id, &scope, &name, &desc, &ver, &files, &en, &mine) == nil {
			out = append(out, map[string]any{"id": id, "scope": scope, "name": name, "description": desc, "version": ver, "files": files, "enabled": en, "mine": mine})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) setSkillEnabled(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	id := chi.URLParam(r, "id")
	var ok bool
	_ = s.DB.QueryRow(r.Context(),
		`SELECT EXISTS(SELECT 1 FROM skills WHERE id=$1 AND ((scope='user' AND owner_id=$2) OR (scope='org' AND org_id=$3) OR scope='platform'))`, id, c.UserID, c.OrgID).Scan(&ok)
	if !ok {
		writeErr(w, http.StatusNotFound, "skill.not_found", "技能不存在")
		return
	}
	_, _ = s.DB.Exec(r.Context(),
		`INSERT INTO skill_installs (user_id,skill_id,enabled) VALUES ($1,$2,$3) ON CONFLICT (user_id,skill_id) DO UPDATE SET enabled=$3`, c.UserID, id, in.Enabled)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSkill(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	id := chi.URLParam(r, "id")
	var scope string
	var owner *string
	var org *string
	if s.DB.QueryRow(r.Context(), `SELECT scope, owner_id, org_id FROM skills WHERE id=$1`, id).Scan(&scope, &owner, &org) != nil {
		writeErr(w, http.StatusNotFound, "skill.not_found", "技能不存在")
		return
	}
	allowed := false
	switch scope {
	case "user":
		allowed = owner != nil && *owner == c.UserID
	case "org":
		if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); ok && org != nil && *org == c.OrgID {
			allowed = slices.Contains(p, "org:write")
		}
	case "platform":
		allowed = c.PlatformRole == "admin"
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "没有权限删除这个技能")
		return
	}
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM skills WHERE id=$1`, id)
	s.audit(r, "skill.delete", "skill", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 供模型使用 ----------

type enabledSkill struct {
	ID, Name, Description, Body string
	Files                       []skillFile
}

func (s *Server) enabledSkills(ctx context.Context, uid, orgID string) []enabledSkill {
	rows, err := s.DB.Query(ctx,
		`SELECT k.id, k.name, k.description, k.body, k.files FROM skills k JOIN skill_installs i ON i.skill_id=k.id AND i.user_id=$1 AND i.enabled
		 WHERE (k.scope='user' AND k.owner_id=$1) OR (k.scope='org' AND k.org_id=$2) OR k.scope='platform' ORDER BY k.name`, uid, orgID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []enabledSkill
	for rows.Next() {
		var k enabledSkill
		var files []byte
		if rows.Scan(&k.ID, &k.Name, &k.Description, &k.Body, &files) == nil {
			_ = json.Unmarshal(files, &k.Files)
			out = append(out, k)
		}
	}
	return out
}

func skillsPrompt(skills []enabledSkill) string {
	var sb strings.Builder
	sb.WriteString("你可以使用以下技能。仅当任务匹配某个技能的描述时，先调用 load_skill 读取完整说明再执行；不需要时不要加载：\n")
	for _, k := range skills {
		fmt.Fprintf(&sb, "- %s：%s\n", k.Name, k.Description)
	}
	return sb.String()
}

func (s *Server) skillTools(skills []enabledSkill, sandbox bool) map[string]serverTool {
	byName := map[string]enabledSkill{}
	for _, k := range skills {
		byName[k.Name] = k
	}
	names := make([]string, 0, len(skills))
	for _, k := range skills {
		names = append(names, k.Name)
	}
	nameSchema := map[string]any{"type": "string", "enum": names, "description": "技能名称"}
	out := map[string]serverTool{
		"load_skill": {
			def: gateway.ToolDef{Name: "load_skill", Description: "读取某个技能的完整说明（SKILL.md）及其附带文件列表。",
				Parameters: objSchema(map[string]any{"name": nameSchema}, "name")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct{ Name string }
				_ = json.Unmarshal(args, &a)
				k, ok := byName[a.Name]
				if !ok {
					return "", fmt.Errorf("没有名为 %q 的技能", a.Name)
				}
				var sb strings.Builder
				sb.WriteString(k.Body)
				var others []string
				for _, f := range k.Files {
					if f.Path != "SKILL.md" {
						others = append(others, fmt.Sprintf("%s（%d 字节）", f.Path, f.Size))
					}
				}
				if len(others) > 0 {
					sb.WriteString("\n\n附带文件：\n- " + strings.Join(others, "\n- "))
					sb.WriteString("\n文本文件可用 read_skill_file 读取。")
					if sandbox {
						dir, err := env.s.pushSkillToSandbox(ctx, env, k)
						if err == nil {
							sb.WriteString("\n文件已放入沙箱：" + dir + "，脚本请用 sandbox_exec 在沙箱中运行。")
						}
					}
				}
				return sb.String(), nil
			},
		},
		"read_skill_file": {
			def: gateway.ToolDef{Name: "read_skill_file", Description: "读取技能附带的文本文件。",
				Parameters: objSchema(map[string]any{"name": nameSchema, "path": map[string]any{"type": "string", "description": "相对路径"}}, "name", "path")},
			run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
				var a struct{ Name, Path string }
				_ = json.Unmarshal(args, &a)
				k, ok := byName[a.Name]
				if !ok {
					return "", fmt.Errorf("没有名为 %q 的技能", a.Name)
				}
				b, err := env.s.skillFile(ctx, k.ID, a.Path)
				if err != nil {
					return "", err
				}
				if !utf8.Valid(b) {
					return "", fmt.Errorf("这是二进制文件，无法直接读取")
				}
				return trunc(string(b), 100000), nil
			},
		},
	}
	return out
}

func (s *Server) skillArchive(ctx context.Context, id string) (*zip.Reader, error) {
	var data []byte
	if err := s.DB.QueryRow(ctx, `SELECT archive FROM skills WHERE id=$1`, id).Scan(&data); err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(data), int64(len(data)))
}

func (s *Server) skillFile(ctx context.Context, id, rel string) ([]byte, error) {
	rel = path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if rel == "." || path.IsAbs(rel) || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("路径无效")
	}
	zr, err := s.skillArchive(ctx, id)
	if err != nil {
		return nil, err
	}
	prefix := ""
	hasRoot := false
	for _, f := range zr.File {
		if path.Clean(f.Name) == "SKILL.md" {
			hasRoot = true
		}
	}
	if !hasRoot {
		for _, f := range zr.File {
			if strings.HasSuffix(path.Clean(f.Name), "/SKILL.md") {
				prefix = strings.TrimSuffix(path.Clean(f.Name), "SKILL.md")
				break
			}
		}
	}
	for _, f := range zr.File {
		if path.Clean(strings.ReplaceAll(f.Name, "\\", "/")) == prefix+rel {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, 8<<20))
		}
	}
	return nil, fmt.Errorf("文件不存在：%s", rel)
}
