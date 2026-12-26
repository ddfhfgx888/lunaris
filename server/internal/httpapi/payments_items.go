package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"github.com/lunaris-ai/lunaris/server/internal/payment"
)

// 价目表（平台管理员维护）与用户端商品列表。售价一律人民币分；面额 / 赠送是平台币种的官方额度（微单位）。

type priceItem struct {
	ID, Kind, Name, Description string
	PlanID                      *string
	PlanSlug, PlanName          string
	PlanDays                    int
	FaceMicro, BonusMicro       int64
	PriceCents                  int64
	ListPriceCents              *int64
	FirstPriceCents             *int64
	PerUserLimit                int
	Stock                       *int
	ResetMaxPer7d               int
	Enabled, IsSample           bool
	Sort                        int
	CreatedAt, UpdatedAt        time.Time
}

const priceItemCols = `i.id::text, i.kind, i.name, i.description, i.plan_id::text, COALESCE(p.slug,''), COALESCE(p.name,''), i.plan_days, i.face_micro, i.bonus_micro,
  i.price_cents, i.list_price_cents, i.first_price_cents, i.per_user_limit, i.stock, i.reset_max_per_7d, i.enabled, i.is_sample, i.sort, i.created_at, i.updated_at`

const priceItemFrom = ` FROM price_items i LEFT JOIN plans p ON p.id=i.plan_id `

func scanPriceItem(row pgx.Row) (*priceItem, error) {
	var x priceItem
	err := row.Scan(&x.ID, &x.Kind, &x.Name, &x.Description, &x.PlanID, &x.PlanSlug, &x.PlanName, &x.PlanDays, &x.FaceMicro, &x.BonusMicro,
		&x.PriceCents, &x.ListPriceCents, &x.FirstPriceCents, &x.PerUserLimit, &x.Stock, &x.ResetMaxPer7d, &x.Enabled, &x.IsSample, &x.Sort, &x.CreatedAt, &x.UpdatedAt)
	return &x, err
}

func (s *Server) loadPriceItem(ctx context.Context, q pgxQuerier, id string) (*priceItem, error) {
	return scanPriceItem(q.QueryRow(ctx, `SELECT `+priceItemCols+priceItemFrom+`WHERE i.id::text=$1`, id))
}

// pgxQuerier：*pgxpool.Pool 与 pgx.Tx 共有的 QueryRow。
type pgxQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func centsJSON(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func yuan(c int64) string { return payment.FormatCents(c) }

// effectText：商品效果说明（展示给用户）。
func (s *Server) itemEffect(ctx context.Context, x *priceItem) string {
	cfg := s.billingCfg(ctx)
	amt := func(m int64) string { return cfg.Symbol + trimFloat(amtOf(m)) }
	switch x.Kind {
	case kindPlanSub:
		t := fmt.Sprintf("开通 %s %d 天（已有同套餐则顺延）", x.PlanName, x.PlanDays)
		if x.BonusMicro > 0 {
			t += "，另赠 " + amt(x.BonusMicro) + " 额外用量积分"
		}
		return t
	case kindCredits:
		t := "充值 " + amt(x.FaceMicro) + " 额外用量积分"
		if x.BonusMicro > 0 {
			t += "，另赠 " + amt(x.BonusMicro)
		}
		return t
	default:
		return "立即重置 5 小时与 7 天用量窗口"
	}
}

func trimFloat(f float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", f), "0"), ".")
}

func (s *Server) priceItemJSON(ctx context.Context, x *priceItem) map[string]any {
	var stock any
	if x.Stock != nil {
		stock = *x.Stock
	}
	return map[string]any{"id": x.ID, "kind": x.Kind, "name": x.Name, "description": x.Description, "planId": nz(x.PlanID), "planSlug": x.PlanSlug, "planName": x.PlanName,
		"planDays": x.PlanDays, "faceAmount": amtOf(x.FaceMicro), "bonusAmount": amtOf(x.BonusMicro), "priceCents": x.PriceCents, "price": yuan(x.PriceCents),
		"listPriceCents": centsJSON(x.ListPriceCents), "firstPriceCents": centsJSON(x.FirstPriceCents), "perUserLimit": x.PerUserLimit, "stock": stock,
		"resetMaxPer7d": x.ResetMaxPer7d, "enabled": x.Enabled, "isSample": x.IsSample, "sort": x.Sort, "effect": s.itemEffect(ctx, x),
		"currency": s.currencyOf(ctx), "createdAt": x.CreatedAt, "updatedAt": x.UpdatedAt}
}

// ---------- 管理端 ----------

func (s *Server) listPriceItems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT `+priceItemCols+`,
		(SELECT count(*) FROM payment_orders o WHERE o.item_id=i.id AND o.status IN ('paid','refunding','refunded','failed'))`+priceItemFrom+`ORDER BY i.sort, i.created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type soldItem struct {
		x    priceItem
		sold int64
	}
	var list []soldItem
	for rows.Next() {
		var x priceItem
		var sold int64
		if rows.Scan(&x.ID, &x.Kind, &x.Name, &x.Description, &x.PlanID, &x.PlanSlug, &x.PlanName, &x.PlanDays, &x.FaceMicro, &x.BonusMicro,
			&x.PriceCents, &x.ListPriceCents, &x.FirstPriceCents, &x.PerUserLimit, &x.Stock, &x.ResetMaxPer7d, &x.Enabled, &x.IsSample, &x.Sort, &x.CreatedAt, &x.UpdatedAt, &sold) != nil {
			continue
		}
		list = append(list, soldItem{x, sold})
	}
	rows.Close() // 先还连接再读计费设置
	out := []map[string]any{}
	for i := range list {
		m := trFields(w, s.priceItemJSON(ctx, &list[i].x), "effect")
		m["soldCount"] = list[i].sold
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(ctx), "payCurrency": "CNY"})
}

// priceItemIn：金额字段 price / listPrice / firstPrice 是“元”字符串（最多 2 位小数），也可用 *Cents 整数；listPrice / firstPrice 传空串或 null 清除。
type priceItemIn struct {
	Kind            *string          `json:"kind"`
	Name            *string          `json:"name"`
	Description     *string          `json:"description"`
	PlanID          *string          `json:"planId"`
	PlanDays        *int             `json:"planDays"`
	FaceAmount      *float64         `json:"faceAmount"`
	BonusAmount     *float64         `json:"bonusAmount"`
	Price           *string          `json:"price"`
	PriceCents      *int64           `json:"priceCents"`
	ListPrice       *json.RawMessage `json:"listPrice"`
	FirstPrice      *json.RawMessage `json:"firstPrice"`
	ListPriceCents  *json.RawMessage `json:"listPriceCents"`
	FirstPriceCents *json.RawMessage `json:"firstPriceCents"`
	PerUserLimit    *int             `json:"perUserLimit"`
	Stock           *json.RawMessage `json:"stock"`
	ResetMaxPer7d   *int             `json:"resetMaxPer7d"`
	Enabled         *bool            `json:"enabled"`
	Sort            *int             `json:"sort"`
}

const maxPriceCents = 10_000_000 // ¥100,000

// optCents 解析可清空的金额：null / "" → nil；"12.34" → 1234；数字（*Cents 字段）→ 原值。
func optCents(raw json.RawMessage, isCents bool) (*int64, bool) {
	t := strings.TrimSpace(string(raw))
	if t == "null" || t == `""` {
		return nil, true
	}
	if isCents {
		var n int64
		if json.Unmarshal(raw, &n) != nil || n <= 0 || n > maxPriceCents {
			return nil, false
		}
		return &n, true
	}
	var str string
	if json.Unmarshal(raw, &str) != nil {
		var f json.Number
		if json.Unmarshal(raw, &f) != nil {
			return nil, false
		}
		str = f.String()
	}
	c, ok := payment.ParseCents(str)
	if !ok || c <= 0 || c > maxPriceCents {
		return nil, false
	}
	return &c, true
}

func (s *Server) applyPriceItemIn(ctx context.Context, x *priceItem, in priceItemIn) string {
	if in.Kind != nil {
		if x.ID != "" && *in.Kind != x.Kind {
			return "商品类型创建后不能修改"
		}
		x.Kind = *in.Kind
	}
	if x.Kind != kindPlanSub && x.Kind != kindCredits && x.Kind != kindReset {
		return "kind 只能是 plan_subscription（套餐订阅）、credits_pack（积分包）或 reset_card（重置卡）"
	}
	if in.Name != nil {
		x.Name = strings.TrimSpace(*in.Name)
	}
	if x.Name == "" || len([]rune(x.Name)) > 60 {
		return "名称不能为空，最长 60 字"
	}
	if in.Description != nil {
		x.Description = strings.TrimSpace(*in.Description)
		if len([]rune(x.Description)) > 500 {
			return "描述最长 500 字"
		}
	}
	if in.PlanID != nil {
		if *in.PlanID == "" {
			x.PlanID = nil
		} else {
			id, _, _, _, ok := s.resolvePlanRef(ctx, *in.PlanID)
			if !ok {
				id = strings.TrimSpace(*in.PlanID) // 团队套餐在下面给出原因
			}
			x.PlanID = &id
		}
	}
	if in.PlanDays != nil {
		x.PlanDays = *in.PlanDays
	}
	if in.FaceAmount != nil {
		if math.IsNaN(*in.FaceAmount) || *in.FaceAmount < 0 || *in.FaceAmount > 1e7 {
			return "面额超出范围"
		}
		x.FaceMicro = microOf(*in.FaceAmount)
	}
	if in.BonusAmount != nil {
		if math.IsNaN(*in.BonusAmount) || *in.BonusAmount < 0 || *in.BonusAmount > 1e7 {
			return "赠送额度超出范围"
		}
		x.BonusMicro = microOf(*in.BonusAmount)
	}
	priceChanged := false
	if in.Price != nil {
		c, ok := payment.ParseCents(*in.Price)
		if !ok || c <= 0 || c > maxPriceCents {
			return "售价应为 0.01 到 100000 元，最多两位小数"
		}
		x.PriceCents, priceChanged = c, true
	} else if in.PriceCents != nil {
		if *in.PriceCents <= 0 || *in.PriceCents > maxPriceCents {
			return "售价应为 1 到 10000000 分"
		}
		x.PriceCents, priceChanged = *in.PriceCents, true
	}
	if x.PriceCents <= 0 {
		return "请填写售价"
	}
	for _, f := range []struct {
		raw     *json.RawMessage
		isCents bool
		dst     **int64
		name    string
	}{{in.ListPrice, false, &x.ListPriceCents, "划线价"}, {in.ListPriceCents, true, &x.ListPriceCents, "划线价"},
		{in.FirstPrice, false, &x.FirstPriceCents, "首单价"}, {in.FirstPriceCents, true, &x.FirstPriceCents, "首单价"}} {
		if f.raw != nil {
			v, ok := optCents(*f.raw, f.isCents)
			if !ok {
				return f.name + "应为 0.01 到 100000 元，最多两位小数"
			}
			*f.dst = v
		}
	}
	if in.PerUserLimit != nil {
		if *in.PerUserLimit < 0 || *in.PerUserLimit > 1000 {
			return "每人限购应在 0（不限）到 1000 之间"
		}
		x.PerUserLimit = *in.PerUserLimit
	}
	if in.Stock != nil {
		t := strings.TrimSpace(string(*in.Stock))
		if t == "null" || t == `""` {
			x.Stock = nil
		} else {
			var n int
			if json.Unmarshal(*in.Stock, &n) != nil || n < 0 || n > 1_000_000 {
				return "库存应为空（不限）或 0 到 1000000"
			}
			x.Stock = &n
		}
	}
	if in.ResetMaxPer7d != nil {
		if *in.ResetMaxPer7d < 0 || *in.ResetMaxPer7d > 100 {
			return "重置卡每 7 天限购应在 0（不限）到 100 之间"
		}
		x.ResetMaxPer7d = *in.ResetMaxPer7d
	}
	if in.Sort != nil {
		x.Sort = *in.Sort
	}
	switch x.Kind {
	case kindPlanSub:
		if x.PlanID == nil {
			return "套餐订阅需要选择套餐"
		}
		var audience string
		if s.DB.QueryRow(ctx, `SELECT audience FROM plans WHERE id::text=$1 OR slug=$1 LIMIT 1`, *x.PlanID).Scan(&audience) != nil {
			return "套餐不存在"
		}
		if audience != "personal" {
			return "团队套餐按席位出售，不能做成套餐订阅商品"
		}
		if x.PlanDays < 1 || x.PlanDays > 3660 {
			return "套餐天数应在 1 到 3660 之间"
		}
		x.FaceMicro = 0
	case kindCredits:
		if x.FaceMicro <= 0 {
			return "积分包需要填写面额"
		}
		x.PlanID, x.PlanDays = nil, 0
	case kindReset:
		x.PlanID, x.PlanDays, x.FaceMicro, x.BonusMicro = nil, 0, 0, 0
	}
	if priceChanged {
		x.IsSample = false // 改过售价即视为管理员已确认，不再是占位示例
	}
	if in.Enabled != nil {
		x.Enabled = *in.Enabled
	}
	if x.Enabled && x.IsSample {
		return "这是示例价目（价格为占位），请先修改售价再启用"
	}
	return ""
}

func (s *Server) savePriceItem(ctx context.Context, x *priceItem) error {
	if x.ID == "" {
		return s.DB.QueryRow(ctx, `INSERT INTO price_items (kind,name,description,plan_id,plan_days,face_micro,bonus_micro,price_cents,list_price_cents,first_price_cents,
			per_user_limit,stock,reset_max_per_7d,enabled,sort,is_sample) VALUES ($1,$2,$3,$4::uuid,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING id::text`,
			x.Kind, x.Name, x.Description, x.PlanID, x.PlanDays, x.FaceMicro, x.BonusMicro, x.PriceCents, x.ListPriceCents, x.FirstPriceCents,
			x.PerUserLimit, x.Stock, x.ResetMaxPer7d, x.Enabled, x.Sort, x.IsSample).Scan(&x.ID)
	}
	_, err := s.DB.Exec(ctx, `UPDATE price_items SET name=$2, description=$3, plan_id=$4::uuid, plan_days=$5, face_micro=$6, bonus_micro=$7, price_cents=$8,
		list_price_cents=$9, first_price_cents=$10, per_user_limit=$11, stock=$12, reset_max_per_7d=$13, enabled=$14, sort=$15, is_sample=$16, updated_at=now() WHERE id::text=$1`,
		x.ID, x.Name, x.Description, x.PlanID, x.PlanDays, x.FaceMicro, x.BonusMicro, x.PriceCents, x.ListPriceCents, x.FirstPriceCents,
		x.PerUserLimit, x.Stock, x.ResetMaxPer7d, x.Enabled, x.Sort, x.IsSample)
	return err
}

func priceItemAudit(x *priceItem) map[string]any {
	return map[string]any{"kind": x.Kind, "name": x.Name, "priceCents": x.PriceCents, "planId": nz(x.PlanID), "planDays": x.PlanDays, "faceMicro": x.FaceMicro,
		"bonusMicro": x.BonusMicro, "enabled": x.Enabled, "perUserLimit": x.PerUserLimit}
}

func (s *Server) createPriceItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in priceItemIn
	if !decode(w, r, &in) {
		return
	}
	x := &priceItem{Enabled: true}
	if msg := s.applyPriceItemIn(ctx, x, in); msg != "" {
		writeErr(w, http.StatusBadRequest, "payment.item_invalid", msg)
		return
	}
	if err := s.savePriceItem(ctx, x); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "payment.item_create", "price_item", x.ID, priceItemAudit(x))
	x, _ = s.loadPriceItem(ctx, s.DB, x.ID)
	writeJSON(w, http.StatusCreated, trFields(w, s.priceItemJSON(ctx, x), "effect"))
}

func (s *Server) patchPriceItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, err := s.loadPriceItem(ctx, s.DB, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "payment.item_not_found", "商品不存在")
		return
	}
	var in priceItemIn
	if !decode(w, r, &in) {
		return
	}
	if msg := s.applyPriceItemIn(ctx, x, in); msg != "" {
		writeErr(w, http.StatusBadRequest, "payment.item_invalid", msg)
		return
	}
	if err := s.savePriceItem(ctx, x); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "payment.item_update", "price_item", x.ID, priceItemAudit(x))
	x, _ = s.loadPriceItem(ctx, s.DB, x.ID)
	writeJSON(w, http.StatusOK, trFields(w, s.priceItemJSON(ctx, x), "effect"))
}

// deletePriceItem：已有订单的商品也可删除（订单里有下单时的快照）。
func (s *Server) deletePriceItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM price_items WHERE id::text=$1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "payment.item_not_found", "商品不存在")
		return
	}
	s.audit(r, "payment.item_delete", "price_item", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// reorderPriceItems：PUT /platform/payments/items/order {ids:[...]} —— 按顺序写 sort。
func (s *Server) reorderPriceItems(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	for i, id := range in.IDs {
		_, _ = s.DB.Exec(ctx, `UPDATE price_items SET sort=$2, updated_at=now() WHERE id::text=$1`, id, (i+1)*10)
	}
	s.audit(r, "payment.item_reorder", "price_item", "", map[string]any{"count": len(in.IDs)})
	w.WriteHeader(http.StatusNoContent)
}

// samplePriceItems：POST /platform/payments/items/samples —— 一键创建示例价目（全部禁用、标记为示例；售价是占位数字，必须由管理员修改后才能启用）。
func (s *Server) samplePriceItems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM price_items WHERE is_sample`).Scan(&n)
	if n > 0 {
		writeErr(w, http.StatusConflict, "payment.samples_exist", "已有示例价目，请先修改或删除")
		return
	}
	const tag = "【示例·请修改售价】"
	items := []*priceItem{}
	planRef := ""
	for _, slug := range []string{"plus", "pro"} {
		if id, _, _, _, ok := s.resolvePlanRef(ctx, slug); ok {
			planRef = id
			break
		}
	}
	if planRef == "" {
		_ = s.DB.QueryRow(ctx, `SELECT id::text FROM plans WHERE NOT is_default AND audience='personal' ORDER BY tier, created_at LIMIT 1`).Scan(&planRef)
	}
	if planRef != "" {
		p := planRef
		items = append(items, &priceItem{Kind: kindPlanSub, Name: tag + "套餐月卡", Description: "示例：开通 30 天套餐。售价为占位数字，请按你的定价修改。", PlanID: &p, PlanDays: 30, PriceCents: 100})
	}
	items = append(items,
		&priceItem{Kind: kindCredits, Name: tag + "额外用量积分包", Description: "示例：面额与售价均为占位数字，请按你的定价修改。", FaceMicro: microOf(10), PriceCents: 100},
		&priceItem{Kind: kindReset, Name: tag + "用量重置卡", Description: "示例：立即重置 5 小时与 7 天用量窗口。售价为占位数字，请修改。", PriceCents: 100, ResetMaxPer7d: 1})
	out := []map[string]any{}
	for i, x := range items {
		x.Enabled, x.IsSample, x.Sort = false, true, 1000+i*10
		x.Name, x.Description = i18n.For(w, x.Name), i18n.For(w, x.Description) // 存进去就是管理员的商品名，之后不再翻译
		if err := s.savePriceItem(ctx, x); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		x, _ = s.loadPriceItem(ctx, s.DB, x.ID)
		out = append(out, trFields(w, s.priceItemJSON(ctx, x), "effect"))
	}
	s.audit(r, "payment.item_samples", "price_item", "", map[string]any{"count": len(out)})
	writeJSON(w, http.StatusCreated, map[string]any{"data": out, "note": i18n.For(w, "示例价目已创建为禁用状态；售价 ¥1.00 只是占位，请逐个修改售价（及面额 / 天数）后再启用")})
}

// ---------- 用户端：商品列表 ----------

// userItemState：用户对某商品的已购次数（含未过期的待支付订单）、是否享受首单价（已有未过期的待支付订单时不再给，避免同时下多笔首单）。
func (s *Server) userItemState(ctx context.Context, q pgxQuerier, uid string, x *priceItem) (bought int, first bool) {
	_ = q.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status IN ('paid','refunding','refunded','failed') OR (status='pending' AND expires_at > now()))
		FROM payment_orders WHERE user_id=$1 AND item_id::text=$2`, uid, x.ID).Scan(&bought)
	return bought, bought == 0 && x.FirstPriceCents != nil
}

// payStore：GET /payments/store —— 可购商品、可用支付方式、购买须知。
func (s *Server) payStore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	var policy protection
	s.loadSetting(ctx, protectionKey, &policy)
	methods := s.enabledPayMethods(ctx)
	rows, err := s.DB.Query(ctx, `SELECT `+priceItemCols+priceItemFrom+`WHERE i.enabled AND NOT i.is_sample AND (i.kind<>'plan_subscription' OR p.audience='personal') ORDER BY i.sort, i.created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var list []*priceItem
	for rows.Next() {
		if x, err := scanPriceItem(rows); err == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	items := []map[string]any{}
	for _, x := range list {
		m := trFields(w, s.priceItemJSON(ctx, x), "effect")
		delete(m, "isSample")
		delete(m, "enabled")
		bought, first := s.userItemState(ctx, s.DB, uid, x)
		pay := policy.price(uid, x, first)
		offer, end := salePrice(ctx, s.DB, x, pay)
		m["saleEnds"] = end
		m["personalDiscount"] = pay < x.PriceCents && (!first || pay < *x.FirstPriceCents)
		m["payCents"], m["pay"], m["firstOrder"] = offer, yuan(offer), first
		m["purchased"] = bought
		m["limitReached"] = x.PerUserLimit > 0 && bought >= x.PerUserLimit
		left, _ := stockLeft(ctx, s.DB, x.ID, "")
		m["soldOut"] = x.Stock != nil && left <= 0
		items = append(items, m)
	}
	ps := s.paySettings(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"available": len(methods) > 0 && len(items) > 0, "methods": methods, "items": items, "notice": ps.Notice,
		"payCurrency": "CNY", "currency": s.currencyOf(ctx), "orderExpireMinutes": ps.OrderExpireMinutes})
}

// validIPOrCIDR：单个 IP 或 CIDR。
func validIPOrCIDR(v string) bool {
	if _, err := netip.ParseAddr(v); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(v)
	return err == nil
}

// ipAllowed：白名单为空 = 不限。
func ipAllowed(list []string, ip string) bool {
	if len(list) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, x := range list {
		if p, err := netip.ParsePrefix(x); err == nil && p.Contains(a) {
			return true
		}
		if b, err := netip.ParseAddr(x); err == nil && b.Unmap() == a {
			return true
		}
	}
	return false
}
