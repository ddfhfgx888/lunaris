// Team 版：成员、角色与邀请。
//
// 规则：没有人会在本人未同意时加入团队；席位在接受邀请时检查；只有所有者能授予、变更或移除所有者；
// 任何人都不能提升自己的角色，也不能授予超出自己权限的角色；团队始终至少有一位所有者。
package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/mailer"
)

// ---------- 角色权限 ----------

type memberRole struct {
	RoleID, Status string
	Perms          []string
}

func (m memberRole) owner() bool { return m.RoleID == roleOwner }

func memberRoleOf(ctx context.Context, q dbq, orgID, userID string) (m memberRole, ok bool) {
	ok = q.QueryRow(ctx, `SELECT m.role_id::text, m.status, r.permissions FROM org_members m JOIN roles r ON r.id=m.role_id WHERE m.org_id=$1 AND m.user_id=$2`,
		orgID, userID).Scan(&m.RoleID, &m.Status, &m.Perms) == nil
	return
}

func subsetOf(a, b []string) bool {
	return !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) })
}

var (
	errOwnerOnly  = terr(http.StatusForbidden, "member.owner_only", "只有所有者可以授予、变更或移除所有者")
	errRoleBeyond = terr(http.StatusForbidden, "role.beyond_own", "不能授予或修改超出自己权限的角色")
	errLastOwner  = terr(http.StatusConflict, "member.last_owner", "组织至少需要一位所有者")
	errNoMember   = terr(http.StatusNotFound, "member.not_found", "成员或角色不存在")
	errForbidden  = terr(http.StatusForbidden, "auth.forbidden", "没有权限执行此操作")
)

// canGrantRole：caller 能不能把 roleID 授予别人。
func canGrantRole(ctx context.Context, q dbq, orgID, roleID string, caller memberRole) *teamErr {
	var perms []string
	if !uuidRe.MatchString(roleID) || q.QueryRow(ctx, `SELECT permissions FROM roles WHERE id=$1 AND (org_id IS NULL OR org_id=$2)`, roleID, orgID).Scan(&perms) != nil {
		return terr(http.StatusBadRequest, "role.not_found", "角色不存在")
	}
	if caller.owner() {
		return nil
	}
	if roleID == roleOwner {
		return errOwnerOnly
	}
	if !subsetOf(perms, caller.Perms) {
		return errRoleBeyond
	}
	return nil
}

// roleEditDenied：角色的权限必须都在调用者自己的权限之内（新建、修改自定义角色时用）。
func (s *Server) roleEditDenied(w http.ResponseWriter, r *http.Request, perms []string) bool {
	c := claimsOf(r)
	me, ok := memberRoleOf(r.Context(), s.DB, c.OrgID, c.UserID)
	if !ok || (!me.owner() && !subsetOf(perms, me.Perms)) {
		errRoleBeyond.write(w)
		return true
	}
	return false
}

func otherOwners(ctx context.Context, q dbq, orgID, userID string) (n int) {
	_ = q.QueryRow(ctx, `SELECT count(*) FROM org_members WHERE org_id=$1 AND user_id<>$2 AND role_id=$3::uuid AND status='active'`, orgID, userID, roleOwner).Scan(&n)
	return
}

// lockOrg 锁住组织行（含个人空间），返回类型。
func lockOrg(ctx context.Context, tx pgx.Tx, orgID string) (typ string, te *teamErr) {
	if !uuidRe.MatchString(orgID) || tx.QueryRow(ctx, `SELECT type FROM organizations WHERE id=$1 FOR NO KEY UPDATE`, orgID).Scan(&typ) != nil {
		return "", terr(http.StatusNotFound, "org.not_found", "组织不存在")
	}
	return typ, nil
}

// orgTx 在锁住组织行的事务里执行 fn；fn 返回错误时回滚并写响应。返回 false 表示已写出错误。
func (s *Server) orgTx(w http.ResponseWriter, ctx context.Context, orgID string, fn func(tx pgx.Tx, typ string) *teamErr) bool {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		errTeamInternal.write(w)
		return false
	}
	defer tx.Rollback(ctx)
	typ, te := lockOrg(ctx, tx, orgID)
	if te == nil {
		te = fn(tx, typ)
	}
	if te == nil && tx.Commit(ctx) != nil {
		te = errTeamInternal
	}
	if te != nil {
		te.write(w)
		return false
	}
	return true
}

// ---------- 修改、移除、退出、移交 ----------

func (s *Server) consolePatchMember(w http.ResponseWriter, r *http.Request) {
	uid, c, ctx := chi.URLParam(r, "userId"), claimsOf(r), r.Context()
	var in struct {
		RoleID  *string `json:"roleId"`
		Status  *string `json:"status"`
		Confirm bool    `json:"confirm"` // 授予所有者时必须为 true
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Status != nil && *in.Status != "active" && *in.Status != "disabled" {
		writeErr(w, http.StatusBadRequest, "member.invalid", "状态无效")
		return
	}
	off := s.billingCfg(ctx).Disabled
	if !s.orgTx(w, ctx, c.OrgID, func(tx pgx.Tx, typ string) *teamErr {
		if typ != "team" {
			return terr(http.StatusBadRequest, "team.required", "个人空间不能添加成员，请先创建一个团队")
		}
		me, ok := memberRoleOf(ctx, tx, c.OrgID, c.UserID)
		if !ok || me.Status != "active" || !slices.Contains(me.Perms, "member:write") { // 加锁后重新确认
			return errForbidden
		}
		target, ok := memberRoleOf(ctx, tx, c.OrgID, uid)
		if !ok {
			return errNoMember
		}
		newRole := target.RoleID
		if in.RoleID != nil {
			newRole = *in.RoleID
		}
		status := target.Status
		if in.Status != nil {
			status = *in.Status
		}
		if !me.owner() {
			if target.owner() || newRole == roleOwner {
				return errOwnerOnly
			}
			if newRole != target.RoleID && uid == c.UserID {
				return terr(http.StatusForbidden, "member.self_role", "不能修改自己的角色")
			}
			if uid != c.UserID && !subsetOf(target.Perms, me.Perms) {
				return errRoleBeyond
			}
		}
		if newRole != target.RoleID {
			if te := canGrantRole(ctx, tx, c.OrgID, newRole, me); te != nil {
				return te
			}
			if newRole == roleOwner && !in.Confirm {
				return terr(http.StatusBadRequest, "member.confirm_required", "授予所有者需要再次确认：对方将可以管理账单、移除成员和解散团队")
			}
		}
		if target.owner() && target.Status == "active" && (newRole != roleOwner || status != "active") && otherOwners(ctx, tx, c.OrgID, uid) == 0 {
			return errLastOwner
		}
		if target.Status != "active" && status == "active" { // 恢复成员同样要占席位
			if te := s.takeSeat(ctx, tx, c.OrgID, off); te != nil {
				return te
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE org_members SET role_id=$3, status=$4 WHERE org_id=$1 AND user_id=$2`, c.OrgID, uid, newRole, status); err != nil {
			return errTeamInternal
		}
		return nil
	}) {
		return
	}
	s.audit(r, "member.update", "user", uid, in)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) consoleRemoveMember(w http.ResponseWriter, r *http.Request) {
	uid, c, ctx := chi.URLParam(r, "userId"), claimsOf(r), r.Context()
	if !s.orgTx(w, ctx, c.OrgID, func(tx pgx.Tx, _ string) *teamErr {
		me, ok := memberRoleOf(ctx, tx, c.OrgID, c.UserID)
		if !ok || me.Status != "active" || !slices.Contains(me.Perms, "member:write") {
			return errForbidden
		}
		target, ok := memberRoleOf(ctx, tx, c.OrgID, uid)
		if !ok {
			return errNoMember
		}
		if !me.owner() {
			if target.owner() {
				return errOwnerOnly
			}
			if !subsetOf(target.Perms, me.Perms) {
				return errRoleBeyond
			}
		}
		if target.owner() && target.Status == "active" && otherOwners(ctx, tx, c.OrgID, uid) == 0 {
			return errLastOwner
		}
		return dropMember(ctx, tx, c.OrgID, uid)
	}) {
		return
	}
	s.audit(r, "member.remove", "user", uid, nil)
	w.WriteHeader(http.StatusNoContent)
}

func dropMember(ctx context.Context, tx pgx.Tx, orgID, uid string) *teamErr {
	if _, err := tx.Exec(ctx, `DELETE FROM org_members WHERE org_id=$1 AND user_id=$2`, orgID, uid); err != nil {
		return errTeamInternal
	}
	return nil
}

// POST /orgs/{id}/leave：主动退出。被误加进别人个人空间的人也能退出；个人空间的主人不能退出自己的空间。
func (s *Server) leaveOrg(w http.ResponseWriter, r *http.Request) {
	c, ctx, orgID := claimsOf(r), r.Context(), chi.URLParam(r, "id")
	if !s.orgTx(w, ctx, orgID, func(tx pgx.Tx, typ string) *teamErr {
		me, ok := memberRoleOf(ctx, tx, orgID, c.UserID)
		switch {
		case !ok:
			return terr(http.StatusNotFound, "org.not_member", "你不属于该组织")
		case typ != "team" && me.owner():
			return terr(http.StatusBadRequest, "org.personal", "个人空间无法退出")
		case me.owner() && me.Status == "active" && otherOwners(ctx, tx, orgID, c.UserID) == 0:
			return terr(http.StatusConflict, "member.last_owner", "你是该组织的唯一所有者，请先移交所有者身份或解散组织")
		}
		return dropMember(ctx, tx, orgID, c.UserID)
	}) {
		return
	}
	fallback := s.personalOrgID(ctx, c.UserID)
	if fallback != "" {
		_, _ = s.DB.Exec(ctx, `UPDATE users SET last_org_id=$2 WHERE id=$1 AND last_org_id=$3`, c.UserID, fallback, orgID)
	}
	s.audit(r, "member.leave", "org", orgID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"left": true, "fallbackOrgId": fallback})
}

// POST /console/org/transfer-owner：所有者把团队移交给另一位成员，须带 confirm:true。
func (s *Server) consoleTransferOwner(w http.ResponseWriter, r *http.Request) {
	c, ctx := claimsOf(r), r.Context()
	var in struct {
		TargetUserID string `json:"targetUserId"`
		DemoteSelf   *bool  `json:"demoteSelf"`
		Confirm      bool   `json:"confirm"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.TargetUserID = strings.TrimSpace(in.TargetUserID)
	demote := in.DemoteSelf == nil || *in.DemoteSelf
	if !s.orgTx(w, ctx, c.OrgID, func(tx pgx.Tx, typ string) *teamErr {
		if typ != "team" {
			return terr(http.StatusBadRequest, "org.personal", "个人空间不支持移交所有权")
		}
		if me, ok := memberRoleOf(ctx, tx, c.OrgID, c.UserID); !ok || !me.owner() || me.Status != "active" {
			return terr(http.StatusForbidden, "auth.forbidden", "只有组织所有者可以移交所有权")
		}
		if in.TargetUserID == "" {
			return terr(http.StatusBadRequest, "member.invalid", "请选择要移交的目标成员")
		}
		if in.TargetUserID == c.UserID {
			return terr(http.StatusBadRequest, "member.invalid", "不能移交给自己")
		}
		if t, ok := memberRoleOf(ctx, tx, c.OrgID, in.TargetUserID); !ok || t.Status != "active" {
			return terr(http.StatusNotFound, "member.not_found", "目标成员不存在或未启用")
		}
		if !in.Confirm {
			return terr(http.StatusBadRequest, "member.confirm_required", "移交所有者需要再次确认：移交后你将不能管理账单或解散团队")
		}
		if _, err := tx.Exec(ctx, `UPDATE org_members SET role_id=$3::uuid WHERE org_id=$1 AND user_id=$2`, c.OrgID, in.TargetUserID, roleOwner); err != nil {
			return errTeamInternal
		}
		if demote {
			if _, err := tx.Exec(ctx, `UPDATE org_members SET role_id=$3::uuid WHERE org_id=$1 AND user_id=$2`, c.OrgID, c.UserID, roleAdmin); err != nil {
				return errTeamInternal
			}
		}
		return nil
	}) {
		return
	}
	s.audit(r, "org.transfer_owner", "user", in.TargetUserID, map[string]any{"demoteSelf": demote})
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 邀请 ----------

const invitePendingSQL = `i.expires_at>now() AND i.declined_at IS NULL AND (i.max_uses=0 OR i.use_count<i.max_uses) AND (i.max_uses<>1 OR i.used_at IS NULL)`

var errTeamInvite = terr(http.StatusBadRequest, "invite.invalid", "邀请链接无效、已过期、次数已用尽或邮箱不匹配")

// inviteByToken 找出令牌对应的可用邀请（只读，不加锁；真正使用时由 useInvite 重新确认）。
func inviteByToken(ctx context.Context, q dbq, token, email string) (id, orgID string, ok bool) {
	ok = q.QueryRow(ctx, `SELECT i.id::text, i.org_id::text FROM invitations i JOIN organizations o ON o.id=i.org_id AND o.status='active' AND o.type='team'
		WHERE i.token_hash=$1 AND `+invitePendingSQL+` AND (i.email IS NULL OR lower(i.email)=lower($2))`, auth.HashToken(normalizeInviteToken(token)), email).Scan(&id, &orgID) == nil
	return
}

// useInvite 用一次邀请加入团队：锁团队 → 锁邀请并重新确认 → 占席位 → 计数。注册与已有账号共用，
// 因此并发使用同一个链接时每人恰好计一次，也不会超过次数上限。已经是成员的人再点链接不计次数。
func (s *Server) useInvite(ctx context.Context, tx pgx.Tx, inviteID, orgID, userID, email string, billingOff bool) (joined bool, te *teamErr) {
	if te := lockTeam(ctx, tx, orgID); te != nil {
		if te.Code == "team.required" || te.Code == "org.not_found" {
			return false, errTeamInvite
		}
		return false, te
	}
	var roleID string
	var addressed bool
	err := tx.QueryRow(ctx, `SELECT i.role_id::text, i.email IS NOT NULL FROM invitations i WHERE i.id=$1 AND i.org_id=$2 AND `+invitePendingSQL+`
		AND (i.email IS NULL OR lower(i.email)=lower($3)) FOR UPDATE`, inviteID, orgID, email).Scan(&roleID, &addressed)
	if err == pgx.ErrNoRows {
		return false, errTeamInvite
	}
	if err != nil {
		return false, errTeamInternal
	}
	if joined, te = s.joinTeam(ctx, tx, orgID, userID, roleID, addressed, billingOff); te != nil {
		return false, te
	}
	if joined || addressed {
		if _, err := tx.Exec(ctx, `UPDATE invitations SET use_count=use_count+1, used_at=CASE WHEN max_uses>0 AND use_count+1>=max_uses THEN now() ELSE used_at END WHERE id=$1`, inviteID); err != nil {
			return false, errTeamInternal
		}
	}
	return joined, nil
}

func (s *Server) acceptWith(w http.ResponseWriter, r *http.Request, inviteID, orgID, email string) {
	c, ctx := claimsOf(r), r.Context()
	off := s.billingCfg(ctx).Disabled
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer tx.Rollback(ctx)
	joined, te := s.useInvite(ctx, tx, inviteID, orgID, c.UserID, email, off)
	if te == nil && tx.Commit(ctx) != nil {
		te = errTeamInternal
	}
	if te != nil {
		te.write(w)
		return
	}
	if joined {
		s.auditAs(ctx, c.UserID, orgID, "member.join", "invitation", inviteID, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"orgId": orgID, "joined": joined})
}

// POST /invitations/accept {token}
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &in) {
		return
	}
	if normalizeInviteToken(in.Token) == "" {
		writeErr(w, http.StatusBadRequest, "invite.invalid", "请填写邀请链接或邀请令牌")
		return
	}
	var email string
	_ = s.DB.QueryRow(r.Context(), `SELECT email FROM users WHERE id=$1`, claimsOf(r).UserID).Scan(&email)
	id, orgID, ok := inviteByToken(r.Context(), s.DB, in.Token, email)
	if !ok {
		errTeamInvite.write(w)
		return
	}
	s.acceptWith(w, r, id, orgID, email)
}

// POST /invitations/preview {token}：接受前先看是哪个团队、谁邀请、什么角色。
func (s *Server) previewInvite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, uid := r.Context(), claimsOf(r).UserID
	var email string
	_ = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email)
	id, _, ok := inviteByToken(ctx, s.DB, in.Token, email)
	if !ok {
		errTeamInvite.write(w)
		return
	}
	list := s.inviteCards(ctx, uid, `i.id=$2::uuid`, id)
	if len(list) == 0 {
		errTeamInvite.write(w)
		return
	}
	writeJSON(w, http.StatusOK, list[0])
}

func (s *Server) inviteCards(ctx context.Context, uid, cond string, arg any) []map[string]any {
	out := []map[string]any{}
	rows, err := s.DB.Query(ctx,
		`SELECT i.id::text, o.id::text, o.name, o.icon, o.description, r.name, COALESCE(NULLIF(u.display_name,''), u.email, ''), i.expires_at, i.created_at,
		   (SELECT count(*) FROM org_members m WHERE m.org_id=o.id AND m.status='active'),
		   EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=o.id AND m.user_id=$1 AND m.status='active'),
		   (SELECT me.email_verified_at IS NOT NULL OR me.created_at < i.created_at FROM users me WHERE me.id=$1)
		 FROM invitations i JOIN organizations o ON o.id=i.org_id AND o.status='active' AND o.type='team' JOIN roles r ON r.id=i.role_id LEFT JOIN users u ON u.id=i.created_by
		 WHERE `+invitePendingSQL+` AND `+cond+` ORDER BY i.created_at DESC LIMIT 50`, uid, arg)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, org, name, icon, desc, role, by string
		var exp, at time.Time
		var members int
		var member, trusted bool
		if rows.Scan(&id, &org, &name, &icon, &desc, &role, &by, &exp, &at, &members, &member, &trusted) == nil {
			out = append(out, map[string]any{"id": id, "orgId": org, "orgName": name, "icon": icon, "description": desc, "role": role, "invitedBy": by,
				"expiresAt": exp, "createdAt": at, "memberCount": members, "alreadyMember": member, "linkRequired": !trusted})
		}
	}
	return out
}

// GET /me/invitations：发给本人邮箱、尚未处理的团队邀请。
func (s *Server) myInvitations(w http.ResponseWriter, r *http.Request) {
	var email string
	_ = s.DB.QueryRow(r.Context(), `SELECT email FROM users WHERE id=$1`, claimsOf(r).UserID).Scan(&email)
	writeJSON(w, http.StatusOK, map[string]any{"data": s.inviteCards(r.Context(), claimsOf(r).UserID, `lower(i.email)=lower($2)`, email)})
}

// myInvite 找出发给本人的一条待处理邀请。不经链接接受时要求邮箱已验证，或账号早于邀请：
// 否则别人可以抢先用这个邮箱注册，把邀请冒领走。
func (s *Server) ownInvite(w http.ResponseWriter, r *http.Request) (id, orgID, email string, ok bool) {
	ctx, uid := r.Context(), claimsOf(r).UserID
	id = chi.URLParam(r, "id")
	var trusted bool
	if !uuidRe.MatchString(id) || s.DB.QueryRow(ctx, `SELECT i.org_id::text, u.email, u.email_verified_at IS NOT NULL OR u.created_at < i.created_at
		FROM invitations i JOIN users u ON u.id=$2 AND lower(u.email)=lower(i.email) WHERE i.id=$1 AND `+invitePendingSQL, id, uid).Scan(&orgID, &email, &trusted) != nil {
		writeErr(w, http.StatusNotFound, "invite.not_found", "邀请不存在、已过期或已处理")
		return
	}
	if !trusted {
		writeErr(w, http.StatusForbidden, "invite.link_required", "请先验证邮箱，或打开邀请邮件里的链接来接受")
		return
	}
	return id, orgID, email, true
}

func (s *Server) acceptMyInvite(w http.ResponseWriter, r *http.Request) {
	if id, orgID, email, ok := s.ownInvite(w, r); ok {
		s.acceptWith(w, r, id, orgID, email)
	}
}

func (s *Server) declineMyInvite(w http.ResponseWriter, r *http.Request) {
	id, orgID, _, ok := s.ownInvite(w, r)
	if !ok {
		return
	}
	_, _ = s.DB.Exec(r.Context(), `UPDATE invitations SET declined_at=now() WHERE id=$1 AND used_at IS NULL`, id)
	s.auditAs(r.Context(), claimsOf(r).UserID, orgID, "invite.decline", "invitation", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

type inviteOut struct {
	ID, Email, RoleID, Link, Token string
	Sent                           bool
}

func (o inviteOut) json() map[string]any {
	return map[string]any{"status": "invited", "id": o.ID, "invitationId": o.ID, "email": o.Email, "roleId": o.RoleID,
		"token": o.Token, "path": "/?invite=" + o.Token, "link": o.Link, "emailSent": o.Sent, "maxUses": 1}
}

// inviteEmail 给一个邮箱发邀请。同一团队对同一邮箱只保留一条待处理邀请：重复邀请会换新链接并重新计时。
func (s *Server) inviteEmail(w http.ResponseWriter, r *http.Request, email, roleID, note string, days int) (*inviteOut, bool) {
	c, ctx := claimsOf(r), r.Context()
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "member.invalid", "邮箱格式不正确")
		return nil, false
	}
	plain, hash := auth.NewRefreshToken()
	out := &inviteOut{Email: email, RoleID: roleID, Token: plain, Link: s.publicOrigin(r) + "/?invite=" + plain}
	var team, inviter string
	if !s.orgTx(w, ctx, c.OrgID, func(tx pgx.Tx, _ string) *teamErr {
		var member bool
		_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=$1 AND lower(u.email)=$2 AND m.status='active')`, c.OrgID, email).Scan(&member)
		if member {
			return terr(http.StatusConflict, "member.exists", "该用户已在组织中")
		}
		err := tx.QueryRow(ctx, `UPDATE invitations i SET token_hash=$3, role_id=$4, created_by=$5, expires_at=now()+make_interval(days=>$6), note=$7, created_at=now()
			WHERE i.id=(SELECT i.id FROM invitations i WHERE i.org_id=$1 AND lower(i.email)=$2 AND `+invitePendingSQL+` ORDER BY i.created_at DESC LIMIT 1) RETURNING i.id::text`,
			c.OrgID, email, hash, roleID, c.UserID, days, note).Scan(&out.ID)
		if err == pgx.ErrNoRows {
			err = tx.QueryRow(ctx, `INSERT INTO invitations (org_id,email,token_hash,role_id,created_by,expires_at,max_uses,note) VALUES ($1,$2,$3,$4,$5,now()+make_interval(days=>$6),1,$7) RETURNING id::text`,
				c.OrgID, email, hash, roleID, c.UserID, days, note).Scan(&out.ID)
		}
		if err != nil {
			return errTeamInternal
		}
		_ = tx.QueryRow(ctx, `SELECT o.name, (SELECT COALESCE(NULLIF(display_name,''), email) FROM users WHERE id=$2) FROM organizations o WHERE o.id=$1`, c.OrgID, c.UserID).Scan(&team, &inviter)
		return nil
	}) {
		return nil, false
	}
	if s.emailEnabled(ctx) {
		out.Sent = true
		s.enqueueMail("team_invite", teamInviteMail(s.brandName(ctx), email, team, inviter, out.Link, days))
	}
	return out, true
}

func teamInviteMail(brand, to, team, inviter, link string, days int) mailer.Message {
	d := itoa(days)
	return mailer.Message{To: to, Subject: inviter + " 邀请你加入 " + team + " · " + brand,
		Text: inviter + " 邀请你加入 " + brand + " 上的团队“" + team + "”。\n\n打开链接并确认后才会加入：\n" + link + "\n\n链接 " + d + " 天内有效。如果你不认识对方，忽略本邮件即可。\n— " + brand,
		HTML: mailHTML(brand, "邀请你加入团队", `<p>`+htmlEsc(inviter)+` 邀请你加入团队“`+htmlEsc(team)+`”。</p><p><a href="`+htmlEsc(link)+
			`" style="display:inline-block;padding:10px 18px;border-radius:8px;background:#c96442;color:#fff;text-decoration:none">查看邀请</a></p><p>确认后才会加入。链接 `+d+` 天内有效；如果你不认识对方，忽略本邮件即可。</p>`)}
}

// inviteRole 取邀请要授予的角色并检查权限。
func (s *Server) inviteRole(ctx context.Context, orgID, userID, roleID string) (string, *teamErr) {
	roleID = strings.TrimSpace(roleID)
	explicit := roleID != ""
	if !explicit {
		_, pol := s.loadOrgPolicy(ctx, orgID)
		roleID = cmpOr(pol.DefaultInviteRoleID, roleMember)
	}
	if roleID == roleOwner {
		return "", terr(http.StatusBadRequest, "invite.invalid", "不能通过邀请授予所有者角色")
	}
	me, _ := memberRoleOf(ctx, s.DB, orgID, userID)
	if te := canGrantRole(ctx, s.DB, orgID, roleID, me); te != nil {
		if !explicit && te == errRoleBeyond { // 团队默认角色超出本人权限：退回普通成员
			return roleMember, nil
		}
		return "", te
	}
	return roleID, nil
}

// POST /console/members {email, roleId}：按邮箱邀请。对方确认后才会加入。
func (s *Server) consoleAddMember(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	var in struct {
		Email  string `json:"email"`
		RoleID string `json:"roleId"`
	}
	if !decode(w, r, &in) {
		return
	}
	email := normEmail(in.Email)
	if email == "" {
		writeErr(w, http.StatusBadRequest, "member.invalid", "请填写成员邮箱")
		return
	}
	roleID, te := s.inviteRole(r.Context(), c.OrgID, c.UserID, in.RoleID)
	if te != nil {
		te.write(w)
		return
	}
	out, ok := s.inviteEmail(w, r, email, roleID, "", 7)
	if !ok {
		return
	}
	s.audit(r, "invite.create", "invitation", out.ID, map[string]any{"email": email, "roleId": roleID})
	writeJSON(w, http.StatusCreated, out.json())
}

// POST /console/invitations/{id}/resend：给指定邮箱的邀请换新链接并重新发信；旧链接随即失效。
func (s *Server) consoleResendInvitation(w http.ResponseWriter, r *http.Request) {
	c, ctx, id := claimsOf(r), r.Context(), chi.URLParam(r, "id")
	var email, roleID, note string
	if !uuidRe.MatchString(id) || s.DB.QueryRow(ctx, `SELECT COALESCE(i.email,''), i.role_id::text, i.note FROM invitations i WHERE i.id=$1 AND i.org_id=$2 AND i.used_at IS NULL`, id, c.OrgID).
		Scan(&email, &roleID, &note) != nil {
		writeErr(w, http.StatusNotFound, "invite.not_found", "邀请不存在、已过期或已处理")
		return
	}
	if email == "" {
		writeErr(w, http.StatusBadRequest, "invite.invalid", "公开链接不能重新发送，请新建一个")
		return
	}
	roleID, te := s.inviteRole(ctx, c.OrgID, c.UserID, roleID)
	if te != nil {
		te.write(w)
		return
	}
	// 已过期或被拒绝的旧邀请由新的一条代替
	_, _ = s.DB.Exec(ctx, `DELETE FROM invitations i WHERE i.id=$1 AND i.org_id=$2 AND NOT (`+invitePendingSQL+`)`, id, c.OrgID)
	out, ok := s.inviteEmail(w, r, strings.ToLower(email), roleID, note, 7)
	if !ok {
		return
	}
	s.audit(r, "invite.resend", "invitation", out.ID, map[string]any{"email": email})
	writeJSON(w, http.StatusOK, out.json())
}

// teamAccessOK：API Key 与代理令牌所属的空间仍然可用（团队里要求仍是成员）。
func (s *Server) teamAccessOK(ctx context.Context, uid, orgID string) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE((SELECT o.type<>'team' OR (o.status='active' AND EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=o.id AND m.user_id=$1 AND m.status='active'))
		FROM organizations o WHERE o.id=$2), false)`, uid, orgID).Scan(&ok)
	return ok
}
