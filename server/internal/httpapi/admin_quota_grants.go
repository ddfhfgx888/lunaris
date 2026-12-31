package httpapi

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// usageRegion 返回当前服务节点的适用区域标识（供用户端在配额卡片展示使用区域/适用范围）。
func (s *Server) usageRegion(ctx context.Context) string {
	if reg := strings.TrimSpace(os.Getenv("CLUSTER_REGION")); reg != "" {
		return reg
	}
	var reg string
	if s.DB != nil {
		_ = s.DB.QueryRow(ctx, `SELECT COALESCE(NULLIF(region,''),'') FROM server_instances WHERE status='active' ORDER BY seen_at DESC LIMIT 1`).Scan(&reg)
	}
	if strings.TrimSpace(reg) != "" {
		return strings.TrimSpace(reg)
	}
	return "global"
}

// listQuotaGrants：GET /platform/quota/grants —— 返回当前生效中的临时额度翻倍/加成、近期重置记录和可选套餐列表。
func (s *Server) listQuotaGrants(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	active := []map[string]any{}
	rows, err := s.DB.Query(ctx, `
		SELECT u.id::text, u.email, u.boost_5h, u.boost_7d, u.boost_until, u.limits_reset_at,
		       COALESCE((SELECT p.name FROM subscriptions sub JOIN plans p ON p.id=sub.plan_id WHERE sub.user_id=u.id AND sub.canceled_at IS NULL AND sub.ends_at > now() ORDER BY sub.ends_at DESC LIMIT 1), '') AS plan_name
		  FROM users u
		 WHERE u.boost_until > now() AND (u.boost_5h > 0 OR u.boost_7d > 0)
		 ORDER BY u.boost_until ASC
		 LIMIT 200`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取临时额度加成失败")
		return
	}
	for rows.Next() {
		var id, email, planName string
		var b5, b7 int
		var until time.Time
		var resetAt *time.Time
		if rows.Scan(&id, &email, &b5, &b7, &until, &resetAt, &planName) == nil {
			active = append(active, map[string]any{
				"userId":        id,
				"email":         email,
				"planName":      planName,
				"boost5h":       b5,
				"boost7d":       b7,
				"boostUntil":    until,
				"limitsResetAt": resetAt,
			})
		}
	}
	rows.Close()

	recentResets := []map[string]any{}
	rrows, err := s.DB.Query(ctx, `
		SELECT id::text, email, limits_reset_at
		  FROM users
		 WHERE limits_reset_at IS NOT NULL
		 ORDER BY limits_reset_at DESC
		 LIMIT 20`)
	if err == nil {
		for rrows.Next() {
			var id, email string
			var resetAt time.Time
			if rrows.Scan(&id, &email, &resetAt) == nil {
				recentResets = append(recentResets, map[string]any{
					"userId":  id,
					"email":   email,
					"resetAt": resetAt,
				})
			}
		}
		rrows.Close()
	}

	plans := []map[string]any{}
	prows, err := s.DB.Query(ctx, `SELECT id::text, name, slug, tier, is_default FROM plans ORDER BY tier ASC, name ASC`)
	if err == nil {
		for prows.Next() {
			var id, name, slug string
			var tier int
			var isDef bool
			if prows.Scan(&id, &name, &slug, &tier, &isDef) == nil {
				plans = append(plans, map[string]any{
					"id":        id,
					"name":      name,
					"slug":      slug,
					"tier":      tier,
					"isDefault": isDef,
				})
			}
		}
		prows.Close()
	}

	var totalActiveUsers int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE status='active'`).Scan(&totalActiveUsers)

	writeJSON(w, http.StatusOK, map[string]any{
		"activeBoosts":     active,
		"recentResets":     recentResets,
		"plans":            plans,
		"totalActiveUsers": totalActiveUsers,
	})
}

func (s *Server) resolveQuotaTargetUsers(ctx context.Context, scope, planID string, userIDs, emails []string) ([]string, error) {
	switch scope {
	case "all":
		rows, err := s.DB.Query(ctx, `SELECT id::text FROM users WHERE status='active'`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				out = append(out, id)
			}
		}
		return out, nil
	case "plan":
		if !uuidRe.MatchString(planID) {
			return nil, nil
		}
		var isDefault bool
		_ = s.DB.QueryRow(ctx, `SELECT is_default FROM plans WHERE id=$1`, planID).Scan(&isDefault)
		var q string
		if isDefault {
			q = `SELECT u.id::text FROM users u
			      WHERE u.status='active'
			        AND (EXISTS(SELECT 1 FROM subscriptions sub WHERE sub.user_id=u.id AND sub.plan_id=$1 AND sub.canceled_at IS NULL AND sub.ends_at > now())
			             OR NOT EXISTS(SELECT 1 FROM subscriptions sub WHERE sub.user_id=u.id AND sub.canceled_at IS NULL AND sub.ends_at > now()))`
		} else {
			q = `SELECT DISTINCT u.id::text FROM users u
			       JOIN subscriptions sub ON sub.user_id=u.id
			      WHERE u.status='active' AND sub.plan_id=$1 AND sub.canceled_at IS NULL AND sub.ends_at > now()`
		}
		rows, err := s.DB.Query(ctx, q, planID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				out = append(out, id)
			}
		}
		return out, nil
	case "users":
		seen := map[string]struct{}{}
		var out []string
		for _, raw := range userIDs {
			id := strings.TrimSpace(raw)
			if uuidRe.MatchString(id) {
				if _, ok := seen[id]; !ok {
					seen[id] = struct{}{}
					out = append(out, id)
				}
			}
		}
		cleanEmails := make([]string, 0, len(emails))
		for _, raw := range emails {
			for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t' }) {
				em := strings.ToLower(strings.TrimSpace(part))
				if em != "" {
					cleanEmails = append(cleanEmails, em)
				}
			}
		}
		if len(cleanEmails) > 0 {
			rows, err := s.DB.Query(ctx, `SELECT id::text FROM users WHERE lower(email) = ANY($1::text[])`, cleanEmails)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					if _, ok := seen[id]; !ok {
						seen[id] = struct{}{}
						out = append(out, id)
					}
				}
			}
			rows.Close()
		}
		return out, nil
	default:
		return nil, nil
	}
}

// batchQuotaBoost：POST /platform/quota/boost —— 面向全站 / 指定套餐 / 指定用户批量发放临时额度翻倍或加成。
func (s *Server) batchQuotaBoost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scope         string     `json:"scope"`         // all | plan | users
		PlanID        string     `json:"planId"`        // scope=plan 时必填
		UserIDs       []string   `json:"userIds"`       // scope=users 时可选
		Emails        []string   `json:"emails"`        // scope=users 时可选（支持逗号/换行分隔）
		Boost5h       int        `json:"boost5h"`       // 0..500（100 表示 2x 翻倍）
		Boost7d       int        `json:"boost7d"`       // 0..500（100 表示 2x 翻倍）
		DurationHours int        `json:"durationHours"` // 与 until 二选一
		Until         *time.Time `json:"until"`
		Reason        string     `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Scope = strings.ToLower(strings.TrimSpace(in.Scope))
	if in.Scope != "all" && in.Scope != "plan" && in.Scope != "users" {
		writeErr(w, http.StatusBadRequest, "quota.invalid_scope", "目标范围必须是 all、plan 或 users")
		return
	}
	if in.Boost5h < 0 || in.Boost5h > 500 || in.Boost7d < 0 || in.Boost7d > 500 {
		writeErr(w, http.StatusBadRequest, "quota.invalid_boost", "临时额度增幅必须在 0% 到 500% 之间")
		return
	}
	now := time.Now()
	var until *time.Time
	if in.Boost5h+in.Boost7d > 0 {
		if in.Until != nil {
			t := *in.Until
			until = &t
		} else if in.DurationHours > 0 {
			t := now.Add(time.Duration(in.DurationHours) * time.Hour)
			until = &t
		} else {
			t := now.Add(24 * time.Hour)
			until = &t
		}
		if !until.After(now) || until.After(now.Add(366*24*time.Hour)) {
			writeErr(w, http.StatusBadRequest, "quota.invalid_boost", "临时额度有效期无效（最长 365 天）")
			return
		}
	}
	targets, err := s.resolveQuotaTargetUsers(r.Context(), in.Scope, strings.TrimSpace(in.PlanID), in.UserIDs, in.Emails)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "解析目标用户失败")
		return
	}
	if len(targets) == 0 {
		writeErr(w, http.StatusBadRequest, "quota.no_targets", "没有匹配到符合条件的用户")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE users SET boost_5h=$2, boost_7d=$3, boost_until=$4 WHERE id = ANY($1::uuid[])`, targets, in.Boost5h, in.Boost7d, until)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "批量发放临时额度失败")
		return
	}
	s.audit(r, "platform.quota_boost_batch", "quota", in.Scope, map[string]any{
		"scope":   in.Scope,
		"planId":  in.PlanID,
		"updated": tag.RowsAffected(),
		"boost5h": in.Boost5h,
		"boost7d": in.Boost7d,
		"until":   until,
		"reason":  trunc(strings.TrimSpace(in.Reason), 200),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": tag.RowsAffected(),
		"boost5h": in.Boost5h,
		"boost7d": in.Boost7d,
		"until":   until,
	})
}

// revokeQuotaBoost：DELETE /platform/quota/boost/{id} —— 立即撤销单个用户的临时额度加成。
func (s *Server) revokeQuotaBoost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE users SET boost_5h=0, boost_7d=0, boost_until=NULL WHERE id=$1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	s.audit(r, "user.quota_boost_revoke", "user", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// batchQuotaReset：POST /platform/quota/reset —— 面向全站 / 指定套餐 / 指定用户批量立即重置 5 小时和 7 天配额窗口。
func (s *Server) batchQuotaReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scope   string   `json:"scope"`   // all | plan | users
		PlanID  string   `json:"planId"`  // scope=plan 时必填
		UserIDs []string `json:"userIds"` // scope=users 时可选
		Emails  []string `json:"emails"`  // scope=users 时可选
		Reason  string   `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Scope = strings.ToLower(strings.TrimSpace(in.Scope))
	if in.Scope != "all" && in.Scope != "plan" && in.Scope != "users" {
		writeErr(w, http.StatusBadRequest, "quota.invalid_scope", "目标范围必须是 all、plan 或 users")
		return
	}
	targets, err := s.resolveQuotaTargetUsers(r.Context(), in.Scope, strings.TrimSpace(in.PlanID), in.UserIDs, in.Emails)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "解析目标用户失败")
		return
	}
	if len(targets) == 0 {
		writeErr(w, http.StatusBadRequest, "quota.no_targets", "没有匹配到符合条件的用户")
		return
	}
	now := time.Now()
	tag, err := s.DB.Exec(r.Context(), `UPDATE users SET limits_reset_at=$2 WHERE id = ANY($1::uuid[])`, targets, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "批量重置配额失败")
		return
	}
	s.audit(r, "platform.quota_reset_batch", "quota", in.Scope, map[string]any{
		"scope":   in.Scope,
		"planId":  in.PlanID,
		"updated": tag.RowsAffected(),
		"reason":  trunc(strings.TrimSpace(in.Reason), 200),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": tag.RowsAffected(),
		"resetAt": now,
	})
}
