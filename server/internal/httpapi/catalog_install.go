package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// ---------- 用户安装 ----------

type installBody struct {
	Scope   string            `json:"scope"`
	Name    string            `json:"name"`
	Params  map[string]string `json:"params"`
	Headers map[string]string `json:"headers"`
}

func decodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	err := json.NewDecoder(r.Body).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return false
	}
	return true
}

func writeGHErr(w http.ResponseWriter, err error) {
	var rl *ghRateLimitErr
	if errors.As(err, &rl) {
		writeErr(w, http.StatusTooManyRequests, "catalog.rate_limited", err.Error())
		return
	}
	writeErr(w, http.StatusBadGateway, "catalog.fetch_failed", "从 GitHub 获取失败："+trunc(err.Error(), 200))
}

// installCatalogSkill 把目录里的技能从 GitHub 拉取到服务端，走与上传完全相同的校验与安全扫描后保存。
func (s *Server) installCatalogSkill(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	if s.featureDenied(w, r.Context(), c.UserID, c.OrgID, "skills") {
		return
	}
	e, err := s.findCatalogItem(r.Context(), "skill", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if e == nil {
		writeErr(w, http.StatusNotFound, "catalog.not_found", "目录里没有这个技能")
		return
	}
	var in installBody
	if !decodeOptional(w, r, &in) {
		return
	}
	scope := "user"
	switch in.Scope {
	case "", "user":
	case "org":
		if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); !ok || !slices.Contains(p, "org:write") {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "共享给组织需要组织管理权限")
			return
		}
		scope = "org"
	case "platform":
		if c.PlatformRole != "admin" {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "安装为平台技能需要平台管理员权限")
			return
		}
		scope = "platform"
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "scope 只能是 user / org / platform")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	pack, err := s.fetchSkillPack(ctx, e.Source, e.Install.Type == "skill-md")
	if err != nil {
		writeGHErr(w, err)
		return
	}
	src, _ := json.Marshal(map[string]any{"repo": e.Source.Repo, "path": e.Source.Path, "ref": e.Source.Ref, "commit": pack.Commit, "license": e.License})
	id, ps, ae := s.storeSkill(ctx, c, scope, pack.Zip, e.ID, src)
	if ae != nil {
		writeErr(w, ae.status, ae.code, ae.msg)
		return
	}
	if scope != "user" { // 个人技能在 storeSkill 里已启用；组织 / 平台技能也让安装者自己启用
		_, _ = s.DB.Exec(r.Context(), `INSERT INTO skill_installs (user_id,skill_id,enabled) VALUES ($1,$2,true) ON CONFLICT DO NOTHING`, c.UserID, id)
	}
	s.audit(r, "catalog.skill.install", "skill", id, map[string]any{"catalogId": e.ID, "name": ps.Name, "scope": scope, "repo": e.Source.Repo, "commit": pack.Commit})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": ps.Name, "description": ps.Description, "scope": scope, "files": ps.Files,
		"scan": skillScan(ps), "commit": pack.Commit, "skipped": orEmpty(pack.Skipped), "catalogId": e.ID})
}

var paramValueRe = regexp.MustCompile(`^[A-Za-z0-9._~:@+-]{1,200}$`)

// buildMCPFromCatalog 校验请求里的参数并生成最终的地址与请求头。错误信息只提到字段名，绝不包含用户填写的值。
func buildMCPFromCatalog(e *catalogEntry, in *installBody) (string, map[string]string, *opError) {
	bad := func(code, msg string) (string, map[string]string, *opError) {
		return "", nil, &opError{http.StatusBadRequest, code, msg}
	}
	spec := e.Install
	known := map[string]catalogField{}
	for _, p := range spec.Params {
		known[p.Key] = p
	}
	for k := range in.Params {
		if _, ok := known[k]; !ok {
			return bad("catalog.param_unknown", "不支持的参数："+trunc(k, 40))
		}
	}
	u := spec.URL
	for _, p := range spec.Params {
		v := strings.TrimSpace(in.Params[p.Key])
		label := p.Label
		if label == "" {
			label = p.Key
		}
		if v == "" {
			if p.Required {
				return bad("catalog.param_missing", "缺少必填参数："+label)
			}
			return bad("catalog.param_missing", "参数不能为空："+label)
		}
		if !paramValueRe.MatchString(v) {
			return bad("catalog.param_invalid", "参数格式不正确（只能含字母、数字和 . _ ~ : @ + -）："+label)
		}
		ph := "{" + p.Key + "}"
		if i := strings.Index(u, "?"); i >= 0 && strings.Index(u, ph) > i {
			u = strings.ReplaceAll(u, ph, url.QueryEscape(v))
		} else {
			u = strings.ReplaceAll(u, ph, url.PathEscape(v))
		}
	}
	hdrs := map[string]string{}
	defs := map[string]catalogHeader{}
	for _, h := range spec.Headers {
		defs[strings.ToLower(h.Name)] = h
	}
	got := map[string]string{}
	for k, v := range in.Headers {
		if _, ok := defs[strings.ToLower(k)]; !ok {
			return bad("catalog.param_unknown", "不支持的请求头："+trunc(k, 40))
		}
		got[strings.ToLower(k)] = v
	}
	for _, h := range spec.Headers {
		v := strings.TrimSpace(got[strings.ToLower(h.Name)])
		label := h.Label
		if label == "" {
			label = h.Name
		}
		if v == "" {
			if h.Required {
				return bad("catalog.param_missing", "缺少必填项："+label)
			}
			continue
		}
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n\x00") {
			return bad("catalog.param_invalid", "填写的内容格式不正确："+label)
		}
		tpl := h.Template
		if tpl == "" {
			tpl = "{value}"
		}
		hdrs[h.Name] = strings.Replace(tpl, "{value}", v, 1)
	}
	pu, err := url.Parse(u)
	tpl, _ := url.Parse(strings.NewReplacer("{", "x", "}", "x").Replace(spec.URL))
	if err != nil || tpl == nil || pu.Scheme != "https" || pu.Host != tpl.Host || strings.ContainsAny(u, "{}") {
		return bad("catalog.param_invalid", "参数无法组成有效的连接地址")
	}
	return pu.String(), hdrs, nil
}

func defaultMCPName(id string) string {
	n := id
	if len(n) > 32 {
		n = n[:32]
	}
	return strings.TrimRight(n, "-_")
}

// installCatalogMCP 为当前用户创建远程 MCP 连接器。命令类（stdio）与 OAuth 类条目明确不支持。
func (s *Server) installCatalogMCP(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	if s.featureDenied(w, r.Context(), c.UserID, c.OrgID, "mcp") {
		return
	}
	e, err := s.findCatalogItem(r.Context(), "mcp", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if e == nil {
		writeErr(w, http.StatusNotFound, "catalog.not_found", "目录里没有这个连接器")
		return
	}
	if ok, reason := e.installable(); !ok {
		writeErr(w, http.StatusUnprocessableEntity, "catalog.unsupported", reason)
		return
	}
	var in installBody
	if !decodeOptional(w, r, &in) {
		return
	}
	scope := "user"
	switch in.Scope {
	case "", "user":
	case "org":
		if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); !ok || !slices.Contains(p, "org:write") {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "共享给组织需要组织管理权限")
			return
		}
		scope = "org"
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "scope 只能是 user / org")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = defaultMCPName(e.ID)
	}
	if !nameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "mcp.invalid", "名称只能含字母、数字、下划线和连字符（最长 32）")
		return
	}
	finalURL, hdrs, ae := buildMCPFromCatalog(e, &in)
	if ae != nil {
		writeErr(w, ae.status, ae.code, ae.msg)
		return
	}
	id, err := s.insertMCP(r.Context(), c.UserID, c.OrgID, scope, name, finalURL, hdrs, e.ID)
	if err != nil {
		writeErr(w, http.StatusConflict, "mcp.conflict", "已有同名连接器")
		return
	}
	u, _ := url.Parse(finalURL)
	s.audit(r, "catalog.mcp.install", "mcp", id, map[string]any{"catalogId": e.ID, "name": name, "host": u.Host, "scope": scope, "headers": len(hdrs)})
	res := map[string]any{"id": id, "name": name, "scope": scope, "catalogId": e.ID, "headerNames": headerKeys(hdrs)}
	inst := &mcpInstall{ID: id, Name: name, URL: finalURL, Headers: hdrs}
	if err := s.refreshTools(r.Context(), id, inst); err != nil {
		res["warning"] = "已保存，但连接失败：" + trunc(sanitizeSecret(err.Error(), hdrs), 200)
	}
	writeJSON(w, http.StatusCreated, res)
}

func headerKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// sanitizeSecret 保险起见把错误文本里可能出现的密钥原文抹掉。
func sanitizeSecret(msg string, hdrs map[string]string) string {
	for _, v := range hdrs {
		if len(v) >= 6 {
			msg = strings.ReplaceAll(msg, v, "***")
		}
		if _, tok, ok := strings.Cut(v, " "); ok && len(tok) >= 6 {
			msg = strings.ReplaceAll(msg, tok, "***")
		}
	}
	return msg
}

// ---------- 管理员：目录管理 ----------

func (s *Server) adminListCatalog(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != "skill" && kind != "mcp" && kind != "persona" && kind != "assistant" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind 只能是 skill、mcp、persona 或 assistant")
		return
	}
	all, err := s.loadCatalog(r.Context(), kind, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]map[string]any, 0, len(all))
	for _, e := range all {
		out = append(out, itemJSON(e, nil, true))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": len(out), "licenses": catalogLicenses, "personaCategories": personaCategoryList(), "assistantCategories": assistantCategoryList()})
}

// adminAddItems 把（通常来自扫描结果的）条目加入目录。逐项严格校验，不信任客户端传来的任何字段。
func (s *Server) adminAddItems(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Items                []catalogItem `json:"items"`
		AcceptUnknownLicense bool          `json:"acceptUnknownLicense"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Items) == 0 || len(in.Items) > 100 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "一次需要加入 1~100 个条目")
		return
	}
	all, _ := s.loadCatalog(r.Context(), "", true)
	taken := map[string]bool{}
	for _, e := range all {
		taken[e.ID] = true
	}
	type itemErr struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	added := []string{}
	errs := []itemErr{}
	for i := range in.Items {
		it := in.Items[i]
		it.Name, it.Description = strings.TrimSpace(it.Name), strings.TrimSpace(it.Description)
		fail := func(m string) { errs = append(errs, itemErr{it.ID, m}) }
		if err := validateCatalogItem(&it, in.AcceptUnknownLicense); err != nil {
			fail(err.Error())
			continue
		}
		if taken[it.ID] {
			fail("目录里已有相同 id 的条目")
			continue
		}
		b, _ := json.Marshal(it)
		if _, err := s.DB.Exec(r.Context(), `INSERT INTO catalog_items (id,kind,data,builtin,created_by) VALUES ($1,$2,$3,false,$4)`, it.ID, it.Kind, b, claimsOf(r).UserID); err != nil {
			fail("保存失败")
			continue
		}
		taken[it.ID] = true
		added = append(added, it.ID)
		s.audit(r, "catalog.add", it.Kind, it.ID, map[string]any{"repo": it.Source.Repo, "path": it.Source.Path, "license": it.License})
	}
	if len(added) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "catalog.invalid", "message": "没有条目被加入：" + errs[0].Error}, "added": added, "errors": errs})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"added": added, "errors": errs})
}

func (s *Server) adminPatchItem(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hidden *bool `json:"hidden"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Hidden == nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "需要提供 hidden")
		return
	}
	id := chi.URLParam(r, "id")
	all, _ := s.loadCatalog(r.Context(), "", true)
	var found *catalogEntry
	for i := range all {
		if all[i].ID == id {
			found = &all[i]
		}
	}
	if found == nil {
		writeErr(w, http.StatusNotFound, "catalog.not_found", "目录里没有这个条目")
		return
	}
	s.setCatalogHidden(r, found, *in.Hidden)
	s.audit(r, "catalog.hide", found.Kind, id, map[string]any{"hidden": *in.Hidden})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setCatalogHidden(r *http.Request, e *catalogEntry, hidden bool) {
	if e.Origin == "custom" {
		_, _ = s.DB.Exec(r.Context(), `UPDATE catalog_items SET hidden=$2 WHERE id=$1 AND NOT builtin`, e.ID, hidden)
		return
	}
	if hidden {
		_, _ = s.DB.Exec(r.Context(), `INSERT INTO catalog_items (id,kind,data,hidden,builtin,created_by) VALUES ($1,$2,'{}'::jsonb,true,true,$3)
			ON CONFLICT (id) DO UPDATE SET hidden=true`, e.ID, e.Kind, claimsOf(r).UserID)
	} else {
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM catalog_items WHERE id=$1 AND builtin`, e.ID)
	}
}

// adminDeleteItem 删除自定义条目；内置条目随代码发布，不能删除，只会被隐藏（可恢复）。
func (s *Server) adminDeleteItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	all, _ := s.loadCatalog(r.Context(), "", true)
	for i := range all {
		if all[i].ID != id {
			continue
		}
		if all[i].Origin == "builtin" {
			s.setCatalogHidden(r, &all[i], true)
			s.audit(r, "catalog.hide", all[i].Kind, id, map[string]any{"hidden": true})
		} else {
			_, _ = s.DB.Exec(r.Context(), `DELETE FROM catalog_items WHERE id=$1 AND NOT builtin`, id)
			s.audit(r, "catalog.delete", all[i].Kind, id, nil)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeErr(w, http.StatusNotFound, "catalog.not_found", "目录里没有这个条目")
}
