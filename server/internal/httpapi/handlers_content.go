package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// ---------- 记忆 ----------

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	// ?source=import:chatgpt 只看某个来源导入的记忆；source=manual 表示没有来源标签的（对话中保存 / 手动添加）
	src := r.URL.Query().Get("source")
	rows, err := s.DB.Query(r.Context(),
		`SELECT m.id, m.content, m.project_id, COALESCE(p.name,''), m.created_at,m.edited_at, m.source, m.category, m.import_id::text FROM memories m LEFT JOIN projects p ON p.id=m.project_id
		 WHERE m.user_id=$1 AND ($2='' OR ($2='manual' AND m.source IS NULL) OR m.source=$2) ORDER BY COALESCE(m.edited_at,m.created_at) DESC LIMIT 500`, claimsOf(r).UserID, src)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, content, pname string
		var pid, source, category, importID *string
		var at time.Time
		var edited *time.Time
		if rows.Scan(&id, &content, &pid, &pname, &at, &edited, &source, &category, &importID) == nil {
			out = append(out, map[string]any{"id": id, "content": content, "projectId": pid, "projectName": pname, "createdAt": at, "editedAt": edited,
				"source": source, "category": category, "importId": importID})
		}
	}
	var pref *string
	_ = s.DB.QueryRow(r.Context(), `SELECT preferences->>'memory' FROM users WHERE id=$1`, claimsOf(r).UserID).Scan(&pref)
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "enabled": pref == nil || *pref != "false"})
}

func (s *Server) createMemory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Content = strings.TrimSpace(in.Content)
	if in.Content == "" || utf8.RuneCountInString(in.Content) > 500 {
		writeErr(w, 400, "memory.invalid", "记忆内容需为 1 到 500 个字符")
		return
	}
	var id string
	if err := s.DB.QueryRow(r.Context(), `INSERT INTO memories (user_id,content) VALUES ($1,$2) RETURNING id`, claimsOf(r).UserID, trunc(in.Content, 500)).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) patchMemory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Content = strings.TrimSpace(in.Content)
	if in.Content == "" || utf8.RuneCountInString(in.Content) > 500 {
		writeErr(w, 400, "memory.invalid", "记忆内容需为 1 到 500 个字符")
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, 404, "memory.not_found", "记忆不存在")
		return
	}
	res, err := s.DB.Exec(r.Context(), `UPDATE memories SET content=$3,edited_at=now() WHERE id=$1 AND user_id=$2`, id, claimsOf(r).UserID, in.Content)
	if err != nil {
		writeErr(w, 500, "internal", "服务器错误")
		return
	}
	if res.RowsAffected() == 0 {
		writeErr(w, 404, "memory.not_found", "记忆不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "all" {
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM memories WHERE user_id=$1`, claimsOf(r).UserID)
	} else {
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM memories WHERE id=$1 AND user_id=$2`, id, claimsOf(r).UserID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putPreferences(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Memory       *bool   `json:"memory"`
		ToolApproval *string `json:"toolApproval"`
		extPrefsIn
	}
	if !decode(w, r, &in) {
		return
	}
	ext, msg := s.validateExtPrefs(r.Context(), claimsOf(r).UserID, in.extPrefsIn)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	if in.ToolApproval != nil {
		if *in.ToolApproval != "ask" && *in.ToolApproval != "auto" && *in.ToolApproval != "turbo" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "toolApproval 只能是 ask、auto 或 turbo")
			return
		}
		if (*in.ToolApproval == "auto" || *in.ToolApproval == "turbo") && !s.autoApprovalAllowed(r.Context()) {
			writeErr(w, http.StatusForbidden, "security.auto_disabled", "管理员已禁用自动放行工具调用")
			return
		}
		_, _ = s.DB.Exec(r.Context(), `UPDATE users SET preferences = preferences || jsonb_build_object('toolApproval', $2::text) WHERE id=$1`, claimsOf(r).UserID, *in.ToolApproval)
	}
	if in.Memory != nil {
		_, _ = s.DB.Exec(r.Context(), `UPDATE users SET preferences = preferences || jsonb_build_object('memory', $2::boolean) WHERE id=$1`, claimsOf(r).UserID, *in.Memory)
	}
	s.applyExtPrefs(r.Context(), claimsOf(r).UserID, ext)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 项目 ----------

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT p.id, p.name, p.instructions, p.default_model, (SELECT count(*) FROM files f WHERE f.project_id=p.id),
		        (SELECT count(*) FROM chats ch WHERE ch.project_id=p.id AND ch.kind='chat' AND NOT ch.is_temporary AND NOT ch.archived),
		        COALESCE((SELECT max(ch.updated_at) FROM chats ch WHERE ch.project_id=p.id), p.created_at),
		        p.goal, p.icon, p.pinned, p.code, p.main_chat_id, p.device_id::text, p.visibility, p.owner_id=$1,
		        ARRAY(SELECT kb_id::text FROM project_kbs k WHERE k.project_id=p.id)
		 FROM projects p WHERE p.org_id=$2 AND ((p.owner_id=$1 AND p.visibility='private') OR (p.visibility='team' AND
		   EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=p.org_id AND m.user_id=$1 AND m.status='active')))
		 ORDER BY p.pinned DESC, p.created_at DESC`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, ins, model, goal, icon string
		var nf, nc int
		var last time.Time
		var pinned bool
		var code json.RawMessage
		var main, devID *string
		var vis string
		var mine bool
		var kbs []string
		if rows.Scan(&id, &name, &ins, &model, &nf, &nc, &last, &goal, &icon, &pinned, &code, &main, &devID, &vis, &mine, &kbs) == nil {
			if !mine { // 主对话、子线程与绑定的电脑只属于创建者
				main, code, devID = nil, nil, nil
			}
			out = append(out, map[string]any{"id": id, "name": name, "instructions": ins, "defaultModel": model, "fileCount": nf, "chatCount": nc, "lastActivityAt": last,
				"goal": goal, "icon": icon, "pinned": pinned, "code": code, "mainChatId": main, "deviceId": devID, "visibility": vis, "mine": mine, "kbIds": kbs})
		}
	}
	rows.Close()
	for _, o := range out { // 老项目惰性补主对话
		if o["mine"].(bool) && o["mainChatId"].(*string) == nil {
			if mid, err := s.ensureMainChat(r.Context(), o["id"].(string), c.OrgID, c.UserID); err == nil {
				o["mainChatId"] = mid
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

type projectIn struct {
	Name         *string         `json:"name"`
	Instructions *string         `json:"instructions"`
	DefaultModel *string         `json:"defaultModel"`
	Goal         *string         `json:"goal"`
	Icon         *string         `json:"icon"`
	Pinned       *bool           `json:"pinned"`
	Code         json.RawMessage `json:"code"`       // 缺省 = 不改；null = 清除
	Visibility   *string         `json:"visibility"` // private | team（仅团队里）
	KBIDs        []string        `json:"kbIds"`      // 缺省 = 不改
	DeviceID     json.RawMessage `json:"deviceId"`   // 缺省 = 不改；null / "" = 解绑；UUID = 绑定项目默认远程主机
}

// projectTeamFields 校验项目 / 助手 / 对话请求里的团队字段。
func (s *Server) projectTeamFields(ctx context.Context, c *auth.Claims, visibility *string, kbIDs []string) ([]string, string) {
	_, team := s.teamMember(ctx, c.UserID, c.OrgID)
	if visibility != nil && *visibility != "private" && *visibility != "team" {
		return nil, "可见范围无效"
	}
	if visibility != nil && *visibility == "team" && !team {
		return nil, "只有团队里可以建团队项目"
	}
	if visibility != nil && *visibility == "team" && !s.canShareToOrg(ctx, c.UserID, c.OrgID) {
		return nil, "当前团队已限制仅管理员可以共享内容"
	}
	if kbIDs == nil {
		return nil, ""
	}
	ids, msg := s.checkKBIDs(ctx, c.OrgID, kbIDs)
	if msg == "" && len(ids) > 0 && !team {
		msg = "知识库只能在团队里使用"
	}
	return ids, msg
}

func setKBLinks(ctx context.Context, tx pgx.Tx, table, column, id string, kbIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+column+`=$1`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+table+` (`+column+`,kb_id) SELECT $1, unnest($2::text[]::uuid[])`, id, kbIDs)
	return err
}

// projectCode 校验项目的 code 配置并返回要存储的 JSON（nil 表示清除）。msg 非空表示校验失败。
func projectCode(raw json.RawMessage) (stored []byte, msg string) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	var ci codeInput
	if json.Unmarshal(raw, &ci) != nil {
		return nil, "code 格式不正确"
	}
	if strings.TrimSpace(ci.ArchiveFileID) != "" {
		return nil, "项目的 code 配置不支持 archiveFileId（压缩包只能在创建会话时一次性使用）"
	}
	cs, msg := parseCodeInput(&ci)
	if msg != "" {
		return nil, msg
	}
	b, _ := json.Marshal(cs)
	return b, ""
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var in projectIn
	if !decode(w, r, &in) || in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "project.invalid", "项目名称必填")
		return
	}
	if in.Icon != nil && utf8.RuneCountInString(*in.Icon) > 32 {
		writeErr(w, http.StatusBadRequest, "project.invalid", "icon 最长 32 个字符")
		return
	}
	codeJSON, msg := projectCode(in.Code)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	c := claimsOf(r)
	devID, _, st, code, errMsg := s.parseOwnedDevice(r.Context(), c.UserID, in.DeviceID)
	if st != 0 {
		writeErr(w, st, code, errMsg)
		return
	}
	if g := s.planGate(r.Context(), c.UserID, c.OrgID); g.planRow != nil && g.Limits.MaxProjects > 0 && s.countProjects(r.Context(), c.UserID, c.OrgID) >= g.Limits.MaxProjects {
		writeLimitReached(w, "maxProjects", g.Limits.MaxProjects)
		return
	}
	kbIDs, msg := s.projectTeamFields(r.Context(), c, in.Visibility, in.KBIDs)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "project.invalid", msg)
		return
	}
	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(r.Context())
	var id, mainID string
	if err := tx.QueryRow(r.Context(),
		`INSERT INTO projects (org_id,owner_id,name,instructions,default_model,goal,icon,code,device_id,visibility) VALUES ($1,$2,$3,COALESCE($4,''),COALESCE($5,''),COALESCE($6,''),COALESCE($7,''),$8,$9::uuid,COALESCE($10,'private')) RETURNING id`,
		c.OrgID, c.UserID, strings.TrimSpace(*in.Name), in.Instructions, in.DefaultModel, in.Goal, in.Icon, codeJSON, devID, in.Visibility).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if len(kbIDs) > 0 && setKBLinks(r.Context(), tx, "project_kbs", "project_id", id, kbIDs) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if mainID, err = insertMainChat(r.Context(), tx, id, c.OrgID, c.UserID, strings.TrimSpace(*in.Name)); err != nil || tx.Commit(r.Context()) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "mainChatId": mainID})
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	id, c := chi.URLParam(r, "id"), claimsOf(r)
	var name, ins, model, goal, icon, vis string
	var pinned bool
	var code json.RawMessage
	var mainID, devID *string
	var kbs []string
	acc, ok := s.projectAccess(r.Context(), id, c)
	if !ok || s.DB.QueryRow(r.Context(), `SELECT name, instructions, default_model, goal, icon, pinned, code, main_chat_id, device_id::text, visibility,
		ARRAY(SELECT kb_id::text FROM project_kbs k WHERE k.project_id=projects.id) FROM projects WHERE id=$1`, id).
		Scan(&name, &ins, &model, &goal, &icon, &pinned, &code, &mainID, &devID, &vis, &kbs) != nil {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	if !acc.Owner {
		mainID, code = nil, nil
	} else if mainID == nil {
		if mid, err := s.ensureMainChat(r.Context(), id, c.OrgID, c.UserID); err == nil {
			mainID = &mid
		}
	}
	rows, _ := s.DB.Query(r.Context(), `SELECT id, name, mime, size, text_content IS NOT NULL FROM files WHERE project_id=$1 ORDER BY created_at`, id)
	files := []map[string]any{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var fid, fname, mime string
			var size int
			var readable bool
			if rows.Scan(&fid, &fname, &mime, &size, &readable) == nil {
				files = append(files, map[string]any{"id": fid, "name": fname, "mime": mime, "size": size, "readable": readable})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": name, "instructions": ins, "defaultModel": model, "files": files,
		"goal": goal, "icon": icon, "pinned": pinned, "code": code, "mainChatId": mainID, "deviceId": devID,
		"visibility": vis, "mine": acc.Owner, "canManage": acc.Manage, "kbIds": kbs})
}

func (s *Server) patchProject(w http.ResponseWriter, r *http.Request) {
	var in projectIn
	if !decode(w, r, &in) {
		return
	}
	if in.Icon != nil && utf8.RuneCountInString(*in.Icon) > 32 {
		writeErr(w, http.StatusBadRequest, "project.invalid", "icon 最长 32 个字符")
		return
	}
	codeJSON, msg := projectCode(in.Code)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	devID, setDev, st, code, errMsg := s.parseOwnedDevice(r.Context(), claimsOf(r).UserID, in.DeviceID)
	if st != 0 {
		writeErr(w, st, code, errMsg)
		return
	}
	setCode := len(in.Code) > 0 // null 也算“设置”（清除）
	pid, c, ctx := chi.URLParam(r, "id"), claimsOf(r), r.Context()
	acc, ok := s.projectAccess(ctx, pid, c)
	if !ok {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	// 团队项目的管理员可以改；可见范围、置顶和 Code 配置只有创建者能改
	if !acc.Manage || (!acc.Owner && (in.Visibility != nil || setCode || setDev || in.Pinned != nil)) {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "只有项目创建者或团队管理员可以修改")
		return
	}
	var kbIDs []string
	if in.Visibility != nil || in.KBIDs != nil {
		var org string
		_ = s.DB.QueryRow(ctx, `SELECT org_id::text FROM projects WHERE id=$1`, pid).Scan(&org)
		if org != c.OrgID {
			writeErr(w, http.StatusBadRequest, "project.invalid", "请先切换到该项目所在的团队")
			return
		}
		var msg string
		if kbIDs, msg = s.projectTeamFields(ctx, c, in.Visibility, in.KBIDs); msg != "" {
			writeErr(w, http.StatusBadRequest, "project.invalid", msg)
			return
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx,
		`UPDATE projects SET name=COALESCE($2,name), instructions=COALESCE($3,instructions), default_model=COALESCE($4,default_model),
		   goal=COALESCE($5,goal), icon=COALESCE($6,icon), pinned=COALESCE($7,pinned), code=CASE WHEN $8 THEN $9::jsonb ELSE code END,
		   visibility=COALESCE($10,visibility), device_id=CASE WHEN $11 THEN $12::uuid ELSE device_id END
		 WHERE id=$1`,
		pid, in.Name, in.Instructions, in.DefaultModel, in.Goal, in.Icon, in.Pinned, setCode, codeJSON, in.Visibility, setDev, devID)
	if err == nil && in.Visibility != nil && *in.Visibility == "private" { // 收回项目时一并收回里面的团队对话
		_, err = tx.Exec(ctx, `UPDATE chats SET team_shared=false WHERE project_id=$1`, pid)
	}
	if err == nil && kbIDs != nil {
		err = setKBLinks(ctx, tx, "project_kbs", "project_id", pid, kbIDs)
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" { // 主对话标题跟随项目名
		_, _ = s.DB.Exec(r.Context(), `UPDATE chats SET title=$2 WHERE kind='main' AND project_id=$1`, chi.URLParam(r, "id"), strings.TrimSpace(*in.Name))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	acc, ok := s.projectAccess(r.Context(), id, claimsOf(r))
	if ok && !acc.Manage {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "只有项目创建者或团队管理员可以删除")
		return
	}
	if ok {
		// 主对话与子线程只属于项目：随项目一起删除（普通对话保留，仅解除关联并收回团队可见）
		_, _ = s.DB.Exec(r.Context(), `UPDATE chats SET team_shared=false WHERE project_id=$1`, id)
		s.stopChats(r.Context(), `project_id=$1 AND kind IN ('main','thread')`, id)
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM chats WHERE project_id=$1 AND kind IN ('main','thread')`, id)
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM projects WHERE id=$1`, id)
		if acc.Team {
			s.audit(r, "project.delete", "project", id, nil)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 助手 ----------

type assistantIn struct {
	Name         *string  `json:"name"`
	Description  *string  `json:"description"`
	Instructions *string  `json:"instructions"`
	DefaultModel *string  `json:"defaultModel"`
	Visibility   *string  `json:"visibility"`
	Tools        []string `json:"tools"`
	KBIDs        []string `json:"kbIds"` // 缺省 = 不改
}

func (s *Server) listAssistants(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, name, description, instructions, default_model, tools, visibility, owner_id=$1,
		   ARRAY(SELECT kb_id::text FROM assistant_kbs k WHERE k.assistant_id=a.id) FROM assistants a
		 WHERE owner_id=$1 OR (visibility='org' AND org_id=$2 AND
		   EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=a.org_id AND m.user_id=$1 AND m.status='active')) ORDER BY created_at DESC`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, desc, ins, model, vis string
		var tools []string
		var mine bool
		var kbs []string
		if rows.Scan(&id, &name, &desc, &ins, &model, &tools, &vis, &mine, &kbs) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "description": desc, "instructions": ins, "defaultModel": model, "tools": tools, "visibility": vis, "mine": mine, "kbIds": kbs})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createAssistant(w http.ResponseWriter, r *http.Request) {
	var in assistantIn
	if !decode(w, r, &in) || in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "assistant.invalid", "助手名称必填")
		return
	}
	if in.Visibility != nil && *in.Visibility != "private" && *in.Visibility != "org" {
		writeErr(w, http.StatusBadRequest, "assistant.invalid", "可见范围无效")
		return
	}
	if in.Visibility != nil && *in.Visibility == "org" {
		c := claimsOf(r)
		if !s.canShareToOrg(r.Context(), c.UserID, c.OrgID) {
			writeErr(w, http.StatusForbidden, "org.share_restricted", "当前组织已限制仅管理员可发布组织共享助手")
			return
		}
	}
	if in.Tools == nil {
		in.Tools = []string{}
	}
	c := claimsOf(r)
	kbIDs, msg := s.projectTeamFields(r.Context(), c, nil, in.KBIDs)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "assistant.invalid", msg)
		return
	}
	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(r.Context())
	var id string
	err = tx.QueryRow(r.Context(),
		`INSERT INTO assistants (org_id,owner_id,name,description,instructions,default_model,tools,visibility)
		 VALUES ($1,$2,$3,COALESCE($4,''),COALESCE($5,''),COALESCE($6,''),$7,COALESCE($8,'private')) RETURNING id`,
		c.OrgID, c.UserID, *in.Name, in.Description, in.Instructions, in.DefaultModel, in.Tools, in.Visibility).Scan(&id)
	if err == nil && len(kbIDs) > 0 {
		err = setKBLinks(r.Context(), tx, "assistant_kbs", "assistant_id", id, kbIDs)
	}
	if err != nil || tx.Commit(r.Context()) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) patchAssistant(w http.ResponseWriter, r *http.Request) {
	var in assistantIn
	if !decode(w, r, &in) {
		return
	}
	if in.Visibility != nil && *in.Visibility != "private" && *in.Visibility != "org" {
		writeErr(w, http.StatusBadRequest, "assistant.invalid", "可见范围无效")
		return
	}
	id, c, ctx := chi.URLParam(r, "id"), claimsOf(r), r.Context()
	org, mine, ok := s.assistantManage(ctx, id, c)
	if !ok {
		writeErr(w, http.StatusNotFound, "assistant.not_found", "助手不存在或不是你创建的")
		return
	}
	if in.Visibility != nil && *in.Visibility == "org" && !s.canShareToOrg(ctx, c.UserID, org) {
		writeErr(w, http.StatusForbidden, "org.share_restricted", "当前组织已限制仅管理员可发布组织共享助手")
		return
	}
	if !mine && in.Visibility != nil {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "只有创建者可以修改可见范围")
		return
	}
	var kbIDs []string
	if in.KBIDs != nil {
		if org != c.OrgID {
			writeErr(w, http.StatusBadRequest, "assistant.invalid", "请先切换到该助手所在的团队")
			return
		}
		var msg string
		if kbIDs, msg = s.projectTeamFields(ctx, c, nil, in.KBIDs); msg != "" {
			writeErr(w, http.StatusBadRequest, "assistant.invalid", msg)
			return
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx,
		`UPDATE assistants SET name=COALESCE($2,name), description=COALESCE($3,description), instructions=COALESCE($4,instructions),
		   default_model=COALESCE($5,default_model), visibility=COALESCE($6,visibility), tools=COALESCE($7,tools)
		 WHERE id=$1`, id, in.Name, in.Description, in.Instructions, in.DefaultModel, in.Visibility, in.Tools)
	if err == nil && kbIDs != nil {
		err = setKBLinks(ctx, tx, "assistant_kbs", "assistant_id", id, kbIDs)
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteAssistant(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.assistantManage(r.Context(), chi.URLParam(r, "id"), claimsOf(r)); ok {
		_, _ = s.DB.Exec(r.Context(), `DELETE FROM assistants WHERE id=$1`, chi.URLParam(r, "id"))
	}
	w.WriteHeader(http.StatusNoContent)
}

// assistantManage：创建者可以维护自己的助手；团队共享的助手，本团队里有 space:manage 的成员也可以。
func (s *Server) assistantManage(ctx context.Context, id string, c *auth.Claims) (org string, mine, ok bool) {
	var owner, vis string
	if !uuidRe.MatchString(id) || s.DB.QueryRow(ctx, `SELECT owner_id::text, org_id::text, visibility FROM assistants WHERE id=$1`, id).Scan(&owner, &org, &vis) != nil {
		return "", false, false
	}
	if owner == c.UserID {
		return org, true, true
	}
	p, member := s.teamMember(ctx, c.UserID, org)
	return org, false, member && vis == "org" && org == c.OrgID && slices.Contains(p, permSpaceManage)
}

// ---------- 文件 ----------

const maxFileSize = 20 << 20

var textExts = map[string]bool{".txt": true, ".md": true, ".markdown": true, ".csv": true, ".tsv": true, ".json": true, ".yaml": true, ".yml": true,
	".xml": true, ".html": true, ".css": true, ".js": true, ".ts": true, ".tsx": true, ".jsx": true, ".py": true, ".go": true, ".java": true, ".c": true,
	".h": true, ".cpp": true, ".cs": true, ".rs": true, ".sh": true, ".sql": true, ".toml": true, ".ini": true, ".log": true, ".kt": true, ".swift": true}

const docExtractWait = 30 * time.Second

// readUpload 取上传文件的文字：纯文本直接读；PDF / Office 解析后读。解析太久时先返回（note 说明原因），
// 完成后由 later 收到结果。读不出文字时 note 是给用户看的原因。
func readUpload(name, mime string, data []byte) (text *string, note string, later <-chan *string) {
	if t := extractText(name, mime, data); t != nil {
		return t, "", nil
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf", ".docx", ".xlsx", ".pptx":
	default:
		return nil, "", nil
	}
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if recover() != nil {
				ch <- result{err: errKBFormat}
			}
		}()
		t, err := kbExtract(name, data)
		ch <- result{t, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err.Error(), nil
		}
		return &r.text, "", nil
	case <-time.After(docExtractWait):
		out := make(chan *string, 1)
		go func() {
			defer close(out)
			if r := <-ch; r.err == nil {
				out <- &r.text
			}
		}()
		return nil, "文档较大，还在读取文字，请过一会儿再提问", out
	}
}

// drainUpload 把没读完的上传内容读掉（有上限）：否则连接会被重置，浏览器只显示网络错误，看不到“文件太大”的提示。
func drainUpload(body io.Reader) { _, _ = io.Copy(io.Discard, io.LimitReader(body, 128<<20)) }

// uploadErr 区分“文件太大”和“格式不对”。
func uploadErr(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "文件不能超过 20MB")
		return
	}
	writeErr(w, http.StatusBadRequest, "file.invalid", "请用 multipart 上传 file 字段，且不超过 20MB")
}

// extractText 只处理纯文本类文件；PDF / Office 见 readUpload。
func extractText(name, mime string, data []byte) *string {
	if !(strings.HasPrefix(mime, "text/") || mime == "application/json" || mime == "application/xml" || textExts[strings.ToLower(filepath.Ext(name))]) {
		return nil
	}
	if len(data) > 2<<20 || !utf8.Valid(data) {
		return nil
	}
	t := string(data)
	return &t
}

func (s *Server) saveFile(w http.ResponseWriter, r *http.Request, projectID *string) {
	defer drainUpload(r.Body)
	r.Body = http.MaxBytesReader(w, r.Body, maxFileSize+1<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		uploadErr(w, err)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil || len(data) > maxFileSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "文件不能超过 20MB")
		return
	}
	c := claimsOf(r)
	// 套餐限制：单文件大小（不超过服务端 20MB 硬上限）与全部文件总容量
	if g := s.planGate(r.Context(), c.UserID, c.OrgID); g.planRow != nil {
		if m := g.Limits.MaxFileMB; m > 0 && len(data) > m<<20 {
			writeLimitReached(w, "maxFileMB", m)
			return
		}
		if m := g.Limits.MaxStorageMB; m > 0 && s.storageBytes(r.Context(), c.UserID, c.OrgID)+int64(len(data)) > int64(m)<<20 {
			writeLimitReached(w, "maxStorageMB", m)
			return
		}
	}
	mime := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	if ct := hdr.Header.Get("Content-Type"); ct != "" {
		norm := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
		if norm != "" && norm != "application/octet-stream" {
			mime = norm
		}
	}
	// 浏览器可能把 .md 标成 octet-stream，这里以内容检测为准并仅信任白名单类型的图片
	name := filepath.Base(hdr.Filename)
	// 项目文件可带相对路径（上传文件夹时保留目录结构），只接受干净的相对路径
	if projectID != nil {
		if rel := cleanRelPath(r.FormValue("path")); rel != "" {
			name = rel
		}
	}
	var id string
	text, note, later := readUpload(filepath.Base(name), mime, data)
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO files (org_id,owner_id,project_id,name,mime,size,data,text_content) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		c.OrgID, c.UserID, projectID, name, mime, len(data), data, text).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if later != nil {
		go func() {
			if t := <-later; t != nil {
				_, _ = s.DB.Exec(context.Background(), `UPDATE files SET text_content=$2 WHERE id=$1 AND text_content IS NULL`, id, *t)
			}
		}()
	}
	out := map[string]any{"id": id, "name": name, "mime": mime, "size": len(data), "readable": text != nil}
	if note != "" {
		out["note"] = i18n.For(w, note)
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) { s.saveFile(w, r, nil) }

func (s *Server) uploadProjectFile(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	if _, ok := s.projectAccess(r.Context(), pid, claimsOf(r)); !ok {
		writeErr(w, http.StatusNotFound, "project.not_found", "项目不存在")
		return
	}
	s.saveFile(w, r, &pid)
}

func (s *Server) deleteProjectFile(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	if acc, ok := s.projectAccess(r.Context(), chi.URLParam(r, "id"), c); ok { // 自己传的文件自己删；项目管理者可删任意
		_, _ = s.DB.Exec(r.Context(),
			`DELETE FROM files WHERE id=$1 AND project_id=$2 AND (owner_id=$3 OR $4)`, chi.URLParam(r, "fid"), chi.URLParam(r, "id"), c.UserID, acc.Manage)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	var name, mime string
	var data []byte
	// 自己的文件；或本团队项目里的文件、团队可见对话里发言人附上的文件
	c := claimsOf(r)
	if s.DB.QueryRow(r.Context(), `SELECT f.name, f.mime, f.data FROM files f WHERE f.id=$1 AND (f.owner_id=$2 OR
		EXISTS(SELECT 1 FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE o.status='active' AND o.type='team' AND m.org_id=$3 AND m.user_id=$2 AND m.status='active' AND (
		  EXISTS(SELECT 1 FROM projects p WHERE p.id=f.project_id AND p.org_id=$3 AND p.visibility='team') OR
		  EXISTS(SELECT 1 FROM messages msg JOIN chats ch ON ch.id=msg.chat_id WHERE ch.org_id=$3 AND ch.team_shared
		    AND COALESCE(msg.author_id, ch.user_id)=f.owner_id
		    AND msg.content->'files' @> jsonb_build_array(jsonb_build_object('id', f.id::text))))))`,
		chi.URLParam(r, "id"), c.UserID, c.OrgID).Scan(&name, &mime, &data) != nil {
		writeErr(w, http.StatusNotFound, "file.not_found", "文件不存在")
		return
	}
	// 只允许光栅图片内联显示（严禁 SVG/HTML 大小写绕过同源 XSS），其余一律按附件下载
	normMIME := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	if safeRasterImageMIME[normMIME] || normMIME == "image/avif" {
		w.Header().Set("Content-Type", normMIME)
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(filepath.Base(name)))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

// ---------- 个人 API Key ----------

func (s *Server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, name, prefix, model_whitelist, expires_at, last_used_at, created_at FROM api_keys WHERE user_id=$1 AND revoked_at IS NULL ORDER BY created_at DESC`, claimsOf(r).UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, prefix string
		var wl []string
		var exp, used *time.Time
		var at time.Time
		if rows.Scan(&id, &name, &prefix, &wl, &exp, &used, &at) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "prefix": prefix, "models": wl, "expiresAt": exp, "lastUsedAt": used, "createdAt": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string     `json:"name"`
		Models    []string   `json:"models"`
		ExpiresAt *time.Time `json:"expiresAt"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = "default"
	}
	if in.Models == nil {
		in.Models = []string{}
	}
	plain := "lx-" + newToken()
	c := claimsOf(r)
	g := s.planGate(r.Context(), c.UserID, c.OrgID)
	if !g.feature("apiAccess") {
		writeFeatureOff(w, "apiAccess")
		return
	}
	if g.planRow != nil && g.Limits.MaxAPIKeys > 0 && s.countAPIKeys(r.Context(), c.UserID, c.OrgID) >= g.Limits.MaxAPIKeys {
		writeLimitReached(w, "maxApiKeys", g.Limits.MaxAPIKeys)
		return
	}
	var id string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO api_keys (user_id,org_id,name,key_hash,prefix,model_whitelist,expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		c.UserID, c.OrgID, in.Name, hashAPIKey(plain), plain[:9], in.Models, in.ExpiresAt).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "apikey.create", "api_key", id, map[string]any{"name": in.Name})
	// 明文只在此刻返回一次
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "key": plain})
}

func (s *Server) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, _ = s.DB.Exec(r.Context(), `UPDATE api_keys SET revoked_at=now() WHERE id=$1 AND user_id=$2`, id, claimsOf(r).UserID)
	s.audit(r, "apikey.revoke", "api_key", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 产物（Artifacts）汇总 ----------

var artifactRe = regexp.MustCompile(`(?s)<artifact\s+([^>]*)>(.*?)</artifact>`)
var attrRe = regexp.MustCompile(`(\w+)\s*=\s*"([^"]*)"`)

// listArtifacts 从用户的对话里汇总产物：每个对话里同一标识只取最新版本。
func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	switch sc := r.URL.Query().Get("scope"); sc {
	case "", "mine":
	case "shared", "sent":
		s.listSharedArtifacts(w, r, sc)
		return
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "scope 只能是 mine、shared 或 sent")
		return
	}
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT m.id, m.chat_id, ch.title, m.content->>'text', m.created_at
		 FROM messages m JOIN chats ch ON ch.id=m.chat_id
		 WHERE ch.user_id=$1 AND ch.org_id=$2 AND NOT ch.is_temporary AND m.role='assistant' AND m.status IN ('done','stopped')
		   AND m.content->>'text' LIKE '%<artifact %' ORDER BY m.created_at DESC LIMIT 300`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []map[string]any{}
	for rows.Next() {
		var mid, chatID, title, text string
		var at time.Time
		if rows.Scan(&mid, &chatID, &title, &text, &at) != nil {
			continue
		}
		for _, a := range parseArtifacts(text) {
			key := chatID + "/" + a.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			content := cutBytes(a.Content, 60000)
			out = append(out, map[string]any{"truncated": len(content) < len(a.Content),
				"chatId": chatID, "chatTitle": title, "messageId": mid, "identifier": a.ID,
				"title": a.Title, "type": a.Type, "content": content, "updatedAt": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// cutBytes 按字节上限截断，不切断多字节字符（否则数据库会拒绝保存）。
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type parsedArtifact struct{ ID, Title, Type, Content string }

// parseArtifacts 从一条助手回复里提取 <artifact> 块（标识缺省为 artifact，类型缺省为 code，标题缺省为标识）。
func parseArtifacts(text string) []parsedArtifact {
	var out []parsedArtifact
	for _, m := range artifactRe.FindAllStringSubmatch(text, -1) {
		attrs := map[string]string{}
		for _, a := range attrRe.FindAllStringSubmatch(m[1], -1) {
			attrs[strings.ToLower(a[1])] = a[2]
		}
		a := parsedArtifact{ID: attrs["identifier"], Type: strings.ToLower(attrs["type"]), Title: attrs["title"], Content: strings.Trim(m[2], "\n")}
		if a.ID == "" {
			a.ID = "artifact"
		}
		if a.Type == "" {
			a.Type = "code"
		}
		if a.Title == "" {
			a.Title = a.ID
		}
		out = append(out, a)
	}
	return out
}
