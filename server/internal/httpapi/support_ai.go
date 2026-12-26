package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 智能客服 AI 回复引擎：
//   - 默认自动首轮回复；支持原生工具调用读取真实系统状态、套餐方案、当前用户账号信息；
//   - 允许执行安全的低风险自助修改（开关额外用量、更新个人偏好、为自己的待付订单触发网关查单）；
//   - 严禁修改余额、变更/赠送套餐、重置密码、停用账号、退款或发补偿码——遇到此类诉求自动引导并调用 escalate_to_human 转人工。

type supportToolAction struct {
	Tool    string `json:"tool"`
	Label   string `json:"label"`
	Summary string `json:"summary"`
	OK      bool   `json:"ok"`
}

var humanTransferKeywords = []string{
	"转人工", "人工客服", "找人工", "联系人工", "真人客服", "人工处理", "找客服人员", "要人工",
	"talk to human", "human agent", "live agent",
}

func wantsHumanTransfer(text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" {
		return false
	}
	for _, kw := range humanTransferKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// pickSupportRoutes 选择 AI 客服使用的上游路由：优先 settings.support.aiModel → 平台默认 chat → 任意已启用对话模型。
func (s *Server) pickSupportRoutes(ctx context.Context, cfg supportSettings) ([]routeCand, *modelInfo, string) {
	candidates := []string{}
	if cfg.AIModel != "" {
		candidates = append(candidates, cfg.AIModel)
	}
	if defs := s.platformDefaults(ctx); defs != nil {
		if sl := strings.TrimSpace(defs["chat"]); sl != "" {
			candidates = append(candidates, sl)
		}
		if sl := strings.TrimSpace(defs["title"]); sl != "" {
			candidates = append(candidates, sl)
		}
	}
	// 兜底挑一个支持 tools 的对话模型
	if rows, err := s.DB.Query(ctx, `SELECT slug FROM models WHERE enabled AND NOT (capabilities && `+nonChatCapsSQL+`) ORDER BY ('tools' = ANY(capabilities)) DESC, created_at ASC LIMIT 6`); err == nil {
		for rows.Next() {
			var sl string
			if rows.Scan(&sl) == nil {
				candidates = append(candidates, sl)
			}
		}
		rows.Close()
	}
	seen := map[string]bool{}
	for _, slug := range candidates {
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		mi, err := s.loadModel(ctx, slug)
		if err != nil {
			continue
		}
		routes, _ := s.resolveRoutes(ctx, slug, "", "")
		if len(routes) > 0 {
			return routes, mi, slug
		}
	}
	return nil, nil, ""
}

func buildSupportTools(cfg supportSettings, isLoggedIn bool) []gateway.ToolDef {
	tools := []gateway.ToolDef{}
	allow := func(name string) bool { return cfg.AIAllowedTools[name] }

	if allow("get_system_status") {
		tools = append(tools, gateway.ToolDef{
			Name:        "get_system_status",
			Description: "读取平台当前实时运行状态、可用对话模型列表（含特价活动）、最新客户端版本（macOS/Windows/Android）及站内公告。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	if allow("get_available_plans") {
		tools = append(tools, gateway.ToolDef{
			Name:        "get_available_plans",
			Description: "读取当前平台所有会员套餐档位、5小时/7天滚动限额、参考月价与商城可购商品。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	if isLoggedIn && allow("get_user_account_summary") {
		tools = append(tools, gateway.ToolDef{
			Name:        "get_user_account_summary",
			Description: "读取当前咨询用户本人的套餐档位、到期时间、5小时/7天滚动窗口配额使用率、额外用量积分余额、额外用量开关以及最近 5 笔订单和兑换记录。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	if isLoggedIn && allow("toggle_extra_usage") {
		tools = append(tools, gateway.ToolDef{
			Name:        "toggle_extra_usage",
			Description: "开启或关闭当前用户本人的「额外用量」开关（套餐窗口用完后自动消耗额外用量积分，避免 429 限额报错）。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "description": "true 为开启额外用量，false 为关闭"},
				},
				"required": []string{"enabled"},
			},
		})
	}
	if isLoggedIn && allow("update_user_preferences") {
		tools = append(tools, gateway.ToolDef{
			Name:        "update_user_preferences",
			Description: "修改当前用户本人的安全个人偏好（显示昵称 displayName、记忆开关 memory、联网搜索模式 searchMode: auto|on|off）。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"displayName": map[string]any{"type": "string", "description": "新的显示昵称（可选）"},
					"memory":      map[string]any{"type": "boolean", "description": "是否开启对话记忆（可选）"},
					"searchMode":  map[string]any{"type": "string", "enum": []string{"auto", "on", "off"}, "description": "默认联网搜索模式（可选）"},
				},
			},
		})
	}
	if isLoggedIn && allow("sync_my_pending_order") {
		tools = append(tools, gateway.ToolDef{
			Name:        "sync_my_pending_order",
			Description: "针对当前用户本人名下的一笔待支付或已关闭订单，向支付网关发起主动查单；若网关确认已付款则立即自动补发到账。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"outTradeNo": map[string]any{"type": "string", "description": "订单号 out_trade_no（可先从 get_user_account_summary 获取）"},
				},
				"required": []string{"outTradeNo"},
			},
		})
	}
	// 转人工工具始终开放，供 AI 在高风险/无法自助处理场景主动无缝转交人工
	tools = append(tools, gateway.ToolDef{
		Name:        "escalate_to_human",
		Description: "当用户要求人工服务，或涉及退款、调整积分/余额、赠送或变更套餐、重置密码、解封/审核账号、发补偿兑换码等高敏感重要操作时，调用此工具将工单转交人工客服队列，并附简明交接摘要。",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"summary": map[string]any{"type": "string", "description": "给人工客服看的简明问题摘要与已排查结论（中文，1-3句话）"},
			},
			"required": []string{"summary"},
		},
	})
	return tools
}

func (s *Server) execSupportTool(ctx context.Context, ticketID, userID, toolName, argsJSON string, cfg supportSettings) (string, supportToolAction, bool) {
	var args map[string]any
	_ = json.Unmarshal([]byte(argsJSON), &args)
	if args == nil {
		args = map[string]any{}
	}

	switch toolName {
	case "get_system_status":
		if !cfg.AIAllowedTools["get_system_status"] {
			return `{"error":"工具未启用"}`, supportToolAction{Tool: toolName, Label: "读取系统状态", Summary: "未启用", OK: false}, false
		}
		models := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT slug, display_name, min_tier FROM models WHERE enabled AND NOT (capabilities && `+nonChatCapsSQL+`) ORDER BY display_name LIMIT 40`); err == nil {
			for rows.Next() {
				var slug, name, tier string
				if rows.Scan(&slug, &name, &tier) == nil {
					models = append(models, map[string]any{"slug": slug, "name": name, "minTier": tier})
				}
			}
			rows.Close()
		}
		clients := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (platform) platform, version, created_at FROM app_releases WHERE published ORDER BY platform, created_at DESC`); err == nil {
			for rows.Next() {
				var plat, ver string
				var at time.Time
				if rows.Scan(&plat, &ver, &at) == nil {
					clients = append(clients, map[string]any{"platform": plat, "version": ver, "releasedAt": at.Format("2006-01-02")})
				}
			}
			rows.Close()
		}
		anns := []string{}
		if rows, err := s.DB.Query(ctx, `SELECT title FROM announcements WHERE enabled AND (starts_at IS NULL OR starts_at <= now()) AND (ends_at IS NULL OR ends_at > now()) ORDER BY priority DESC LIMIT 5`); err == nil {
			for rows.Next() {
				var t string
				if rows.Scan(&t) == nil {
					anns = append(anns, t)
				}
			}
			rows.Close()
		}
		res, _ := json.Marshal(map[string]any{
			"status":        "healthy",
			"brand":         s.brandConfig(ctx)["name"],
			"modelCount":    len(models),
			"models":        models,
			"latestClients": clients,
			"announcements": anns,
		})
		return string(res), supportToolAction{Tool: toolName, Label: "查询系统状态", Summary: fmt.Sprintf("已读取 %d 个可用模型与最新客户端版本", len(models)), OK: true}, false

	case "get_available_plans":
		if !cfg.AIAllowedTools["get_available_plans"] {
			return `{"error":"工具未启用"}`, supportToolAction{Tool: toolName, Label: "查询套餐方案", Summary: "未启用", OK: false}, false
		}
		cur := s.currencyOf(ctx)
		plans := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT name, COALESCE(slug,''), tier, description, limit_5h_micro, limit_7d_micro, monthly_price_cents FROM plans WHERE audience='personal' ORDER BY tier ASC, name ASC`); err == nil {
			for rows.Next() {
				var name, slug, desc string
				var tier int
				var l5, l7, priceCents int64
				if rows.Scan(&name, &slug, &tier, &desc, &l5, &l7, &priceCents) == nil {
					plans = append(plans, map[string]any{
						"name": name, "slug": slug, "tier": tier, "description": desc,
						"limit5h": amtOf(l5), "limit7d": amtOf(l7), "monthlyPrice": float64(priceCents) / 100.0,
					})
				}
			}
			rows.Close()
		}
		items := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT kind, name, price_cents, plan_days, face_micro FROM price_items WHERE enabled ORDER BY sort ASC, created_at ASC LIMIT 20`); err == nil {
			for rows.Next() {
				var kind, name string
				var cents, face int64
				var days int
				if rows.Scan(&kind, &name, &cents, &days, &face) == nil {
					items = append(items, map[string]any{"kind": kind, "name": name, "price": float64(cents) / 100.0, "planDays": days, "faceAmount": amtOf(face)})
				}
			}
			rows.Close()
		}
		res, _ := json.Marshal(map[string]any{"currency": cur, "plans": plans, "storeItems": items})
		return string(res), supportToolAction{Tool: toolName, Label: "查询套餐与价目", Summary: fmt.Sprintf("已读取 %d 个套餐与 %d 个在售商品", len(plans), len(items)), OK: true}, false

	case "get_user_account_summary":
		if userID == "" || !cfg.AIAllowedTools["get_user_account_summary"] {
			return `{"error":"仅登录用户可查询账号信息"}`, supportToolAction{Tool: toolName, Label: "查询账号信息", Summary: "访客未登录", OK: false}, false
		}
		var email, displayName, status string
		if err := s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,''), status FROM users WHERE id=$1::uuid`, userID).Scan(&email, &displayName, &status); err != nil {
			return `{"error":"用户不存在"}`, supportToolAction{Tool: toolName, Label: "查询账号信息", Summary: "读取失败", OK: false}, false
		}
		g := s.planGate(ctx, userID, "")
		cur := s.currencyOf(ctx)
		q := s.quotaOf(ctx, userID, g)
		bal := s.balanceMicro(ctx, userID)
		extraOn := s.extraUsageEnabled(ctx, userID)
		planName := "无套餐"
		var endsAt any
		if g.planRow != nil {
			planName = g.Name
			endsAt = g.EndsAt
		}
		orders := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT out_trade_no, kind, status, amount_cents, refund_cents, created_at, paid_at FROM payment_orders WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT 5`, userID); err == nil {
			for rows.Next() {
				var no, kind, st string
				var cents, refunded int64
				var cat time.Time
				var pat *time.Time
				if rows.Scan(&no, &kind, &st, &cents, &refunded, &cat, &pat) == nil {
					orders = append(orders, map[string]any{"outTradeNo": no, "kind": kind, "status": st, "amount": float64(cents) / 100.0, "refundedAmount": float64(refunded) / 100.0, "createdAt": cat.Format("2006-01-02 15:04"), "paidAt": pat})
				}
			}
			rows.Close()
		}
		res, _ := json.Marshal(map[string]any{
			"email":             email,
			"displayName":       displayName,
			"status":            status,
			"planName":          planName,
			"planEndsAt":        endsAt,
			"currency":          cur,
			"extraBalance":      amtOf(bal),
			"extraUsageEnabled": extraOn,
			"limited":           q.Limited,
			"window5h":          q.W5.json(cur),
			"window7d":          q.W7.json(cur),
			"recentOrders":      orders,
		})
		return string(res), supportToolAction{Tool: toolName, Label: "查询账号与配额", Summary: fmt.Sprintf("套餐 %s · 余额 %.2f · 近 5 笔订单 %d 条", planName, amtOf(bal), len(orders)), OK: true}, false

	case "toggle_extra_usage":
		if userID == "" || !cfg.AIAllowedTools["toggle_extra_usage"] {
			return `{"error":"无权执行此操作"}`, supportToolAction{Tool: toolName, Label: "切换额外用量", Summary: "未授权或未登录", OK: false}, false
		}
		en, ok := args["enabled"].(bool)
		if !ok {
			return `{"error":"缺少布尔参数 enabled"}`, supportToolAction{Tool: toolName, Label: "切换额外用量", Summary: "参数无效", OK: false}, false
		}
		patch, _ := json.Marshal(map[string]any{"extraUsage": en})
		if _, err := s.DB.Exec(ctx, `UPDATE users SET preferences = COALESCE(preferences,'{}'::jsonb) || $2::jsonb WHERE id=$1::uuid`, userID, patch); err != nil {
			return `{"error":"更新失败"}`, supportToolAction{Tool: toolName, Label: "切换额外用量", Summary: "更新失败", OK: false}, false
		}
		word := "已开启"
		if !en {
			word = "已关闭"
		}
		return fmt.Sprintf(`{"ok":true,"extraUsage":%v}`, en), supportToolAction{Tool: toolName, Label: "修改额外用量开关", Summary: word + "额外用量自动扣费", OK: true}, false

	case "update_user_preferences":
		if userID == "" || !cfg.AIAllowedTools["update_user_preferences"] {
			return `{"error":"无权执行此操作"}`, supportToolAction{Tool: toolName, Label: "更新个人偏好", Summary: "未授权或未登录", OK: false}, false
		}
		changed := []string{}
		if dn, ok := args["displayName"].(string); ok {
			dn = strings.TrimSpace(dn)
			if len([]rune(dn)) > 0 && len([]rune(dn)) <= 40 {
				_, _ = s.DB.Exec(ctx, `UPDATE users SET display_name=$2 WHERE id=$1::uuid`, userID, dn)
				changed = append(changed, "昵称")
			}
		}
		prefPatch := map[string]any{}
		if mem, ok := args["memory"].(bool); ok {
			prefPatch["memory"] = mem
			changed = append(changed, "记忆开关")
		}
		if sm, ok := args["searchMode"].(string); ok && (sm == "auto" || sm == "on" || sm == "off") {
			prefPatch["searchMode"] = sm
			changed = append(changed, "联网搜索模式")
		}
		if len(prefPatch) > 0 {
			b, _ := json.Marshal(prefPatch)
			_, _ = s.DB.Exec(ctx, `UPDATE users SET preferences = COALESCE(preferences,'{}'::jsonb) || $2::jsonb WHERE id=$1::uuid`, userID, b)
		}
		if len(changed) == 0 {
			return `{"ok":false,"message":"未提供有效的可修改字段"}`, supportToolAction{Tool: toolName, Label: "更新个人偏好", Summary: "无变更", OK: false}, false
		}
		summary := "已更新：" + strings.Join(changed, "、")
		return fmt.Sprintf(`{"ok":true,"updated":%q}`, summary), supportToolAction{Tool: toolName, Label: "更新个人偏好", Summary: summary, OK: true}, false

	case "sync_my_pending_order":
		if userID == "" || !cfg.AIAllowedTools["sync_my_pending_order"] {
			return `{"error":"仅登录用户可查询订单"}`, supportToolAction{Tool: toolName, Label: "网关查单", Summary: "未授权或未登录", OK: false}, false
		}
		outTradeNo, _ := args["outTradeNo"].(string)
		outTradeNo = strings.TrimSpace(outTradeNo)
		if outTradeNo == "" {
			return `{"error":"缺少订单号 outTradeNo"}`, supportToolAction{Tool: toolName, Label: "网关查单", Summary: "缺少订单号", OK: false}, false
		}
		var orderID, status string
		if err := s.DB.QueryRow(ctx, `SELECT id::text, status FROM payment_orders WHERE out_trade_no=$1 AND user_id=$2::uuid`, outTradeNo, userID).Scan(&orderID, &status); err != nil {
			return `{"error":"未在当前账号下找到该订单号"}`, supportToolAction{Tool: toolName, Label: "网关查单", Summary: "订单不存在", OK: false}, false
		}
		if status == "paid" {
			return `{"ok":true,"status":"paid","message":"该订单已支付并已到账"}`, supportToolAction{Tool: toolName, Label: "网关查单", Summary: "订单 " + outTradeNo + " 已支付到账", OK: true}, false
		}
		q, msg := s.syncOrderOnce(ctx, orderID, "query")
		paid := q != nil && q.Found && q.Paid
		res, _ := json.Marshal(map[string]any{"ok": true, "outTradeNo": outTradeNo, "paid": paid, "message": msg})
		sum := "查单完成：" + outTradeNo
		if paid {
			sum = "已确认支付并补发到账：" + outTradeNo
		} else if msg != "" {
			sum = msg
		}
		return string(res), supportToolAction{Tool: toolName, Label: "主动核对支付订单", Summary: sum, OK: true}, false

	case "escalate_to_human":
		summary, _ := args["summary"].(string)
		summary = strings.TrimSpace(summary)
		if summary == "" {
			summary = "用户咨询需要人工客服介入处理"
		}
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET handler_mode='human', status='waiting_human', handoff_summary=$2, unread_for_agent=unread_for_agent+1, updated_at=now()
			WHERE id=$1::uuid`, ticketID, summary)
		return `{"ok":true,"escalated":true}`, supportToolAction{Tool: toolName, Label: "转接人工客服", Summary: summary, OK: true}, true
	}
	return `{"error":"未知工具"}`, supportToolAction{Tool: toolName, Label: toolName, Summary: "未知工具", OK: false}, false
}

// runSupportAI 生成并落库一条 AI 客服回复（含最多 4 轮安全工具调用）。
// 每次回复先占限额（见 support_limits.go），用完则转人工；用量按实际调用记账。
func (s *Server) runSupportAI(ctx context.Context, ticketID, userID string, visitor supportVisitor, latestUserText string) (map[string]any, error) {
	ctx = context.WithoutCancel(ctx) // 上游已经在计费：对方关掉页面也要把回复存下、把用量记上（总时长由下面的超时限制）
	cfg := s.supportCfg(ctx)
	brandName, _ := s.brandConfig(ctx)["name"].(string)
	if brandName == "" {
		brandName = "Lunaris"
	}

	// 1. 用户明确要求转人工时，立即无缝转接人工队列，绝不强行拦截
	if wantsHumanTransfer(latestUserText) && s.canRequestHuman(ctx, ticketID, "ai") {
		summary := "用户主动请求转人工客服：" + trunc(strings.TrimSpace(latestUserText), 120)
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET handler_mode='human', status='waiting_human', handoff_summary=$2, unread_for_agent=unread_for_agent+1, updated_at=now()
			WHERE id=$1::uuid`, ticketID, summary)
		replyText := fmt.Sprintf("好的，已为你转接人工客服排队中。%s\n你可以继续补充订单号、截图描述或具体问题，客服接入后会第一时间看到全部记录。", cfg.WorkingHoursNote)
		return s.insertSupportMessage(ctx, ticketID, "ai", "ai", "智能客服", replyText, false, []supportToolAction{
			{Tool: "escalate_to_human", Label: "已转接人工队列", Summary: "等待人工客服接入", OK: true},
		})
	}

	// 2. 拉取会话最近 16 条公开历史
	msgs := []gateway.Message{}
	sysPrompt := fmt.Sprintf(`你是 %s 的官方智能客服助手，语气礼貌、简洁、专业、直接解决问题（中文回复，除非用户用英文）。
你可以调用系统提供的安全工具来读取真实平台状态、套餐方案、当前用户自己的账号配额与订单，并执行安全自助开关（开启/关闭额外用量、修改安全偏好、核对用户自己的待付订单）。
【重要红线】
1. 严禁虚构不存在的功能、价格或订单结果；需要查系统信息或账号数据时优先调用工具。
2. 严禁承诺或执行高敏感变更：包括退款、补发/修改积分余额、赠送/变更套餐、重置密码、审核/解封账号、签发补偿兑换码、重置 5h/7d 限额窗口。遇到这些诉求时，必须调用 escalate_to_human 工具转交人工客服，并向用户说明“已为你转接人工客服处理”。
3. 若问题复杂、报错无法排查或用户表达不满，主动调用 escalate_to_human 转人工。`, brandName)
	if strings.TrimSpace(cfg.KnowledgeBase) != "" {
		sysPrompt += "\n\n【平台知识库与服务政策】\n" + strings.TrimSpace(cfg.KnowledgeBase)
	}
	if userID == "" {
		sysPrompt += "\n\n【注意】当前咨询者为未登录访客，无法读取个人账号信息；如需排查具体账号/订单问题，请引导其登录或提供注册邮箱并转人工。"
	}
	msgs = append(msgs, gateway.Message{Role: "system", Content: sysPrompt})

	if rows, err := s.DB.Query(ctx, `
		SELECT sender_type, content FROM (
			SELECT sender_type, content, created_at FROM support_messages
			WHERE ticket_id=$1::uuid AND NOT internal_note AND sender_type IN ('user','guest','ai','agent')
			ORDER BY created_at DESC LIMIT 16
		) t ORDER BY created_at ASC`, ticketID); err == nil {
		for rows.Next() {
			var st, content string
			if rows.Scan(&st, &content) == nil && strings.TrimSpace(content) != "" {
				role := "user"
				if st == "ai" || st == "agent" {
					role = "assistant"
				}
				msgs = append(msgs, gateway.Message{Role: role, Content: content})
			}
		}
		rows.Close()
	}

	routes, mi, slug := s.pickSupportRoutes(ctx, cfg)
	if len(routes) == 0 {
		fallback := fmt.Sprintf("抱歉，智能客服模型暂未就绪，已自动为你转接人工客服队列。%s", cfg.WorkingHoursNote)
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET handler_mode='human', status='waiting_human', handoff_summary='AI 模型暂不可用，自动转人工', unread_for_agent=unread_for_agent+1, updated_at=now() WHERE id=$1::uuid`, ticketID)
		return s.insertSupportMessage(ctx, ticketID, "ai", "ai", "智能客服", fallback, false, []supportToolAction{
			{Tool: "escalate_to_human", Label: "自动转接人工", Summary: "AI 模型暂未就绪", OK: true},
		})
	}

	usageID, allowed, err := s.reserveSupportAI(ctx, cfg, ticketID, visitor)
	if err != nil || !allowed {
		if err != nil {
			slog.Error("AI 客服限额检查失败", "ticket", ticketID, "err", err)
		}
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET handler_mode='human', status='waiting_human', handoff_summary='AI 客服已达 24 小时上限，自动转人工', unread_for_agent=unread_for_agent+1, updated_at=now() WHERE id=$1::uuid`, ticketID)
		return s.insertSupportMessage(ctx, ticketID, "ai", "ai", "智能客服", "智能客服暂时无法继续回复，已为你转接人工客服。"+cfg.WorkingHoursNote, false, []supportToolAction{
			{Tool: "escalate_to_human", Label: "自动转接人工", Summary: "AI 客服回复次数已达上限", OK: true},
		})
	}
	run := &supportAIRun{id: usageID, slug: slug, price: mi.Price}
	runStatus := "error"
	defer func() { s.finishSupportAI(ctx, run, runStatus) }()

	tools := buildSupportTools(cfg, userID != "")
	rp, _ := titleReasoning(mi)
	actions := []supportToolAction{}
	var finalReply string
	runCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()

	for round := 0; round < 4; round++ {
		events := make(chan gateway.Event, 32)
		curMsgs := msgs
		go s.streamRouted(runCtx, routes, func(c routeCand, apiKey string) gateway.Request {
			return gateway.Request{
				BaseURL:   c.BaseURL,
				APIKey:    apiKey,
				Model:     c.Upstream,
				Messages:  curMsgs,
				Tools:     tools,
				MaxTokens: 1200,
				Reasoning: rp,
			}
		}, events)

		var sb strings.Builder
		var calls []gateway.ToolCall
		var streamErr error
		var seen usageCounts
		usageSeen, reasoning := false, ""
		for e := range events {
			run.upc.add(e)
			reasoning += e.Reasoning
			if e.Usage != nil {
				usageSeen = true
				seen = usageCounts{In: e.Usage.Input, Out: e.Usage.Output, Cached: e.Usage.CachedInput, CacheWrite: e.Usage.CacheWrite}
			}
			if e.Err != nil && streamErr == nil {
				streamErr = e.Err
			}
			sb.WriteString(e.Text)
			if len(e.ToolCalls) > 0 {
				calls = append(calls, e.ToolCalls...)
			}
		}

		output := reasoning + sb.String()
		for _, c := range calls {
			output += c.Function.Name + c.Function.Arguments
		}
		run.addRound(seen, usageSeen, curMsgs, output)

		text := strings.TrimSpace(sb.String())
		if i := strings.LastIndex(text, "</think>"); i >= 0 {
			text = strings.TrimSpace(text[i+len("</think>"):])
		}
		if streamErr != nil && text == "" && len(calls) == 0 {
			break
		}
		if len(calls) == 0 {
			finalReply = text
			if text != "" {
				runStatus = "done"
			}
			break
		}

		msgs = append(msgs, gateway.Message{Role: "assistant", Content: text, ToolCalls: calls})
		for _, tc := range calls {
			outJSON, act, _ := s.execSupportTool(runCtx, ticketID, userID, tc.Function.Name, tc.Function.Arguments, cfg)
			actions = append(actions, act)
			msgs = append(msgs, gateway.Message{Role: "tool", ToolCallID: tc.ID, Content: outJSON})
		}
	}

	if strings.TrimSpace(finalReply) == "" {
		finalReply = "我已收到你的问题。当前需要人工客服进一步为你核实处理，已为你加入人工队列，请稍候。"
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET handler_mode='human', status='waiting_human', unread_for_agent=unread_for_agent+1, updated_at=now() WHERE id=$1::uuid`, ticketID)
	}
	return s.insertSupportMessage(ctx, ticketID, "ai", "ai", "智能客服", finalReply, false, actions)
}

func (s *Server) insertSupportMessage(ctx context.Context, ticketID, senderType, senderID, senderName, content string, internalNote bool, actions []supportToolAction) (map[string]any, error) {
	if actions == nil {
		actions = []supportToolAction{}
	}
	ab, _ := json.Marshal(actions)
	var id string
	var createdAt time.Time
	err := s.DB.QueryRow(ctx, `
		INSERT INTO support_messages (ticket_id, sender_type, sender_id, sender_name, content, internal_note, tool_actions)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7::jsonb)
		RETURNING id::text, created_at`,
		ticketID, senderType, senderID, senderName, content, internalNote, ab).Scan(&id, &createdAt)
	if err != nil {
		return nil, err
	}
	if !internalNote {
		preview := trunc(strings.ReplaceAll(strings.TrimSpace(content), "\n", " "), 120)
		incAgent, incUser := 0, 0
		if senderType == "user" || senderType == "guest" {
			incAgent = 1
		} else if senderType == "ai" || senderType == "agent" {
			incUser = 1
		}
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET last_message_preview=$2, last_message_at=now(), updated_at=now(),
			    unread_for_agent=unread_for_agent+$3, unread_for_user=unread_for_user+$4
			WHERE id=$1::uuid`, ticketID, preview, incAgent, incUser)
	}
	return map[string]any{
		"id":           id,
		"ticketId":     ticketID,
		"senderType":   senderType,
		"senderId":     senderID,
		"senderName":   senderName,
		"content":      content,
		"internalNote": internalNote,
		"toolActions":  actions,
		"createdAt":    createdAt,
	}, nil
}
