package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// 官网套餐：plans 表里只给官网用的字段（00057），公开接口 GET /site/plans，以及后台的排序接口。
// 公开接口只返回下面 sitePlan 里列出的字段；限额金额、成本、模型名、隐藏套餐都不会出现。

const (
	sitePriceAuto    = "auto" // 有月价就显示月价；默认套餐没填月价算免费；其余显示“联系我们”
	sitePriceFree    = "free"
	sitePriceContact = "contact"
)

// siteText 是一种语言的官网文案；空字段回退到套餐名称 / 说明。
type siteText struct {
	Name     string   `json:"name,omitempty"`
	Tagline  string   `json:"tagline,omitempty"`
	Badge    string   `json:"badge,omitempty"`
	CTA      string   `json:"cta,omitempty"`
	Features []string `json:"features,omitempty"`
}

// planSite 是后台可编辑的官网字段（套餐 JSON 里的 site）。
type planSite struct {
	Visible   bool                `json:"visible"`
	Highlight bool                `json:"highlight"`
	Sort      int                 `json:"sort"`
	Price     string              `json:"price"`
	CTAURL    string              `json:"ctaUrl"`
	Text      map[string]siteText `json:"text"` // zh / en
}

type planSiteIn struct {
	Visible   *bool                `json:"visible"`
	Highlight *bool                `json:"highlight"`
	Price     *string              `json:"price"`
	CTAURL    *string              `json:"ctaUrl"`
	Text      *map[string]siteText `json:"text"`
}

// apply 校验并合并请求里出现的字段；返回非空字符串表示校验失败。
func (p *planSite) apply(in *planSiteIn) string {
	if in == nil {
		return ""
	}
	if in.Visible != nil {
		p.Visible = *in.Visible
	}
	if in.Highlight != nil {
		p.Highlight = *in.Highlight
	}
	if in.Price != nil {
		if *in.Price != sitePriceAuto && *in.Price != sitePriceFree && *in.Price != sitePriceContact {
			return "官网价格方式只能是 auto / free / contact"
		}
		p.Price = *in.Price
	}
	if in.CTAURL != nil {
		u := strings.TrimSpace(*in.CTAURL)
		if u != "" && !safeSiteLink(u) {
			return "官网按钮链接只能是 http(s)、mailto 地址或以 / 开头的站内路径"
		}
		p.CTAURL = u
	}
	if in.Text != nil {
		out := map[string]siteText{}
		for lang, t := range *in.Text {
			if lang != "zh" && lang != "en" {
				return "官网文案只支持 zh 和 en"
			}
			t.Name, t.Tagline, t.Badge, t.CTA = strings.TrimSpace(t.Name), strings.TrimSpace(t.Tagline), strings.TrimSpace(t.Badge), strings.TrimSpace(t.CTA)
			if utf8.RuneCountInString(t.Name) > 60 || utf8.RuneCountInString(t.Tagline) > 200 || utf8.RuneCountInString(t.Badge) > 20 || utf8.RuneCountInString(t.CTA) > 30 {
				return "官网文案过长：名称 60、简介 200、角标 20、按钮 30 个字符以内"
			}
			lines := []string{}
			for _, l := range t.Features {
				if l = strings.TrimSpace(l); l == "" {
					continue
				}
				if utf8.RuneCountInString(l) > 160 {
					return "官网功能说明每行不超过 160 个字符"
				}
				lines = append(lines, l)
			}
			if len(lines) > 30 {
				return "官网功能说明最多 30 行"
			}
			t.Features = lines
			out[lang] = t
		}
		p.Text = out
	}
	return ""
}

// safeSiteLink 挡住 javascript: 之类的链接：官网会把它放进 href。
func safeSiteLink(raw string) bool {
	if len(raw) > 500 || strings.ContainsAny(raw, "\\\"'<> \t\r\n") {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return !strings.HasPrefix(raw, "//")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" || u.Scheme == "mailto" && u.Opaque != ""
}

// savePlanSite 单独写官网字段，与套餐主体的 INSERT / UPDATE 分开。新套餐排到最后。
func savePlanSite(ctx context.Context, tx pgx.Tx, p *planRow, create bool) error {
	if p.Site.Price == "" {
		p.Site.Price = sitePriceAuto
	}
	if p.Site.Text == nil {
		p.Site.Text = map[string]siteText{}
	}
	text, _ := json.Marshal(p.Site.Text)
	return tx.QueryRow(ctx, `UPDATE plans SET site_visible=$2, site_highlight=$3, site_price=$4, site_cta_url=$5, site_text=$6,
		   site_sort=CASE WHEN $7 THEN (SELECT COALESCE(max(site_sort),0)+10 FROM plans WHERE id<>$1) ELSE site_sort END
		 WHERE id=$1 RETURNING site_sort`,
		p.ID, p.Site.Visible, p.Site.Highlight, p.Site.Price, p.Site.CTAURL, text, create).Scan(&p.Site.Sort)
}

// putPlanSiteOrder：PUT /platform/plans/site-order {ids:[…]} —— 按给出的顺序重排；没列出的套餐排在后面，相对顺序不变。
func (s *Server) putPlanSiteOrder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 1000 {
		writeErr(w, http.StatusBadRequest, "plan.invalid", "请给出套餐顺序")
		return
	}
	if _, err := s.DB.Exec(r.Context(), `UPDATE plans p SET site_sort = o.n*10 FROM (
		  SELECT id, row_number() OVER (ORDER BY array_position($1::text[], id::text) NULLS LAST, site_sort, tier, created_at) AS n FROM plans
		) o WHERE o.id=p.id`, in.IDs); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plan.site_order", "plan", "", in)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 公开接口 ----------

type sitePrice struct {
	Period   string  `json:"period"` // month | year（年付目前只有团队套餐）
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Symbol   string  `json:"symbol"`
}

type siteCTA struct {
	Action string            `json:"action"` // start | buy | redeem | team | contact
	URL    string            `json:"url"`    // 为空表示没有可用的链接（没有配置联系方式）
	Label  map[string]string `json:"label"`  // 管理员自定义的按钮文字，可能为空
}

type sitePlan struct {
	Slug      string              `json:"slug"`
	Audience  string              `json:"audience"` // personal | team
	Highlight bool                `json:"highlight"`
	Name      map[string]string   `json:"name"`
	Tagline   map[string]string   `json:"tagline"`
	Badge     map[string]string   `json:"badge"`
	Features  map[string][]string `json:"features"`
	PriceKind string              `json:"priceKind"` // free | amount | contact
	Prices    []sitePrice         `json:"prices"`
	PerSeat   bool                `json:"perSeat,omitempty"` // 团队套餐：价格按席位算
	SeatMin   int                 `json:"seatMin,omitempty"`
	SeatMax   int                 `json:"seatMax,omitempty"`
	CTA       siteCTA             `json:"cta"`
	Includes  map[string]bool     `json:"includes"` // 对比表：套餐包含哪些功能
	Models    string              `json:"models"`   // basic | standard | all | selected
	Images    string              `json:"images"`   // none | basic | all
}

// siteFeatureKeys：官网对比表展示的功能开关（其余开关不公开）。
var siteFeatureKeys = []string{"webSearch", "research", "imageGen", "videoGen", "transcribe", "speech", "artifactShare", "memory", "skills", "mcp", "code", "sandbox", "scheduledTasks", "remoteControl", "apiAccess"}

// siteTeam 填团队套餐的席位、价格与按钮。价格只来自每席位价格与它的周期，按下单时的币种显示；没填就是“联系我们”，不会显示成 0 或免费。
// 团队套餐在团队里开通（购买或兑换），个人的购买 / 兑换页不适用；?view=team-plan 会在登录后打开团队的套餐页，还没有团队时先创建。
func (p *planRow) siteTeam(out *sitePlan, contact string, payOn bool) {
	out.PerSeat, out.SeatMin, out.SeatMax = true, p.Team.SeatMin, p.Team.SeatMax
	if p.Team.SeatPrice <= 0 || p.Site.Price == sitePriceContact {
		out.PriceKind, out.CTA = "contact", siteCTA{Action: "contact", URL: contact}
		return
	}
	out.PriceKind = "amount"
	out.Prices = append(out.Prices, sitePrice{Period: p.Team.BillingPeriod, Amount: float64(p.Team.SeatPrice) / 100, Currency: orderCurrency, Symbol: "¥"})
	out.CTA = siteCTA{Action: "team", URL: "/app/?view=team-plan"}
	if payOn && teamCheckoutReady {
		out.CTA.Action = "buy"
	}
}

// siteStore：在线支付真正可用时，能买到的套餐 id。
func (s *Server) siteStore(ctx context.Context, payOn bool) map[string]bool {
	out := map[string]bool{}
	if !payOn {
		return out
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT plan_id::text FROM price_items WHERE enabled AND NOT is_sample AND kind='plan_subscription' AND plan_id IS NOT NULL AND (stock IS NULL OR stock>0)`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

func firstText(v ...string) string {
	for _, x := range v {
		if x = strings.TrimSpace(x); x != "" {
			return x
		}
	}
	return ""
}

func (p *planRow) sitePlan(cfg billingCfg, contact string, buyable, payOn, videoOn bool) sitePlan {
	zh, en := p.Site.Text["zh"], p.Site.Text["en"]
	lines := func(a, b []string) []string { // 一种语言没写就用另一种，都没有给空数组
		if len(a) > 0 {
			return a
		}
		if len(b) > 0 {
			return b
		}
		return []string{}
	}
	out := sitePlan{
		Slug: p.Slug, Audience: p.Team.Audience, Highlight: p.Site.Highlight,
		Name:     map[string]string{"zh": firstText(zh.Name, p.Name), "en": firstText(en.Name, p.Name)},
		Tagline:  map[string]string{"zh": firstText(zh.Tagline, p.Description), "en": firstText(en.Tagline, zh.Tagline, p.Description)},
		Badge:    map[string]string{"zh": firstText(zh.Badge, en.Badge), "en": firstText(en.Badge, zh.Badge)},
		Features: map[string][]string{"zh": lines(zh.Features, en.Features), "en": lines(en.Features, zh.Features)},
		Prices:   []sitePrice{}, Includes: map[string]bool{},
	}

	switch {
	case p.Team.Audience == audienceTeam:
		p.siteTeam(&out, contact, payOn)
	case p.Site.Price == sitePriceFree:
		out.PriceKind = "free"
	case p.Site.Price == sitePriceContact:
		out.PriceKind = "contact"
	case p.MonthlyPriceCents > 0:
		out.PriceKind = "amount"
		out.Prices = append(out.Prices, sitePrice{Period: "month", Amount: float64(p.MonthlyPriceCents) / 100, Currency: cfg.Currency, Symbol: cfg.Symbol})
	case p.IsDefault:
		out.PriceKind = "free"
	default:
		out.PriceKind = "contact"
	}

	// 按钮只指向真的能走通的路径：能在线买就去购买，否则去兑换码
	switch {
	case out.PerSeat: // siteTeam 已经给出
	case out.PriceKind == "free":
		out.CTA = siteCTA{Action: "start", URL: "/app/"}
	case out.PriceKind == "contact":
		out.CTA = siteCTA{Action: "contact", URL: contact}
	case buyable:
		out.CTA = siteCTA{Action: "buy", URL: "/app/#settings/billing:buy"}
	default:
		out.CTA = siteCTA{Action: "redeem", URL: "/app/#settings/billing:redeem"}
	}
	if p.Site.CTAURL != "" {
		out.CTA.URL = p.Site.CTAURL
	}
	out.CTA.Label = map[string]string{"zh": firstText(zh.CTA, en.CTA), "en": firstText(en.CTA, zh.CTA)}

	for _, k := range siteFeatureKeys {
		if k != "videoGen" || videoOn { // 平台关闭视频生成时整行不出现
			out.Includes[k] = p.feature(k)
		}
	}
	switch {
	case len(p.AllowedModels) > 0:
		out.Models = "selected"
	case p.Tier <= 0:
		out.Models = "basic"
	case p.Tier == 1:
		out.Models = "standard"
	default:
		out.Models = "all"
	}
	off := func(day, week int) bool { return day < 0 || week < 0 }
	switch q := p.ImageQuota; {
	case !p.feature("imageGen") || off(q.BasicPerDay, q.BasicPer7d) && off(q.AdvancedPerDay, q.AdvancedPer7d):
		out.Images = "none"
	case off(q.AdvancedPerDay, q.AdvancedPer7d):
		out.Images = "basic"
	default:
		out.Images = "all"
	}
	return out
}

// sitePlans：GET /site/plans —— 公开、只读。计费关闭（开放模式）时没有套餐。
func (s *Server) sitePlans(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.billingCfg(ctx)
	brand := s.brandConfig(ctx)
	contact, _ := brand["supportUrl"].(string)
	if contact = strings.TrimSpace(contact); !safeSiteLink(contact) {
		contact = ""
	}
	reg := "open"
	if v, ok := s.setting(r, "registration"); ok {
		_ = json.Unmarshal(v, &reg)
	}
	plans := []sitePlan{}
	if !cfg.Disabled {
		rows, err := s.DB.Query(ctx, `SELECT `+planCols+` FROM plans p WHERE p.site_visible ORDER BY p.site_sort, p.tier, p.created_at`)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		var list []*planRow
		for rows.Next() {
			p, err := scanPlan(rows)
			if err != nil {
				rows.Close()
				writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
				return
			}
			list = append(list, p)
		}
		rows.Close()
		if rows.Err() != nil { // 宁可报错让官网显示“重试”，也不给出不完整的套餐
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		payOn, videoOn := len(s.enabledPayMethods(ctx)) > 0, s.videoEnabled(ctx)
		store := s.siteStore(ctx, payOn)
		for _, p := range list {
			plans = append(plans, p.sitePlan(cfg, contact, store[p.ID], payOn, videoOn))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"brand": brand["name"], "billingEnabled": !cfg.Disabled, "registration": reg, "contactUrl": contact, "plans": plans})
}
