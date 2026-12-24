package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

const maxAvatarSize = 5 << 20

// patchMe：修改显示名与头像。avatarFileId 为 null 或空串表示清除头像。
func (s *Server) patchMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DisplayName  *string         `json:"displayName"`
		AvatarFileID json.RawMessage `json:"avatarFileId"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	if in.DisplayName != nil {
		n := strings.TrimSpace(*in.DisplayName)
		if l := utf8.RuneCountInString(n); l < 1 || l > 40 {
			writeErr(w, http.StatusBadRequest, "profile.invalid", "显示名需为 1 到 40 个字")
			return
		}
		in.DisplayName = &n
	}
	setAvatar, avatar, avatarData := false, (*string)(nil), []byte(nil)
	if in.AvatarFileID != nil {
		setAvatar = true
		var v *string
		if json.Unmarshal(in.AvatarFileID, &v) != nil {
			writeErr(w, http.StatusBadRequest, "profile.invalid", "avatarFileId 必须是文件 ID 或 null")
			return
		}
		if v != nil && *v != "" {
			var mime string
			var size int
			if s.DB.QueryRow(ctx, `SELECT mime, size, data FROM files WHERE id::text=$1 AND owner_id=$2 AND project_id IS NULL`, *v, c.UserID).Scan(&mime, &size, &avatarData) != nil {
				writeErr(w, http.StatusBadRequest, "profile.invalid_avatar", "头像文件不存在，请先用 POST /files 上传自己的图片")
				return
			}
			if !strings.HasPrefix(mime, "image/") || mime == "image/svg+xml" || size > maxAvatarSize {
				writeErr(w, http.StatusBadRequest, "profile.invalid_avatar", "头像必须是不超过 5MB 的图片（不支持 SVG）")
				return
			}
			if _, _, err := processAvatar(avatarData); err != nil {
				avatarErr(w, err)
				return
			}
			avatar = v
		}
	}
	if in.DisplayName == nil && !setAvatar {
		writeErr(w, http.StatusBadRequest, "request.invalid", "没有要修改的内容")
		return
	}
	_, err := s.DB.Exec(ctx,
		`UPDATE users SET display_name=COALESCE($2,display_name), avatar_file_id=CASE WHEN $3 THEN $4::uuid ELSE avatar_file_id END WHERE id=$1`,
		c.UserID, in.DisplayName, setAvatar, avatar)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if setAvatar { // 与 POST /me/avatar 共用存储：设置时转换为重编码头像（新的公开地址），清除时一并删除
		if avatar != nil {
			if _, err := s.storeAvatar(ctx, c.UserID, avatarData, avatar); err != nil {
				avatarErr(w, err)
				return
			}
		} else {
			_, _ = s.DB.Exec(ctx, `DELETE FROM user_avatars WHERE user_id=$1`, c.UserID)
		}
	}
	var name *string
	_ = s.DB.QueryRow(ctx, `SELECT display_name FROM users WHERE id=$1`, c.UserID).Scan(&name)
	writeJSON(w, http.StatusOK, map[string]any{"displayName": name, "avatarUrl": s.avatarURLOf(ctx, c.UserID)})
}

// deleteMe：验证密码后删除账号及其全部数据（个人组织一并删除）。
func (s *Server) deleteMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	key := "del:" + c.UserID
	if s.redeemFails.locked(key) {
		writeErr(w, http.StatusTooManyRequests, "account.locked", "密码错误次数过多，请 15 分钟后再试")
		return
	}
	var hash, role string
	if s.DB.QueryRow(ctx, `SELECT password_hash, platform_role FROM users WHERE id=$1`, c.UserID).Scan(&hash, &role) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	if !auth.VerifyPassword(in.Password, hash) {
		s.redeemFails.fail(key)
		writeErr(w, http.StatusForbidden, "account.wrong_password", "密码不正确")
		return
	}
	if role == "admin" {
		var others int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE platform_role='admin' AND status='active' AND id<>$1`, c.UserID).Scan(&others)
		if others == 0 {
			writeErr(w, http.StatusConflict, "account.last_admin", "你是平台唯一的管理员，不能删除账号；请先指定另一位管理员")
			return
		}
	}
	// 团队组织里还有其他成员、且没有别的所有者：必须先转让所有权或移除成员
	var blocked bool
	_ = s.DB.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM org_members m JOIN organizations o ON o.id=m.org_id
		   WHERE m.user_id=$1 AND m.role_id=$2 AND o.type='team'
		     AND EXISTS(SELECT 1 FROM org_members x WHERE x.org_id=m.org_id AND x.user_id<>$1)
		     AND NOT EXISTS(SELECT 1 FROM org_members y WHERE y.org_id=m.org_id AND y.user_id<>$1 AND y.role_id=$2))`,
		c.UserID, roleOwner).Scan(&blocked)
	if blocked {
		writeErr(w, http.StatusConflict, "account.owns_org", "你是某个团队组织的唯一所有者，请先转让所有权或移除成员后再删除账号")
		return
	}

	// 先回收云端沙箱（尽力而为），再删库
	if rows, err := s.DB.Query(ctx, `SELECT id FROM sandboxes WHERE user_id=$1 AND status<>'removed'`, c.UserID); err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			_ = s.removeSandbox(ctx, id)
		}
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	// 个人组织，以及只剩该用户一个成员的组织
	if _, err := tx.Exec(ctx,
		`DELETE FROM organizations o WHERE EXISTS(SELECT 1 FROM org_members m WHERE m.org_id=o.id AND m.user_id=$1)
		   AND (o.slug='u-'||$1::text OR NOT EXISTS(SELECT 1 FROM org_members x WHERE x.org_id=o.id AND x.user_id<>$1))`, c.UserID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	_, _ = tx.Exec(ctx, `UPDATE audit_logs SET actor_id=NULL WHERE actor_id=$1`, c.UserID)
	if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, c.UserID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	_, _ = tx.Exec(ctx, `INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail,ip) VALUES (NULL,'account.delete','user',$1,'{}',$2)`, c.UserID, r.RemoteAddr)
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.cutUser(c.UserID, "账号已删除")
	w.WriteHeader(http.StatusNoContent)
}

// deleteAllChats：一键删除当前组织内我的对话。keepPinned=true 保留置顶；mode 默认 chat，可选 code / all。
func (s *Server) deleteAllChats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("mode")
	if mode == "" {
		mode = "chat"
	}
	if mode != "chat" && mode != "code" && mode != "all" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "mode 只能是 chat、code 或 all")
		return
	}
	keep := q.Get("keepPinned") == "true" || q.Get("keepPinned") == "1"
	c := claimsOf(r)
	tag, err := s.DB.Exec(r.Context(),
		`DELETE FROM chats WHERE user_id=$1 AND org_id=$2 AND kind='chat' AND ($3='all' OR mode=$3) AND NOT ($4 AND pinned)`, c.UserID, c.OrgID, mode, keep)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "chat.clear", "user", c.UserID, map[string]any{"mode": mode, "keepPinned": keep, "deleted": tag.RowsAffected()})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": tag.RowsAffected()})
}

// clearMemories：清空我的全部记忆。
func (s *Server) clearMemories(w http.ResponseWriter, r *http.Request) {
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM memories WHERE user_id=$1`, claimsOf(r).UserID)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 账单与用量 ----------

func (s *Server) billingHistory(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var cursor *int64
	if cs := r.URL.Query().Get("cursor"); cs != "" {
		n, err := strconv.ParseInt(cs, 10, 64)
		if err != nil || n <= 0 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "cursor 无效")
			return
		}
		cursor = &n
	}
	rows, err := s.DB.Query(ctx,
		`SELECT id, delta, balance_after, delta_micro, balance_after_micro, reason, COALESCE(ref_type,''), COALESCE(ref_id,''), created_at FROM credit_ledger
		 WHERE user_id=$1 AND ($2::bigint IS NULL OR id<$2) ORDER BY id DESC LIMIT $3`, c.UserID, cursor, limit+1)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	ledger := []map[string]any{}
	var lastID int64
	more := false
	for rows.Next() {
		var id, delta, after, deltaM, afterM int64
		var reason, rt, rid string
		var at time.Time
		if rows.Scan(&id, &delta, &after, &deltaM, &afterM, &reason, &rt, &rid, &at) != nil {
			continue
		}
		if len(ledger) == limit {
			more = true
			break
		}
		lastID = id
		ledger = append(ledger, map[string]any{"id": id, "delta": delta, "balanceAfter": after, "amount": amtOf(deltaM), "balanceAfterAmount": amtOf(afterM), "reason": reason, "refType": rt, "refId": rid, "createdAt": at})
	}
	rows.Close()
	res := map[string]any{"ledger": ledger, "nextCursor": nil, "balance": s.balance(ctx, c.UserID),
		"balanceAmount": amtOf(s.balanceMicro(ctx, c.UserID)), "extraCreditsAmount": amtOf(s.balanceMicro(ctx, c.UserID)), "currency": s.currencyOf(ctx)}
	if more {
		res["nextCursor"] = strconv.FormatInt(lastID, 10)
	}
	reds := []map[string]any{}
	if cursor == nil { // 兑换记录只随第一页返回
		bc := s.billingCfg(ctx)
		rr, err := s.DB.Query(ctx,
			`SELECT r.redeemed_at, c.code_prefix, b.name, b.type, b.amount_micro, b.plan_days, COALESCE(p.name,'')
			 FROM redemptions r JOIN redeem_codes c ON c.id=r.code_id JOIN redeem_batches b ON b.id=c.batch_id LEFT JOIN plans p ON p.id=b.plan_id
			 WHERE r.user_id=$1 ORDER BY r.redeemed_at DESC LIMIT 100`, c.UserID)
		if err == nil {
			defer rr.Close()
			for rr.Next() {
				var at time.Time
				var prefix, name, typ, plan string
				var amountM int64
				var days int
				if rr.Scan(&at, &prefix, &name, &typ, &amountM, &days, &plan) == nil {
					e := map[string]any{"redeemedAt": at, "codePrefix": prefix, "batchName": name, "type": typ}
					if typ == "credits" {
						e["credits"], e["amount"] = bc.credits(amountM), amtOf(amountM)
					} else {
						e["plan"], e["planDays"] = plan, days
					}
					reds = append(reds, e)
				}
			}
		}
	}
	res["redemptions"] = reds
	writeJSON(w, http.StatusOK, res)
}

type usageBucket struct {
	Model                                        string
	Credits, InputTokens, OutputTokens, Requests int64
	CachedTokens, CostMicro                      int64
}

func (b usageBucket) json(withModel bool) map[string]any {
	m := map[string]any{"credits": b.Credits, "inputTokens": b.InputTokens, "outputTokens": b.OutputTokens, "requests": b.Requests,
		"cachedInputTokens": b.CachedTokens, "costAmount": amtOf(b.CostMicro)}
	if withModel {
		m["model"] = b.Model
	}
	return m
}

func (b *usageBucket) add(o usageBucket) {
	b.Credits += o.Credits
	b.InputTokens += o.InputTokens
	b.OutputTokens += o.OutputTokens
	b.Requests += o.Requests
	b.CachedTokens += o.CachedTokens
	b.CostMicro += o.CostMicro
}

// usageSummary：最近 N 天按天、按模型的用量。
func (s *Server) usageSummary(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "days 需在 1 到 365 之间")
			return
		}
		days = n
	}
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "tz 不是有效的 IANA 时区")
		return
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from := today.AddDate(0, 0, -(days - 1))
	rows, err := s.DB.Query(r.Context(),
		`SELECT (created_at AT TIME ZONE $3)::date::text, model_slug, COALESCE(sum(credits),0)::bigint, COALESCE(sum(input_tokens),0)::bigint,
		        COALESCE(sum(output_tokens),0)::bigint, count(*)::bigint,
		        COALESCE(sum(cached_input_tokens),0)::bigint, COALESCE(sum(cost_micro),0)::bigint
		 FROM usage_records WHERE user_id=$1 AND created_at>=$2 GROUP BY 1,2 ORDER BY 1,2`, c.UserID, from, tz)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	byDay := map[string][]usageBucket{}
	var total usageBucket
	for rows.Next() {
		var d string
		var b usageBucket
		if rows.Scan(&d, &b.Model, &b.Credits, &b.InputTokens, &b.OutputTokens, &b.Requests, &b.CachedTokens, &b.CostMicro) != nil {
			continue
		}
		byDay[d] = append(byDay[d], b)
		total.add(b)
	}
	daily := []map[string]any{}
	for i := 0; i < days; i++ { // 没有用量的日子也给出，方便直接画图
		d := from.AddDate(0, 0, i).Format("2006-01-02")
		var sum usageBucket
		models := []map[string]any{}
		for _, b := range byDay[d] {
			sum.add(b)
			models = append(models, b.json(true))
		}
		day := sum.json(false)
		day["date"], day["models"] = d, models
		daily = append(daily, day)
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": days, "tz": tz, "from": from.Format("2006-01-02"), "to": today.Format("2006-01-02"), "totals": total.json(false), "daily": daily, "currency": s.currencyOf(r.Context())})
}
