// 团队协作（见 docs/team-collab-kb-design.md）：团队概览与自助建团队、团队项目 / 对话 / 助手的访问控制。
// 所有判断都查库，不信任访问令牌里缓存的组织身份：成员被移出后立即失效。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

const (
	permKBManage    = "kb:manage"    // 建 / 删团队知识库与文档
	permSpaceManage = "space:manage" // 维护他人的团队项目、团队助手与团队对话的共享状态

)

type teamSettings struct {
	TrialDays  int    `json:"trialDays"`  // 新团队试用天数，0 = 不试用
	TrialSeats int    `json:"trialSeats"` // 试用席位
	EmbedModel string `json:"embedModel"` // 知识库使用的向量模型 slug；空 = 第一个启用的 embedding 模型
}

func (s *Server) teamCfg(ctx context.Context) teamSettings {
	var c teamSettings
	var v []byte
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='team'`).Scan(&v) == nil {
		_ = json.Unmarshal(v, &c)
	}
	return c
}

// teamMember：uid 是 orgID 这个团队（不含个人空间）的活跃成员时返回其权限。
func (s *Server) teamMember(ctx context.Context, uid, orgID string) ([]string, bool) {
	var p []string
	err := s.DB.QueryRow(ctx,
		`SELECT r.permissions FROM org_members m JOIN roles r ON r.id=m.role_id JOIN organizations o ON o.id=m.org_id
		 WHERE m.user_id=$1 AND m.org_id=$2 AND m.status='active' AND o.status='active' AND o.type='team'`, uid, orgID).Scan(&p)
	return p, err == nil
}

// requireTeam：当前令牌所在组织必须是团队且本人仍是成员。
func (s *Server) requireTeam(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	c := claimsOf(r)
	p, ok := s.teamMember(r.Context(), c.UserID, c.OrgID)
	if !ok {
		writeErr(w, http.StatusForbidden, "team.required", "请先切换到一个团队")
	}
	return p, ok
}

// ownTeamChatOK：按“本人创建的对话”读取时追加的条件（ch 是 chats 别名，$2 是用户）——
// 团队里的对话在本人离开团队后不再可读。
const ownTeamChatOK = ` AND NOT EXISTS(SELECT 1 FROM organizations o WHERE o.id=ch.org_id AND o.type='team' AND NOT EXISTS(
	SELECT 1 FROM org_members om WHERE om.org_id=o.id AND om.user_id=$2 AND om.status='active'))`

// ---------- 对话访问 ----------

type chatAcc struct {
	OwnerID, OrgID string
	Owner          bool // 本人创建
	Team           bool // 对话位于团队组织
	Shared         bool // 团队可见
	Manage         bool // 有 space:manage
}

// chatAccess：本人可访问自己的对话（团队里的要求仍是成员）；团队可见的对话，切换到该团队的成员可访问。
func (s *Server) chatAccess(ctx context.Context, chatID string, c *auth.Claims) (chatAcc, bool) {
	var a chatAcc
	var typ string
	if !uuidRe.MatchString(chatID) {
		return a, false
	}
	if s.DB.QueryRow(ctx, `SELECT ch.user_id::text, ch.org_id::text, o.type, ch.team_shared FROM chats ch JOIN organizations o ON o.id=ch.org_id WHERE ch.id=$1`, chatID).
		Scan(&a.OwnerID, &a.OrgID, &typ, &a.Shared) != nil {
		return a, false
	}
	a.Owner, a.Team = a.OwnerID == c.UserID, typ == "team"
	if !a.Team {
		a.Shared = false
		return a, a.Owner
	}
	p, member := s.teamMember(ctx, c.UserID, a.OrgID)
	a.Manage = slices.Contains(p, permSpaceManage)
	return a, member && (a.Owner || (a.Shared && a.OrgID == c.OrgID))
}

// ---------- 项目与助手访问 ----------

type projectAcc struct {
	Owner, Team, Manage bool // Manage：可改设置 / 删除
}

// projectAccess：个人项目只有主人；团队项目要求切换到该团队且仍是成员。
func (s *Server) projectAccess(ctx context.Context, projectID string, c *auth.Claims) (projectAcc, bool) {
	var a projectAcc
	var owner, org, vis string
	if !uuidRe.MatchString(projectID) {
		return a, false
	}
	if s.DB.QueryRow(ctx, `SELECT owner_id::text, org_id::text, visibility FROM projects WHERE id=$1`, projectID).Scan(&owner, &org, &vis) != nil {
		return a, false
	}
	a.Owner, a.Team = owner == c.UserID, vis == "team"
	if !a.Team {
		a.Manage = a.Owner
		return a, a.Owner
	}
	p, member := s.teamMember(ctx, c.UserID, org)
	if !member || org != c.OrgID {
		return a, false
	}
	a.Manage = a.Owner || slices.Contains(p, permSpaceManage)
	return a, true
}

// assistantUsable：自己的助手，或本团队共享的助手。
func (s *Server) assistantUsable(ctx context.Context, assistantID, uid, orgID string) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM assistants a WHERE a.id=$1::uuid AND (a.owner_id=$2 OR (a.visibility='org' AND a.org_id=$3 AND
		   EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=a.org_id AND m.user_id=$2 AND m.status='active'))))`, assistantID, uid, orgID).Scan(&ok)
	return ok
}

// ---------- 团队概览（创建团队见 org_enhancements.go） ----------

// getTeam：GET /team 当前团队概览。成员名单对全体成员可见（协作需要知道对方是谁）。
func (s *Server) getTeam(w http.ResponseWriter, r *http.Request) {
	perms, ok := s.requireTeam(w, r)
	if !ok {
		return
	}
	c, ctx := claimsOf(r), r.Context()
	var name string
	_ = s.DB.QueryRow(ctx, `SELECT name FROM organizations WHERE id=$1`, c.OrgID).Scan(&name)
	rows, err := s.DB.Query(ctx,
		`SELECT u.id, u.email, COALESCE(u.display_name,''), r.name FROM org_members m JOIN users u ON u.id=m.user_id JOIN roles r ON r.id=m.role_id
		 WHERE m.org_id=$1 AND m.status='active' ORDER BY m.joined_at LIMIT 1000`, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	members := []map[string]any{}
	for rows.Next() {
		var id, email, dn, role string
		if rows.Scan(&id, &email, &dn, &role) == nil {
			members = append(members, map[string]any{"userId": id, "email": email, "displayName": dn, "role": role})
		}
	}
	model, _ := s.embedModel(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"id": c.OrgID, "name": name, "permissions": perms, "members": members,
		"canManageKnowledge": slices.Contains(perms, permKBManage), "knowledgeReady": model != ""})
}

// listTeamChats：GET /team/chats 本团队里“团队可见”的对话。
func (s *Server) listTeamChats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTeam(w, r); !ok {
		return
	}
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT ch.id, ch.title, ch.updated_at, ch.project_id, COALESCE(p.name,''), u.id, COALESCE(NULLIF(u.display_name,''), u.email)
		 FROM chats ch JOIN users u ON u.id=ch.user_id LEFT JOIN projects p ON p.id=ch.project_id
		 WHERE ch.org_id=$1 AND ch.team_shared AND NOT ch.archived AND NOT ch.is_temporary AND ($2='' OR ch.project_id::text=$2)
		 ORDER BY ch.updated_at DESC LIMIT 200`, c.OrgID, r.URL.Query().Get("projectId"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, title, pname, uid, author string
		var at any
		var pid *string
		if rows.Scan(&id, &title, &at, &pid, &pname, &uid, &author) == nil {
			out = append(out, map[string]any{"id": id, "title": title, "updatedAt": at, "projectId": pid, "projectName": pname,
				"authorId": uid, "author": author, "mine": uid == c.UserID})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// patchChatTeam 处理 PATCH /chats/{id} 里的团队字段。返回 false 表示已写出错误响应。
func (s *Server) patchChatTeam(w http.ResponseWriter, r *http.Request, shared *bool, kbIDs []string) bool {
	id, c, ctx := chi.URLParam(r, "id"), claimsOf(r), r.Context()
	a, ok := s.chatAccess(ctx, id, c)
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return false
	}
	if ((shared != nil && *shared) || len(kbIDs) > 0) && s.teamLocked(ctx, a.OrgID) {
		errTeamPlanRequired().write(w)
		return false
	}
	if kbIDs != nil {
		if !a.Owner {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "只有对话创建者可以调整知识库")
			return false
		}
		ids, msg := s.checkKBIDs(ctx, a.OrgID, kbIDs)
		if msg != "" || (len(ids) > 0 && !a.Team) {
			writeErr(w, http.StatusBadRequest, "kb.invalid", "知识库不存在或不属于当前团队")
			return false
		}
		if _, err := s.DB.Exec(ctx, `UPDATE chats SET kb_ids=$2::text[]::uuid[] WHERE id=$1`, id, ids); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return false
		}
	}
	if shared != nil {
		if !a.Team {
			writeErr(w, http.StatusBadRequest, "team.required", "只有团队里的对话可以设为团队可见")
			return false
		}
		if *shared && !s.canShareToOrg(ctx, c.UserID, a.OrgID) {
			writeErr(w, http.StatusForbidden, "org.share_restricted", "当前团队已限制仅管理员可以共享内容")
			return false
		}
		// 共享只能由本人开启；取消共享本人或管理员都可以
		if !a.Owner && (*shared || !a.Manage) {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "只有对话创建者可以修改共享状态")
			return false
		}
		tag, err := s.DB.Exec(ctx, `UPDATE chats SET team_shared=$2 WHERE id=$1 AND (NOT $2 OR (mode='chat' AND kind='chat' AND NOT is_temporary))`, id, *shared)
		if err != nil || tag.RowsAffected() == 0 {
			writeErr(w, http.StatusBadRequest, "chat.not_shareable", "编码会话、临时对话和项目主对话不能共享")
			return false
		}
		s.audit(r, "chat.team_share", "chat", id, map[string]any{"shared": *shared})
	}
	return true
}
