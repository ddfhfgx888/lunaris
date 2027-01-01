package httpapi

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// prefKeys 是允许出现在 /me/preferences 与导出里的偏好键（不含任何密钥）。
var prefKeys = []string{"memory", "toolApproval", "focus", "locale", "voice", "dictationLang", "fontUi", "fontReply", "motion", "searchMode", "searchHistory", "generateFromChats", "includeSensitive", "defaultModels", "modelLines", "autoImageGen", "remoteSaveResults", "personalization", "codeEngine"}

func (s *Server) userPrefsMap(ctx context.Context, uid string) map[string]any {
	var raw json.RawMessage
	_ = s.DB.QueryRow(ctx, `SELECT preferences FROM users WHERE id=$1`, uid).Scan(&raw)
	all := map[string]any{}
	_ = json.Unmarshal(raw, &all)
	out := map[string]any{}
	for _, k := range prefKeys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}
	return out
}

func zipJSON(zw *zip.Writer, name string, v any) error {
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// exportMe：把我的数据打成 zip 下载：profile.json、chats/<id>.json、memories.json、projects.json、assistants.json（另附 design_systems.json、reflections.json）。
func (s *Server) exportMe(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var email string
	var name, avatar *string
	var createdAt time.Time
	var role string
	if s.DB.QueryRow(ctx, `SELECT email, display_name, COALESCE((SELECT public_id FROM user_avatars WHERE user_id=users.id), avatar_file_id::text), created_at, platform_role FROM users WHERE id=$1`, c.UserID).Scan(&email, &name, &avatar, &createdAt, &role) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	// 先把小体量的数据取出来；对话逐个写入，避免一次占用太多内存
	orgs := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT o.id, o.name, o.type FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=$1 AND m.status='active' ORDER BY m.joined_at`, c.UserID); err == nil {
		for rows.Next() {
			var id, n, t string
			if rows.Scan(&id, &n, &t) == nil {
				orgs = append(orgs, map[string]any{"id": id, "name": n, "type": t})
			}
		}
		rows.Close()
	}
	memories := queryMaps(ctx, s, `SELECT id::text, content, project_id::text, created_at FROM memories WHERE user_id=$1 ORDER BY created_at`,
		[]string{"id", "content", "projectId", "createdAt"}, c.UserID)
	projects := queryMaps(ctx, s, `SELECT id::text, org_id::text, name, instructions, default_model, created_at FROM projects WHERE owner_id=$1 AND `+stillMember+` ORDER BY created_at`,
		[]string{"id", "orgId", "name", "instructions", "defaultModel", "createdAt"}, c.UserID)
	for _, p := range projects {
		p["files"] = queryMaps(ctx, s, `SELECT id::text, name, mime, size, text_content, created_at FROM files WHERE project_id=$1::uuid ORDER BY created_at`,
			[]string{"id", "name", "mime", "size", "textContent", "createdAt"}, p["id"])
	}
	assistants := queryMaps(ctx, s, `SELECT id::text, org_id::text, name, description, instructions, default_model, tools, visibility, created_at FROM assistants WHERE owner_id=$1 ORDER BY created_at`,
		[]string{"id", "orgId", "name", "description", "instructions", "defaultModel", "tools", "visibility", "createdAt"}, c.UserID)
	designs := queryMaps(ctx, s, `SELECT id::text, org_id::text, name, colors, fonts, notes, created_at FROM design_systems WHERE owner_id=$1 ORDER BY created_at`,
		[]string{"id", "orgId", "name", "colors", "fonts", "notes", "createdAt"}, c.UserID)
	refl := queryMaps(ctx, s, `SELECT id::text, period, range_start, range_end, title, content, created_at FROM reflections WHERE user_id=$1 ORDER BY created_at`,
		[]string{"id", "period", "rangeStart", "rangeEnd", "title", "content", "createdAt"}, c.UserID)

	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="lunaris-export-`+time.Now().Format("20060102")+`.zip"`)
	h.Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	defer zw.Close()
	profile := map[string]any{"id": c.UserID, "email": email, "displayName": name, "hasAvatar": avatar != nil, "createdAt": createdAt, "platformRole": role,
		"preferences": s.userPrefsMap(ctx, c.UserID), "organizations": orgs, "exportedAt": time.Now().UTC()}
	if zipJSON(zw, "profile.json", profile) != nil ||
		zipJSON(zw, "memories.json", memories) != nil ||
		zipJSON(zw, "projects.json", projects) != nil ||
		zipJSON(zw, "assistants.json", assistants) != nil ||
		zipJSON(zw, "design_systems.json", designs) != nil ||
		zipJSON(zw, "reflections.json", refl) != nil {
		return
	}

	rows, err := s.DB.Query(ctx,
		`SELECT id::text, org_id::text, title, pinned, archived, is_temporary, mode, code, current_leaf_id::text, project_id::text, assistant_id::text, created_at, updated_at
		 FROM chats WHERE user_id=$1 AND `+stillMember+` ORDER BY created_at`, c.UserID)
	if err != nil {
		return
	}
	type chatHead struct {
		ID, OrgID, Title, Mode       string
		Pinned, Archived, Temporary  bool
		Code                         json.RawMessage
		Leaf, ProjectID, AssistantID *string
		CreatedAt, UpdatedAt         time.Time
	}
	var heads []chatHead
	for rows.Next() {
		var h chatHead
		if rows.Scan(&h.ID, &h.OrgID, &h.Title, &h.Pinned, &h.Archived, &h.Temporary, &h.Mode, &h.Code, &h.Leaf, &h.ProjectID, &h.AssistantID, &h.CreatedAt, &h.UpdatedAt) == nil {
			heads = append(heads, h)
		}
	}
	rows.Close()
	for _, h := range heads {
		msgs := []map[string]any{}
		mr, err := s.DB.Query(ctx, `SELECT id::text, parent_id::text, role, content, model_slug, status, input_tokens, output_tokens, created_at FROM messages WHERE chat_id=$1 ORDER BY created_at`, h.ID)
		if err != nil {
			return
		}
		for mr.Next() {
			var id, role, status string
			var parent, model *string
			var content json.RawMessage
			var in, out *int
			var at time.Time
			if mr.Scan(&id, &parent, &role, &content, &model, &status, &in, &out, &at) == nil {
				msgs = append(msgs, map[string]any{"id": id, "parentId": parent, "role": role, "content": content, "model": model, "status": status,
					"inputTokens": in, "outputTokens": out, "createdAt": at})
			}
		}
		mr.Close()
		if zipJSON(zw, "chats/"+h.ID+".json", map[string]any{
			"id": h.ID, "orgId": h.OrgID, "title": h.Title, "pinned": h.Pinned, "archived": h.Archived, "isTemporary": h.Temporary, "mode": h.Mode, "code": h.Code,
			"currentLeafId": h.Leaf, "projectId": h.ProjectID, "assistantId": h.AssistantID, "createdAt": h.CreatedAt, "updatedAt": h.UpdatedAt, "messages": msgs,
		}) != nil {
			return
		}
	}
}

// stillMember：只导出仍在其中的空间里的项目和对话；离开团队后，团队里的内容不再归本人带走。
const stillMember = `org_id IN (SELECT org_id FROM org_members WHERE user_id=$1 AND status='active')`

// queryMaps 把简单查询的结果变成 []map，列名由 keys 指定。出错时返回空切片。
func queryMaps(ctx context.Context, s *Server, sql string, keys []string, args ...any) []map[string]any {
	out := []map[string]any{}
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		vals := make([]any, len(keys))
		ptrs := make([]any, len(keys))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		m := map[string]any{}
		for i, k := range keys {
			m[k] = vals[i]
		}
		out = append(out, m)
	}
	return out
}
