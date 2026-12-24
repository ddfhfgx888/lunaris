package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 模型临时调整（限时 / 限量优惠、临时开放、临时禁用）：
// 按优先级从高到低匹配 (model_slugs, plan_ids, user_ids, efforts)，
// 同时校验生效时间窗口、总次数上限、单用户次数上限与总补贴金额上限。

type modelAdjustment struct {
	ID                  string
	Name                string
	Enabled             bool
	Priority            int
	ModelSlugs          []string
	PlanIDs             []string
	UserIDs             []string
	Efforts             []string
	AccessMode          string // keep | allow | deny
	DenyReason          string
	DiscountRate        *float64
	BadgeText           string
	StartsAt            *time.Time
	EndsAt              *time.Time
	MaxTotalUses        *int
	MaxUsesPerUser      *int
	MaxTotalBudgetMicro *int64
	UsedCount           int
	UsedBudgetMicro     int64
	UserUsedCount       int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (a *modelAdjustment) effectiveBadge() string {
	if s := strings.TrimSpace(a.BadgeText); s != "" {
		return s
	}
	if a.DiscountRate != nil {
		r := *a.DiscountRate
		if r <= 0.0001 {
			return "限免"
		}
		if r < 0.9999 {
			z := math.Round(r * 100) / 10
			if math.Abs(z-math.Round(z)) < 0.05 {
				return fmt.Sprintf("特价 %.0f折", z)
			}
			return fmt.Sprintf("特价 %.1f折", z)
		}
	}
	if a.AccessMode == "allow" {
		return "限时开放"
	}
	return ""
}

func (a *modelAdjustment) status(now time.Time) string {
	if !a.Enabled {
		return "disabled"
	}
	if a.StartsAt != nil && now.Before(*a.StartsAt) {
		return "scheduled"
	}
	if a.EndsAt != nil && !now.Before(*a.EndsAt) {
		return "expired"
	}
	if a.MaxTotalUses != nil && a.UsedCount >= *a.MaxTotalUses {
		return "exhausted"
	}
	if a.MaxTotalBudgetMicro != nil && a.UsedBudgetMicro >= *a.MaxTotalBudgetMicro {
		return "exhausted"
	}
	return "active"
}

func (a *modelAdjustment) activeForUser(now time.Time) bool {
	if a.status(now) != "active" {
		return false
	}
	if a.MaxUsesPerUser != nil && a.UserUsedCount >= *a.MaxUsesPerUser {
		return false
	}
	return true
}

func (a *modelAdjustment) matches(planID, userID, slug, effort string, ignoreEffort bool) bool {
	if len(a.ModelSlugs) > 0 && !slices.Contains(a.ModelSlugs, slug) {
		return false
	}
	if len(a.PlanIDs) > 0 && (planID == "" || !slices.Contains(a.PlanIDs, strings.ToLower(planID))) {
		return false
	}
	if len(a.UserIDs) > 0 && (userID == "" || !slices.Contains(a.UserIDs, strings.ToLower(userID))) {
		return false
	}
	if !ignoreEffort && len(a.Efforts) > 0 {
		ef := strings.ToLower(strings.TrimSpace(effort))
		if ef == "" {
			ef = "none"
		}
		if !slices.Contains(a.Efforts, ef) {
			return false
		}
	}
	return true
}

func (a *modelAdjustment) publicPromoJSON(p modelPrice) map[string]any {
	out := map[string]any{
		"id":         a.ID,
		"name":       a.Name,
		"badge":      a.effectiveBadge(),
		"accessMode": a.AccessMode,
		"efforts":    nonNil(a.Efforts),
	}
	if a.DiscountRate != nil {
		out["discountRate"] = *a.DiscountRate
		out["originalInputPerM"] = p.In
		out["originalOutputPerM"] = p.Out
		out["inputPerM"] = round6(p.In * (*a.DiscountRate))
		out["outputPerM"] = round6(p.Out * (*a.DiscountRate))
	}
	if a.EndsAt != nil {
		out["endsAt"] = a.EndsAt
	}
	if a.MaxTotalUses != nil {
		out["remainingUses"] = max(0, *a.MaxTotalUses-a.UsedCount)
	}
	if a.MaxUsesPerUser != nil {
		out["userRemainingUses"] = max(0, *a.MaxUsesPerUser-a.UserUsedCount)
	}
	return out
}

const adjSelectCols = `a.id::text, a.name, a.enabled, a.priority, a.model_slugs, COALESCE(a.plan_ids::text[], '{}'), COALESCE(a.user_ids::text[], '{}'), a.efforts,
	a.access_mode, a.deny_reason, a.discount_rate, a.badge_text, a.starts_at, a.ends_at, a.max_total_uses, a.max_uses_per_user, a.max_total_budget_micro,
	a.used_count, a.used_budget_micro, a.created_at, a.updated_at`

func (s *Server) loadActiveAdjustmentsForUser(ctx context.Context, userID string) []modelAdjustment {
	if s.DB == nil {
		return nil
	}
	rows, err := s.DB.Query(ctx,
		`SELECT `+adjSelectCols+`, COALESCE(u.used_count, 0)
		 FROM model_adjustments a
		 LEFT JOIN model_adjustment_usage u ON u.adjustment_id=a.id AND u.user_id=$1
		 WHERE a.enabled
		   AND (a.starts_at IS NULL OR a.starts_at <= now())
		   AND (a.ends_at IS NULL OR a.ends_at > now())
		   AND (a.max_total_uses IS NULL OR a.used_count < a.max_total_uses)
		   AND (a.max_total_budget_micro IS NULL OR a.used_budget_micro < a.max_total_budget_micro)
		 ORDER BY a.priority DESC, a.created_at DESC`, nullIfEmpty(userID))
	if err != nil {
		return nil
	}
	defer rows.Close()
	now := time.Now()
	var list []modelAdjustment
	for rows.Next() {
		var a modelAdjustment
		if rows.Scan(&a.ID, &a.Name, &a.Enabled, &a.Priority, &a.ModelSlugs, &a.PlanIDs, &a.UserIDs, &a.Efforts,
			&a.AccessMode, &a.DenyReason, &a.DiscountRate, &a.BadgeText, &a.StartsAt, &a.EndsAt, &a.MaxTotalUses,
			&a.MaxUsesPerUser, &a.MaxTotalBudgetMicro, &a.UsedCount, &a.UsedBudgetMicro, &a.CreatedAt, &a.UpdatedAt, &a.UserUsedCount) == nil {
			if a.activeForUser(now) {
				list = append(list, a)
			}
		}
	}
	return list
}

// matchModelAdjustment 返回命中当前调用的最高优先级临时调整；ignoreEffort=true 用于尚未选定思考档位时的模型列表展示。
func (s *Server) matchModelAdjustment(ctx context.Context, userID, planID, slug, effort string, ignoreEffort bool) *modelAdjustment {
	for _, a := range s.loadActiveAdjustmentsForUser(ctx, userID) {
		if a.matches(planID, userID, slug, effort, ignoreEffort) {
			cp := a
			return &cp
		}
	}
	return nil
}

func pickAdjustment(list []modelAdjustment, planID, userID, slug, effort string, ignoreEffort bool) *modelAdjustment {
	for i := range list {
		if list[i].matches(planID, userID, slug, effort, ignoreEffort) {
			return &list[i]
		}
	}
	return nil
}

// recordModelAdjustmentUse 在一次对话结算后原子递增规则总次数与单用户次数。
func (s *Server) recordModelAdjustmentUse(ctx context.Context, adjID, userID string, savedMicro int64) {
	if s.DB == nil || adjID == "" {
		return
	}
	if savedMicro < 0 {
		savedMicro = 0
	}
	_, _ = s.DB.Exec(ctx, `UPDATE model_adjustments SET used_count=used_count+1, used_budget_micro=used_budget_micro+$2, updated_at=now() WHERE id=$1`, adjID, savedMicro)
	if userID != "" {
		_, _ = s.DB.Exec(ctx,
			`INSERT INTO model_adjustment_usage (adjustment_id, user_id, used_count, used_budget_micro, updated_at)
			 VALUES ($1, $2, 1, $3, now())
			 ON CONFLICT (adjustment_id, user_id)
			 DO UPDATE SET used_count=model_adjustment_usage.used_count+1, used_budget_micro=model_adjustment_usage.used_budget_micro+$3, updated_at=now()`,
			adjID, userID, savedMicro)
	}
}

// ---------- 管理端 CRUD ----------

type adjustmentIn struct {
	Name            *string   `json:"name"`
	Enabled         *bool     `json:"enabled"`
	Priority        *int      `json:"priority"`
	ModelSlugs      *[]string `json:"modelSlugs"`
	PlanIDs         *[]string `json:"planIds"`
	UserIDs         *[]string `json:"userIds"`
	Efforts         *[]string `json:"efforts"`
	AccessMode      *string   `json:"accessMode"`
	DenyReason      *string   `json:"denyReason"`
	DiscountRate    nullable[float64] `json:"discountRate"`
	BadgeText       *string   `json:"badgeText"`
	StartsAt        nullable[string] `json:"startsAt"`
	EndsAt          nullable[string] `json:"endsAt"`
	MaxTotalUses    nullable[int] `json:"maxTotalUses"`
	MaxUsesPerUser  nullable[int] `json:"maxUsesPerUser"`
	MaxTotalBudget  nullable[float64] `json:"maxTotalBudget"`
}

func cleanLowerSlice(in []string) []string {
	out := []string{}
	for _, x := range in {
		x = strings.ToLower(strings.TrimSpace(x))
		if x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func cleanUUIDSlice(in []string, field string) ([]string, string) {
	out := []string{}
	for _, x := range in {
		x = strings.ToLower(strings.TrimSpace(x))
		if x == "" {
			continue
		}
		if !uuidRe.MatchString(x) {
			return nil, field + " 包含无效的 UUID"
		}
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out, ""
}

func parseOptTime(n nullable[string]) (*time.Time, bool, string) {
	if !n.Set {
		return nil, false, ""
	}
	if n.Val == nil || strings.TrimSpace(*n.Val) == "" {
		return nil, true, ""
	}
	s := strings.TrimSpace(*n.Val)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t, true, ""
		}
	}
	return nil, false, "时间格式不正确（需 RFC3339 或 YYYY-MM-DDTHH:MM）"
}

func adjustmentAdminJSON(a *modelAdjustment) map[string]any {
	now := time.Now()
	var maxBudget any
	if a.MaxTotalBudgetMicro != nil {
		maxBudget = amtOf(*a.MaxTotalBudgetMicro)
	}
	return map[string]any{
		"id": a.ID, "name": a.Name, "enabled": a.Enabled, "priority": a.Priority,
		"status": a.status(now),
		"modelSlugs": nonNil(a.ModelSlugs), "planIds": nonNil(a.PlanIDs), "userIds": nonNil(a.UserIDs), "efforts": nonNil(a.Efforts),
		"accessMode": a.AccessMode, "denyReason": a.DenyReason,
		"discountRate": nz(a.DiscountRate), "badgeText": a.BadgeText, "effectiveBadge": a.effectiveBadge(),
		"startsAt": a.StartsAt, "endsAt": a.EndsAt,
		"maxTotalUses": nz(a.MaxTotalUses), "maxUsesPerUser": nz(a.MaxUsesPerUser), "maxTotalBudget": maxBudget,
		"usedCount": a.UsedCount, "usedBudget": amtOf(a.UsedBudgetMicro),
		"createdAt": a.CreatedAt, "updatedAt": a.UpdatedAt,
	}
}

func (s *Server) listModelAdjustments(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+adjSelectCols+` FROM model_adjustments a ORDER BY a.priority DESC, a.created_at DESC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var a modelAdjustment
		if rows.Scan(&a.ID, &a.Name, &a.Enabled, &a.Priority, &a.ModelSlugs, &a.PlanIDs, &a.UserIDs, &a.Efforts,
			&a.AccessMode, &a.DenyReason, &a.DiscountRate, &a.BadgeText, &a.StartsAt, &a.EndsAt, &a.MaxTotalUses,
			&a.MaxUsesPerUser, &a.MaxTotalBudgetMicro, &a.UsedCount, &a.UsedBudgetMicro, &a.CreatedAt, &a.UpdatedAt) == nil {
			out = append(out, adjustmentAdminJSON(&a))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createModelAdjustment(w http.ResponseWriter, r *http.Request) {
	var in adjustmentIn
	if !decode(w, r, &in) {
		return
	}
	name := ""
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if name == "" || len([]rune(name)) > 120 {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "名称必填且不超过 120 字")
		return
	}
	access := "keep"
	if in.AccessMode != nil && *in.AccessMode != "" {
		access = strings.TrimSpace(*in.AccessMode)
	}
	if access != "keep" && access != "allow" && access != "deny" {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "accessMode 只能是 keep、allow 或 deny")
		return
	}
	if in.DiscountRate.Set && in.DiscountRate.Val != nil && (*in.DiscountRate.Val < 0 || *in.DiscountRate.Val > 2) {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "折扣倍率需在 0 到 2 之间（如 0.5 表示 5 折，0 表示免费）")
		return
	}
	var slugs, plans, users, efforts []string
	if in.ModelSlugs != nil {
		for _, sl := range *in.ModelSlugs {
			if sl = strings.TrimSpace(sl); sl != "" && !slices.Contains(slugs, sl) {
				slugs = append(slugs, sl)
			}
		}
	}
	if in.PlanIDs != nil {
		var msg string
		if plans, msg = cleanUUIDSlice(*in.PlanIDs, "planIds"); msg != "" {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
			return
		}
	}
	if in.UserIDs != nil {
		var msg string
		if users, msg = cleanUUIDSlice(*in.UserIDs, "userIds"); msg != "" {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
			return
		}
	}
	if in.Efforts != nil {
		efforts = cleanLowerSlice(*in.Efforts)
	}
	startsAt, _, errMsg := parseOptTime(in.StartsAt)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "开始时间："+errMsg)
		return
	}
	endsAt, _, errMsg := parseOptTime(in.EndsAt)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "结束时间："+errMsg)
		return
	}
	if startsAt != nil && endsAt != nil && !endsAt.After(*startsAt) {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "结束时间必须晚于开始时间")
		return
	}
	if in.MaxTotalUses.Val != nil && *in.MaxTotalUses.Val <= 0 {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "总限量次数需大于 0")
		return
	}
	if in.MaxUsesPerUser.Val != nil && *in.MaxUsesPerUser.Val <= 0 {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", "单用户限量次数需大于 0")
		return
	}
	var maxBudgetMicro *int64
	if in.MaxTotalBudget.Val != nil {
		if *in.MaxTotalBudget.Val <= 0 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "总补贴上限需大于 0")
			return
		}
		v := microOf(*in.MaxTotalBudget.Val)
		maxBudgetMicro = &v
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	prio := 0
	if in.Priority != nil {
		prio = *in.Priority
	}
	denyReason, badge := "", ""
	if in.DenyReason != nil {
		denyReason = strings.TrimSpace(*in.DenyReason)
	}
	if in.BadgeText != nil {
		badge = strings.TrimSpace(*in.BadgeText)
	}
	var id string
	err := s.DB.QueryRow(r.Context(),
		`INSERT INTO model_adjustments (name, enabled, priority, model_slugs, plan_ids, user_ids, efforts, access_mode, deny_reason, discount_rate, badge_text,
		   starts_at, ends_at, max_total_uses, max_uses_per_user, max_total_budget_micro, created_by)
		 VALUES ($1,$2,$3,$4,$5::text[]::uuid[],$6::text[]::uuid[],$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id::text`,
		name, enabled, prio, nonNil(slugs), nonNil(plans), nonNil(users), nonNil(efforts), access, denyReason,
		in.DiscountRate.Val, badge, startsAt, endsAt, in.MaxTotalUses.Val, in.MaxUsesPerUser.Val, maxBudgetMicro, claimsOf(r).UserID).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
		return
	}
	s.audit(r, "model_adjustment.create", "model_adjustment", id, map[string]any{"name": name, "accessMode": access})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) patchModelAdjustment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	var in adjustmentIn
	if !decode(w, r, &in) {
		return
	}
	st := &setter{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || len([]rune(n)) > 120 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "名称必填且不超过 120 字")
			return
		}
		st.add("name", n, "")
	}
	if in.Enabled != nil {
		st.add("enabled", *in.Enabled, "")
	}
	if in.Priority != nil {
		st.add("priority", *in.Priority, "")
	}
	if in.ModelSlugs != nil {
		slugs := []string{}
		for _, sl := range *in.ModelSlugs {
			if sl = strings.TrimSpace(sl); sl != "" && !slices.Contains(slugs, sl) {
				slugs = append(slugs, sl)
			}
		}
		st.add("model_slugs", slugs, "")
	}
	if in.PlanIDs != nil {
		plans, msg := cleanUUIDSlice(*in.PlanIDs, "planIds")
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
			return
		}
		st.add("plan_ids", plans, "::text[]::uuid[]")
	}
	if in.UserIDs != nil {
		users, msg := cleanUUIDSlice(*in.UserIDs, "userIds")
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
			return
		}
		st.add("user_ids", users, "::text[]::uuid[]")
	}
	if in.Efforts != nil {
		st.add("efforts", cleanLowerSlice(*in.Efforts), "")
	}
	if in.AccessMode != nil {
		a := strings.TrimSpace(*in.AccessMode)
		if a != "keep" && a != "allow" && a != "deny" {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "accessMode 无效")
			return
		}
		st.add("access_mode", a, "")
	}
	if in.DenyReason != nil {
		st.add("deny_reason", strings.TrimSpace(*in.DenyReason), "")
	}
	if in.BadgeText != nil {
		st.add("badge_text", strings.TrimSpace(*in.BadgeText), "")
	}
	if in.DiscountRate.Set {
		if in.DiscountRate.Val == nil {
			st.null("discount_rate")
		} else if *in.DiscountRate.Val < 0 || *in.DiscountRate.Val > 2 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "折扣倍率需在 0 到 2 之间")
			return
		} else {
			st.add("discount_rate", *in.DiscountRate.Val, "")
		}
	}
	if t, set, msg := parseOptTime(in.StartsAt); msg != "" {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
		return
	} else if set {
		if t == nil {
			st.null("starts_at")
		} else {
			st.add("starts_at", *t, "")
		}
	}
	if t, set, msg := parseOptTime(in.EndsAt); msg != "" {
		writeErr(w, http.StatusBadRequest, "adjustment.invalid", msg)
		return
	} else if set {
		if t == nil {
			st.null("ends_at")
		} else {
			st.add("ends_at", *t, "")
		}
	}
	if in.MaxTotalUses.Set {
		if in.MaxTotalUses.Val == nil {
			st.null("max_total_uses")
		} else if *in.MaxTotalUses.Val <= 0 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "总限量次数需大于 0")
			return
		} else {
			st.add("max_total_uses", *in.MaxTotalUses.Val, "")
		}
	}
	if in.MaxUsesPerUser.Set {
		if in.MaxUsesPerUser.Val == nil {
			st.null("max_uses_per_user")
		} else if *in.MaxUsesPerUser.Val <= 0 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "单用户限量次数需大于 0")
			return
		} else {
			st.add("max_uses_per_user", *in.MaxUsesPerUser.Val, "")
		}
	}
	if in.MaxTotalBudget.Set {
		if in.MaxTotalBudget.Val == nil {
			st.null("max_total_budget_micro")
		} else if *in.MaxTotalBudget.Val <= 0 {
			writeErr(w, http.StatusBadRequest, "adjustment.invalid", "总补贴上限需大于 0")
			return
		} else {
			st.add("max_total_budget_micro", microOf(*in.MaxTotalBudget.Val), "")
		}
	}
	if len(st.sets) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	st.sets = append(st.sets, "updated_at=now()")
	tag, err := s.DB.Exec(r.Context(), `UPDATE model_adjustments SET `+strings.Join(st.sets, ",")+` WHERE id=$`+itoa(len(st.args)+1), append(st.args, id)...)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	s.audit(r, "model_adjustment.update", "model_adjustment", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteModelAdjustment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM model_adjustments WHERE id=$1`, id)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	s.audit(r, "model_adjustment.delete", "model_adjustment", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resetModelAdjustment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM model_adjustment_usage WHERE adjustment_id=$1`, id)
	tag, _ := s.DB.Exec(r.Context(), `UPDATE model_adjustments SET used_count=0, used_budget_micro=0, updated_at=now() WHERE id=$1`, id)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "adjustment.not_found", "规则不存在")
		return
	}
	s.audit(r, "model_adjustment.reset", "model_adjustment", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
