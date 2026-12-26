package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// ---------- 审计 ----------

func (s *Server) auditUser(r *http.Request, actor, action, tType, tID string, detail any) {
	if tType == "user" {
		s.accountNotice(r.Context(), tID, action)
	}
	d, _ := json.Marshal(detail)
	if detail == nil {
		d = []byte("{}")
	}
	var org any
	if c, ok := r.Context().Value(ctxKey{}).(*auth.Claims); ok {
		org = nullIfEmpty(c.OrgID)
	}
	_, _ = s.DB.Exec(r.Context(),
		`INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail,ip,org_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		actor, action, nullIfEmpty(tType), nullIfEmpty(tID), d, r.RemoteAddr, org)
}

func (s *Server) audit(r *http.Request, action, tType, tID string, detail any) {
	s.auditUser(r, claimsOf(r).UserID, action, tType, tID, detail)
}

// listAudit：GET /platform/audit?limit=&before=&actor=&action=&from=&to=&format=csv
// actor 匹配操作者邮箱子串，action 匹配动作子串，from/to 为 YYYY-MM-DD（含当天）；before 为上一页最后一条 id。
func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	csvOut := q.Get("format") == "csv"
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if csvOut {
		limit = 50000
	}
	where, args := "TRUE", []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	if v := strings.TrimSpace(q.Get("actor")); v != "" {
		add("lower(u.email) LIKE ?", likePattern(v))
	}
	if v := strings.TrimSpace(q.Get("action")); v != "" {
		add("lower(a.action) LIKE ?", likePattern(v))
	}
	for _, f := range []struct{ key, cond string }{{"from", "a.created_at >= ?::date"}, {"to", "a.created_at < ?::date + 1"}} {
		if v := q.Get(f.key); v != "" {
			if _, err := time.Parse("2006-01-02", v); err != nil {
				writeErr(w, http.StatusBadRequest, "request.invalid", f.key+" 需为 YYYY-MM-DD")
				return
			}
			add(f.cond, v)
		}
	}
	if v, _ := strconv.ParseInt(q.Get("before"), 10, 64); v > 0 {
		add("a.id < ?", v)
	}
	args = append(args, limit)
	rows, err := s.DB.Query(r.Context(),
		`SELECT a.id, COALESCE(u.email,''), a.action, COALESCE(a.target_type,''), COALESCE(a.target_id,''), a.detail, COALESCE(a.ip,''), a.created_at
		 FROM audit_logs a LEFT JOIN users u ON u.id=a.actor_id WHERE `+where+` ORDER BY a.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	var csvRows [][]string
	for rows.Next() {
		var id int64
		var actor, action, tt, tid, ip string
		var detail json.RawMessage
		var at time.Time
		if rows.Scan(&id, &actor, &action, &tt, &tid, &detail, &ip, &at) != nil {
			continue
		}
		if csvOut {
			csvRows = append(csvRows, []string{at.Format(time.RFC3339), actor, action, tt, tid, ip, string(detail)})
		} else {
			out = append(out, map[string]any{"id": id, "actor": actor, "action": action, "targetType": tt, "targetId": tid, "detail": detail, "ip": ip, "createdAt": at})
		}
	}
	if csvOut {
		s.audit(r, "export.audit", "audit", "", map[string]any{"rows": len(csvRows)})
		writeCSV(w, "audit.csv", []string{"时间", "操作者", "动作", "对象类型", "对象 ID", "IP", "详情"}, csvRows)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "hasMore": len(out) == limit})
}

// ---------- 总览 ----------

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var users, chats, pending int
	var req7, tok7, cred7, cost7 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='pending') FROM users`).Scan(&users, &pending)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM chats`).Scan(&chats)
	_ = s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(input_tokens+output_tokens),0), COALESCE(sum(credits),0), COALESCE(sum(cost_micro),0) FROM usage_records WHERE created_at>now()-interval '7 days'`).Scan(&req7, &tok7, &cred7, &cost7)
	rows, _ := s.DB.Query(ctx,
		`SELECT d::date, COALESCE(count(u.id),0), COALESCE(sum(u.credits),0), COALESCE(sum(u.cost_micro),0)
		 FROM generate_series(current_date-6, current_date, '1 day') d
		 LEFT JOIN usage_records u ON u.created_at::date=d::date GROUP BY d ORDER BY d`)
	daily := []map[string]any{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var d time.Time
			var n, c, cm int64
			if rows.Scan(&d, &n, &c, &cm) == nil {
				daily = append(daily, map[string]any{"date": d.Format("2006-01-02"), "requests": n, "credits": c, "costAmount": amtOf(cm)})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users": users, "pendingUsers": pending, "chats": chats,
		"requests7d": req7, "tokens7d": tok7, "credits7d": cred7, "cost7dAmount": amtOf(cost7), "currency": s.currencyOf(ctx), "daily": daily,
	})
}

// ---------- 用户 ----------

// overdrawMsg：扣减额度超过余额时的说明。
func overdrawMsg(balance int64) string {
	return fmt.Sprintf("扣减后余额会变成负数；当前余额 %.2f，最多扣到 0", amtOf(balance))
}

func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Status       *string  `json:"status"`
		PlatformRole *string  `json:"platformRole"`
		CreditsDelta *int64   `json:"creditsDelta"` // 旧字段：积分，按 creditValue 换算成金额
		AmountDelta  *float64 `json:"amountDelta"`  // 金额（币种单位），可负
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Status != nil && *in.Status != "active" && *in.Status != "disabled" && *in.Status != "pending" {
		writeErr(w, http.StatusBadRequest, "user.invalid", "状态无效")
		return
	}
	if in.PlatformRole != nil && *in.PlatformRole != "" && *in.PlatformRole != "admin" && *in.PlatformRole != "ops" {
		writeErr(w, http.StatusBadRequest, "user.invalid", "角色无效")
		return
	}
	// 不能把自己降级或停用，避免平台失去管理员
	if id == claimsOf(r).UserID && ((in.Status != nil && *in.Status != "active") || (in.PlatformRole != nil && *in.PlatformRole != "admin")) {
		writeErr(w, http.StatusBadRequest, "user.self", "不能停用或降级自己")
		return
	}
	ctx := r.Context()
	gctx := withBillingCfg(ctx, s.billingCfg(ctx)) // 只用于事务内改余额
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE users SET status=COALESCE($2,status), platform_role=COALESCE($3,platform_role) WHERE id=$1`, id, in.Status, in.PlatformRole)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	off := in.Status != nil && *in.Status != "active"
	if off {
		if _, err := revokeLogins(ctx, tx, id); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	var deltaM int64
	if in.AmountDelta != nil {
		if math.IsNaN(*in.AmountDelta) || math.Abs(*in.AmountDelta) > 1e9 {
			writeErr(w, http.StatusBadRequest, "user.invalid", "amountDelta 超出范围")
			return
		}
		deltaM = microOf(*in.AmountDelta)
	} else if in.CreditsDelta != nil {
		deltaM = s.billingCfgOn(gctx, tx).microFromCredits(*in.CreditsDelta)
	}
	if deltaM != 0 {
		bal, err := s.adjustBalance(gctx, tx, id, deltaM, "admin_adjust", "admin", claimsOf(r).UserID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if deltaM < 0 && bal < 0 {
			writeErr(w, http.StatusBadRequest, "user.balance_negative", overdrawMsg(bal-deltaM))
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if off {
		s.cutUser(id, "账号已停用")
	}
	s.audit(r, "user.update", "user", id, in)
	if in.Status != nil {
		s.accountNotice(r.Context(), id, "status."+*in.Status)
	}
	if in.CreditsDelta != nil || in.AmountDelta != nil {
		s.accountNotice(r.Context(), id, "balance.changed")
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 模型定价 ----------

var validCapabilities = []string{"vision", "tools", "reasoning", "web_search", "transcription", "tts", "embedding", "rerank", "image_gen", "video_gen", "realtime", "moderation"}

// ---------- 兑换码 ----------

func hashCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 去掉易混淆字符

func genCode(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	var sb strings.Builder
	if prefix != "" {
		sb.WriteString(prefix + "-")
	}
	for i, x := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(codeAlphabet[int(x)%len(codeAlphabet)])
	}
	return sb.String()
}

func (s *Server) createBatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string   `json:"name"`
		Type    string   `json:"type"`
		Kind    string   `json:"kind"`    // plan | credits | reset；与 type 同义，kind 优先
		Credits int64    `json:"credits"` // 旧字段：积分，按 creditValue 换算
		Amount  *float64 `json:"amount"`  // 面额（币种单位）
		// FaceAmount：额度面值，与 amount 同义（amount 优先）；PaidAmount：每张码的实收金额（币种单位），缺省 = 面值（credits）/ 未记录（plan）
		FaceAmount *float64   `json:"faceAmount"`
		PaidAmount *float64   `json:"paidAmount"`
		PlanID     *string    `json:"planId"`
		PlanDays   int        `json:"planDays"`
		Count      int        `json:"count"`
		MaxUses    int        `json:"maxUses"`
		Prefix     string     `json:"prefix"`
		ExpiresAt  *time.Time `json:"expiresAt"`
		// 重置卡：每用户每 7 天最多用几张，0 = 不限
		ResetMaxPer7d int `json:"resetMaxPer7d"`
		Seats         int `json:"seats"` // team_plan：兑换后团队得到的席位
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Kind != "" {
		in.Type = in.Kind
	}
	if in.MaxUses <= 0 {
		in.MaxUses = 1
	}
	prefix := strings.ToUpper(strings.TrimSpace(in.Prefix))
	if in.Amount == nil {
		in.Amount = in.FaceAmount
	}
	var paidM *int64
	if in.PaidAmount != nil {
		if math.IsNaN(*in.PaidAmount) || *in.PaidAmount < 0 || *in.PaidAmount > 1e9 {
			writeErr(w, http.StatusBadRequest, "redeem.invalid", "paidAmount（实收金额）需在 0 到 1000000000 之间")
			return
		}
		v := microOf(*in.PaidAmount)
		paidM = &v
	}
	var amountM int64
	if in.Amount != nil {
		if math.IsNaN(*in.Amount) || *in.Amount > 1e9 {
			writeErr(w, http.StatusBadRequest, "redeem.invalid", "amount 超出范围")
			return
		}
		amountM = microOf(*in.Amount)
	} else {
		amountM = s.billingCfg(r.Context()).microFromCredits(in.Credits)
	}
	bad := in.Count < 1 || in.Count > 1000 || strings.TrimSpace(in.Name) == "" || len(prefix) > 8 ||
		(in.Type != "credits" && in.Type != "plan" && in.Type != "reset" && in.Type != "team_plan") || in.ResetMaxPer7d < 0 || in.ResetMaxPer7d > 1000 ||
		(in.Type == "credits" && amountM <= 0) || ((in.Type == "plan" || in.Type == "team_plan") && (in.PlanID == nil || in.PlanDays <= 0))
	if bad {
		writeErr(w, http.StatusBadRequest, "redeem.invalid", "参数无效：数量 1 到 1000；kind 为 credits / plan / reset / team_plan；额外用量积分码需面额 amount > 0；套餐码需套餐与天数")
		return
	}
	ctx := r.Context()
	if in.Type != "credits" {
		amountM = 0
	}
	if in.Type == "reset" {
		paidM = nil
	}
	if in.Type == "team_plan" {
		p := s.teamPlanByRef(ctx, *in.PlanID)
		if p == nil {
			writeErr(w, http.StatusBadRequest, "redeem.invalid", "套餐不存在")
			return
		}
		if in.Seats < p.Team.SeatMin || in.Seats > p.Team.SeatMax {
			seatRangeErr(p.Team.SeatMin, p.Team.SeatMax).write(w)
			return
		}
		in.PlanID = &p.ID
	} else if in.Type != "plan" {
		in.PlanID, in.PlanDays = nil, 0
	} else { // planId 可以是 uuid，也可以是 free / plus / pro 这样的 slug
		var pid string
		if s.DB.QueryRow(ctx, `SELECT id::text FROM plans WHERE audience='personal' AND (id::text=$1 OR slug=$1)`, *in.PlanID).Scan(&pid) != nil {
			writeErr(w, http.StatusBadRequest, "redeem.invalid", "套餐不存在")
			return
		}
		in.PlanID = &pid
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var batchID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO redeem_batches (name,type,credits,amount_micro,plan_id,plan_days,max_uses,expires_at,created_by,reset_max_per_7d,paid_micro,plan_seats)
		 VALUES ($1,$2,round($3::bigint::numeric/$9::float8::numeric)::bigint,$3::bigint,$4,$5,$6,$7,$8,$10,$11,$12) RETURNING id`,
		in.Name, in.Type, amountM, in.PlanID, in.PlanDays, in.MaxUses, in.ExpiresAt, claimsOf(r).UserID, s.billingCfg(ctx).div(), in.ResetMaxPer7d, paidM, in.Seats).Scan(&batchID); err != nil {
		writeErr(w, http.StatusBadRequest, "redeem.invalid", "套餐不存在")
		return
	}
	codes := make([]string, 0, in.Count)
	for len(codes) < in.Count {
		c := genCode(prefix)
		tag, err := tx.Exec(ctx, `INSERT INTO redeem_codes (batch_id,code_hash,code_prefix) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, batchID, hashCode(c), c[:min(len(c), 8)])
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if tag.RowsAffected() == 1 {
			codes = append(codes, c)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "redeem.batch_create", "batch", batchID, map[string]any{"name": in.Name, "type": in.Type, "count": in.Count, "paidAmount": paidAmountJSON(paidM)})
	// 明文兑换码只在此刻返回一次
	writeJSON(w, http.StatusCreated, map[string]any{"id": batchID, "kind": in.Type, "codes": codes, "faceAmount": amtOf(amountM), "paidAmount": paidAmountJSON(paidM)})
}

func paidAmountJSON(p *int64) any {
	if p == nil {
		return nil
	}
	return amtOf(*p)
}

// batchPaidInfo：实收 / 面值。credits 码没填实收时按面值（比例 1，不虚构收入）；套餐码没填为未记录。
func batchPaidInfo(typ string, face int64, paid *int64) (effPaid any, ratio any, paidSet bool) {
	switch {
	case paid != nil && face > 0:
		return amtOf(*paid), math.Round(float64(*paid)/float64(face)*1e6) / 1e6, true
	case paid != nil:
		return amtOf(*paid), nil, true
	case typ == "credits":
		return amtOf(face), 1.0, false
	}
	return nil, nil, false
}

// patchBatch：PATCH /platform/redeem-batches/{id} {paidAmount: number|null, name?} —— 事后编辑实收金额（null = 恢复缺省：credits 按面值）。
func (s *Server) patchBatch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "redeem.not_found", "批次不存在")
		return
	}
	var in struct {
		PaidAmount nullable[float64] `json:"paidAmount"`
		Name       *string           `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	st := &setter{}
	if in.PaidAmount.Set {
		if in.PaidAmount.Val == nil {
			st.null("paid_micro")
		} else {
			v := *in.PaidAmount.Val
			if math.IsNaN(v) || v < 0 || v > 1e9 {
				writeErr(w, http.StatusBadRequest, "redeem.invalid", "paidAmount（实收金额）需在 0 到 1000000000 之间")
				return
			}
			st.add("paid_micro", microOf(v), "")
		}
	}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || len([]rune(n)) > 100 {
			writeErr(w, http.StatusBadRequest, "redeem.invalid", "名称不能为空，且不超过 100 个字")
			return
		}
		st.add("name", n, "")
	}
	if len(st.sets) == 0 {
		writeErr(w, http.StatusBadRequest, "redeem.invalid", "没有要修改的字段（paidAmount / name）")
		return
	}
	var typ string
	var face int64
	var paid *int64
	err := s.DB.QueryRow(r.Context(), `UPDATE redeem_batches SET `+strings.Join(st.sets, ",")+` WHERE id=$`+itoa(len(st.args)+1)+` RETURNING type, amount_micro, paid_micro`,
		append(st.args, id)...).Scan(&typ, &face, &paid)
	if err != nil {
		writeErr(w, http.StatusNotFound, "redeem.not_found", "批次不存在")
		return
	}
	eff, ratio, set := batchPaidInfo(typ, face, paid)
	s.audit(r, "redeem.batch_update", "batch", id, map[string]any{"paidAmount": paidAmountJSON(paid), "name": in.Name})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "kind": typ, "faceAmount": amtOf(face), "paidAmount": paidAmountJSON(paid), "effectivePaidAmount": eff, "paidRatio": ratio, "paidSet": set})
}

func (s *Server) listBatches(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind") // 可选：plan | credits | reset
	if kind != "" && kind != "plan" && kind != "credits" && kind != "reset" && kind != "team_plan" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind 只能是 plan、credits、reset 或 team_plan")
		return
	}
	cur := s.currencyOf(r.Context())
	rows, err := s.DB.Query(r.Context(),
		`SELECT b.id, b.name, b.type, b.credits, b.amount_micro, COALESCE(p.name,''), b.plan_days, b.max_uses, b.expires_at, b.created_at,
		        count(c.id), COALESCE(sum(c.used_count),0), count(c.id) FILTER (WHERE c.disabled), b.reset_max_per_7d, COALESCE(p.slug, p.id::text, ''), b.paid_micro, b.plan_seats
		 FROM redeem_batches b LEFT JOIN plans p ON p.id=b.plan_id LEFT JOIN redeem_codes c ON c.batch_id=b.id
		 WHERE $1 = '' OR b.type = $1
		 GROUP BY b.id, p.name, p.slug, p.id ORDER BY b.created_at DESC LIMIT 200`, kind)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, typ, plan string
		var credits, amountM, used int64
		var days, maxUses, total, disabled, resetMax, seats int
		var planRef string
		var exp *time.Time
		var at time.Time
		var paid *int64
		if rows.Scan(&id, &name, &typ, &credits, &amountM, &plan, &days, &maxUses, &exp, &at, &total, &used, &disabled, &resetMax, &planRef, &paid, &seats) == nil {
			eff, ratio, set := batchPaidInfo(typ, amountM, paid)
			var paidTotal any
			if f, ok := eff.(float64); ok {
				paidTotal = round6(f * float64(used))
			}
			out = append(out, map[string]any{"id": id, "name": name, "type": typ, "kind": typ, "credits": credits, "amount": amtOf(amountM), "currency": cur, "plan": plan, "seats": seats, "planId": planRef, "planDays": days,
				"maxUses": maxUses, "expiresAt": exp, "createdAt": at, "total": total, "used": used, "disabled": disabled, "resetMaxPer7d": resetMax,
				"faceAmount": amtOf(amountM), "paidAmount": paidAmountJSON(paid), "effectivePaidAmount": eff, "paidRatio": ratio, "paidSet": set, "paidTotalAmount": paidTotal})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) disableBatch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, _ = s.DB.Exec(r.Context(), `UPDATE redeem_codes SET disabled=true WHERE batch_id=$1`, id)
	s.audit(r, "redeem.batch_disable", "batch", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
