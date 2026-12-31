package httpapi

import (
	"context"
	"encoding/json"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"net/http"
	"slices"
	"strings"
)

// 客服系统公共定义：细粒度权限字典、预设角色模板、平台客服设置（settings.support）。

type supportPermSpec struct {
	Key         string `json:"key"`
	Group       string `json:"group"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Risk        string `json:"risk"` // low | medium | high
}

var supportPermissionCatalog = []supportPermSpec{
	// 会话与工单
	{Key: "ticket:view_all", Group: "会话与工单", Label: "查看全部工单", Description: "查看所有坐席负责及 AI 处理中的会话（关闭时仅看待认领队列与自己的会话）", Risk: "low"},
	{Key: "ticket:reply", Group: "会话与工单", Label: "回复会话与内部备注", Description: "向用户发送客服消息，以及在工单内留下仅客服可见的内部备注", Risk: "low"},
	{Key: "ticket:assign", Group: "会话与工单", Label: "认领、转派与结单", Description: "认领待接入会话、转派给其他坐席、标记解决或重新打开工单", Risk: "low"},
	{Key: "ticket:ai_toggle", Group: "会话与工单", Label: "切换 AI / 人工模式", Description: "在 AI 自动回复与人工接管之间自由切换会话处理模式", Risk: "low"},

	// 用户信息排查
	{Key: "user:read", Group: "客户信息排查", Label: "查看用户档案与配额", Description: "查看用户邮箱、状态、当前套餐、5h/7d 滚动窗口占用与额外用量余额", Risk: "low"},
	{Key: "user:view_orders", Group: "客户信息排查", Label: "查看订单与兑换记录", Description: "查看用户近期在线支付订单状态与兑换码使用历史", Risk: "low"},
	{Key: "user:view_usage", Group: "客户信息排查", Label: "查看近期调用消耗", Description: "查看用户近期模型请求明细与报错记录，便于排查故障", Risk: "low"},

	// 账号与额度处置
	{Key: "user:reset_limits", Group: "账号与额度处置", Label: "重置 5h / 7d 限额窗口", Description: "立即清空用户的 5 小时与 7 天滚动金额窗口计数", Risk: "medium"},
	{Key: "user:adjust_credits", Group: "账号与额度处置", Label: "调整额外用量积分", Description: "为用户补发或扣减额外用量余额（受管理员设定的单次上限约束）", Risk: "high"},
	{Key: "user:manage_plan", Group: "账号与额度处置", Label: "变更 / 赠送套餐", Description: "为用户开通、延期或切换会员套餐档位（受单次最大天数约束）", Risk: "high"},
	{Key: "user:reset_password", Group: "账号与额度处置", Label: "重置用户临时密码", Description: "为用户生成一次性临时密码，并强制下次登录修改密码", Risk: "high"},
	{Key: "user:toggle_status", Group: "账号与额度处置", Label: "审核 / 停用 / 启用用户", Description: "通过待审核注册用户，或停用/恢复异常账号", Risk: "high"},

	// 支付与补偿
	{Key: "order:sync", Group: "支付与补偿", Label: "网关查单与补发", Description: "向支付网关发起主动查单，确认已付款后触发自动补发", Risk: "medium"},
	{Key: "code:issue_comp", Group: "支付与补偿", Label: "签发单张补偿兑换码", Description: "生成单张一次性补偿码（积分 / 套餐 / 重置卡），自动记入审计", Risk: "high"},

	// 知识库与话术
	{Key: "kb:manage", Group: "知识库与话术", Label: "管理快捷话术", Description: "新增、编辑或删除客服工作台共享的快捷回复模板", Risk: "low"},
}

type supportRolePreset struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

var supportRolePresets = []supportRolePreset{
	{
		ID:          "l1",
		Name:        "初级客服 (L1)",
		Description: "负责一线答疑、认领转派、查订单与重置限额，不含余额/套餐/改密等高敏操作",
		Permissions: []string{"ticket:reply", "ticket:assign", "ticket:ai_toggle", "user:read", "user:view_orders", "user:reset_limits"},
	},
	{
		ID:          "l2",
		Name:        "高级客服 (L2)",
		Description: "可查看全量工单与用量明细、补发积分、网关补单、重设临时密码与发补偿码",
		Permissions: []string{"ticket:view_all", "ticket:reply", "ticket:assign", "ticket:ai_toggle", "user:read", "user:view_orders", "user:view_usage", "user:reset_limits", "user:adjust_credits", "user:reset_password", "order:sync", "code:issue_comp"},
	},
	{
		ID:          "lead",
		Name:        "客服主管 (Lead)",
		Description: "拥有客服工作台全部授权（含套餐变更、账号启停与快捷话术维护）",
		Permissions: allSupportPermKeys(),
	},
}

func allSupportPermKeys() []string {
	out := make([]string, 0, len(supportPermissionCatalog))
	for _, p := range supportPermissionCatalog {
		out = append(out, p.Key)
	}
	return out
}

func validSupportPermSet() map[string]bool {
	m := make(map[string]bool, len(supportPermissionCatalog))
	for _, p := range supportPermissionCatalog {
		m[p.Key] = true
	}
	return m
}

func sanitizeSupportPerms(in []string) []string {
	valid := validSupportPermSet()
	out := make([]string, 0, len(in))
	for _, k := range in {
		k = strings.TrimSpace(k)
		if valid[k] && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// supportSettings 存放在 settings.support，由平台管理员配置。
type supportSettings struct {
	AIRepliesBeforeHuman   int             `json:"aiRepliesBeforeHuman"`
	Enabled                bool            `json:"enabled"`                // 是否展示全站联系客服入口
	GuestEnabled           bool            `json:"guestEnabled"`           // 是否允许未登录访客（官网/登录页）发起咨询
	AIEnabled              bool            `json:"aiEnabled"`              // 新会话默认由 AI 客服首轮回复
	GuestAIEnabled         *bool           `json:"guestAiEnabled"`         // 未登录访客是否也由 AI 接待（未设置 = 是）
	AIDailyPerVisitor      int             `json:"aiDailyPerVisitor"`      // 每人 24 小时内 AI 回复次数上限（访客按 IP；0 = 默认）
	AIDailyTotal           int             `json:"aiDailyTotal"`           // 24 小时 AI 回复总次数上限，访客与登录用户分别计算（0 = 默认）
	AIDailyBudget          float64         `json:"aiDailyBudget"`          // 24 小时 AI 花费上限（计费币种），访客与登录用户分别计算（0 = 默认）
	AIModel                string          `json:"aiModel"`                // 指定 AI 客服模型 slug（留空自动取平台默认对话模型）
	WelcomeMessage         string          `json:"welcomeMessage"`         // 欢迎语
	WorkingHoursNote       string          `json:"workingHoursNote"`       // 人工服务时间提示
	KnowledgeBase          string          `json:"knowledgeBase"`          // 管理员维护的 FAQ / 政策说明，注入 AI 客服提示词
	AIAllowedTools         map[string]bool `json:"aiAllowedTools"`         // 允许 AI 调用的安全工具开关
	AgentMaxCreditAdjust   float64         `json:"agentMaxCreditAdjust"`   // 客服单次可调整额外用量上限（元，0=默认 50）
	AgentMaxPlanDays       int             `json:"agentMaxPlanDays"`       // 客服单次可赠送/延长套餐最大天数（0=默认 31）
	AvatarRequireApproval  bool            `json:"avatarRequireApproval"`  // 客服自助更换头像是否需要管理员审批
	CustomAvatarGalleryURL string          `json:"customAvatarGalleryUrl"` // 可选自定义互联网头像库 API 地址（HTTPS）
	// 邮件客服自动化 + Cloudflare Email Worker 接入配置
	EmailInboundEnabled    bool            `json:"emailInboundEnabled"`              // 是否启用邮件客服入站自动化
	EmailWebhookSecretEnc  string          `json:"emailWebhookSecretEnc,omitempty"`  // 加密存储的 HMAC-SHA256 密钥（对外返回时清空）
	EmailWebhookSecret     string          `json:"emailWebhookSecret,omitempty"`     // 管理员写入新密钥时传入（只写不读）
	HasEmailWebhookSecret  bool            `json:"hasEmailWebhookSecret"`            // 前端展示密钥是否已配置
	SupportFromEmail       string          `json:"supportFromEmail"`                 // 客服发信/回信地址，默认 support@lunariscloud.com
	SupportFromName        string          `json:"supportFromName"`                  // 客服发信名称，默认 Lunaris Support
	ResendAPIKeyEnc        string          `json:"resendApiKeyEnc,omitempty"`        // 可选 Resend REST API Key（加密存储；留空复用平台 SMTP）
	ResendAPIKey           string          `json:"resendApiKey,omitempty"`           // 管理员写入新 Resend Key（只写不读）
	HasResendAPIKey        bool            `json:"hasResendApiKey"`                  // 前端展示 Resend Key 是否已配置
	EmailIntentThreshold   float64         `json:"emailIntentThreshold"`             // 意图转人工置信度阈值（默认 0.75）
	EmailHumanNotifyTo     string          `json:"emailHumanNotifyTo"`               // 转人工时可选人工提醒邮箱
	EmailAutoReplyEnabled  *bool           `json:"emailAutoReplyEnabled"`            // 是否自动发邮件回复（默认 true）
}

var defaultSupportAITools = map[string]bool{
	"get_system_status":        true,
	"get_available_plans":      true,
	"get_user_account_summary": true,
	"toggle_extra_usage":       true,
	"update_user_preferences":  true,
	"sync_my_pending_order":    true,
}

// 计费关闭时的欢迎语：不提套餐、订单与退款
const supportWelcomeNoBilling = "你好！我可以帮你排查登录、下载和使用中的问题。请不要发送密码或验证码。"

func defaultSupportSettings() supportSettings {
	tools := make(map[string]bool, len(defaultSupportAITools))
	for k, v := range defaultSupportAITools {
		tools[k] = v
	}
	return supportSettings{
		Enabled:      true,
		GuestEnabled: true,
		AIEnabled:    true, AIRepliesBeforeHuman: 2,
		AIDailyPerVisitor:    supportAIPerVisitorDefault,
		AIDailyTotal:         supportAIPerDayDefault,
		AIDailyBudget:        supportAIBudgetDefault,
		AIModel:              "",
		WelcomeMessage:       "你好！我可以帮你查询套餐、核对订单或排查使用中的问题。请不要发送密码或验证码。",
		WorkingHoursNote:     "人工客服在线时会尽快接入；非工作时段留言也会完整保留，坐席上线后第一时间处理。",
		KnowledgeBase:        "",
		AIAllowedTools:       tools,
		AgentMaxCreditAdjust: 100,
		AgentMaxPlanDays:     31,
		SupportFromEmail:     "support@lunariscloud.com",
		SupportFromName:      "Lunaris Support",
		EmailIntentThreshold: 0.75,
	}
}

func (s *Server) supportCfg(ctx context.Context) supportSettings {
	cfg := defaultSupportSettings()
	if s.DB == nil {
		return cfg
	}
	var raw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='support'`).Scan(&raw) == nil {
		saved := supportSettings{AIRepliesBeforeHuman: cfg.AIRepliesBeforeHuman}
		if json.Unmarshal(raw, &saved) == nil {
			cfg.Enabled = saved.Enabled
			cfg.GuestEnabled = saved.GuestEnabled
			cfg.AIEnabled = saved.AIEnabled
			cfg.AIRepliesBeforeHuman = saved.AIRepliesBeforeHuman
			cfg.GuestAIEnabled = saved.GuestAIEnabled
			if saved.AIDailyPerVisitor > 0 {
				cfg.AIDailyPerVisitor = saved.AIDailyPerVisitor
			}
			if saved.AIDailyTotal > 0 {
				cfg.AIDailyTotal = saved.AIDailyTotal
			}
			if saved.AIDailyBudget > 0 {
				cfg.AIDailyBudget = saved.AIDailyBudget
			}
			cfg.AIModel = strings.TrimSpace(saved.AIModel)
			if strings.TrimSpace(saved.WelcomeMessage) != "" {
				cfg.WelcomeMessage = saved.WelcomeMessage
			}
			if strings.TrimSpace(saved.WorkingHoursNote) != "" {
				cfg.WorkingHoursNote = saved.WorkingHoursNote
			}
			cfg.KnowledgeBase = saved.KnowledgeBase
			if saved.AIAllowedTools != nil {
				for k := range defaultSupportAITools {
					if v, ok := saved.AIAllowedTools[k]; ok {
						cfg.AIAllowedTools[k] = v
					}
				}
			}
			if saved.AgentMaxCreditAdjust > 0 {
				cfg.AgentMaxCreditAdjust = saved.AgentMaxCreditAdjust
			}
			if saved.AgentMaxPlanDays > 0 {
				cfg.AgentMaxPlanDays = saved.AgentMaxPlanDays
			}
			cfg.AvatarRequireApproval = saved.AvatarRequireApproval
			cfg.CustomAvatarGalleryURL = strings.TrimSpace(saved.CustomAvatarGalleryURL)
			cfg.EmailInboundEnabled = saved.EmailInboundEnabled
			cfg.EmailWebhookSecretEnc = saved.EmailWebhookSecretEnc
			if strings.TrimSpace(saved.SupportFromEmail) != "" {
				cfg.SupportFromEmail = strings.TrimSpace(saved.SupportFromEmail)
			}
			if strings.TrimSpace(saved.SupportFromName) != "" {
				cfg.SupportFromName = strings.TrimSpace(saved.SupportFromName)
			}
			cfg.ResendAPIKeyEnc = saved.ResendAPIKeyEnc
			if saved.EmailIntentThreshold > 0 && saved.EmailIntentThreshold <= 1 {
				cfg.EmailIntentThreshold = saved.EmailIntentThreshold
			}
			cfg.EmailHumanNotifyTo = strings.TrimSpace(saved.EmailHumanNotifyTo)
			cfg.EmailAutoReplyEnabled = saved.EmailAutoReplyEnabled
		}
	}
	if cfg.EmailAutoReplyEnabled == nil {
		on := true
		cfg.EmailAutoReplyEnabled = &on
	}
	cfg.HasEmailWebhookSecret = cfg.EmailWebhookSecretEnc != "" || strings.TrimSpace(envOr("LUNARIS_EMAIL_WEBHOOK_SECRET", "")) != ""
	cfg.HasResendAPIKey = cfg.ResendAPIKeyEnc != "" || strings.TrimSpace(envOr("LUNARIS_RESEND_API_KEY", "")) != ""
	if cfg.SupportFromEmail == "" {
		cfg.SupportFromEmail = envOr("LUNARIS_SUPPORT_FROM_EMAIL", "support@lunariscloud.com")
	}
	if cfg.GuestAIEnabled == nil {
		on := true
		cfg.GuestAIEnabled = &on
	}
	if s.billingCfg(ctx).Disabled { // 没有套餐可查：不向用户提起，也不给 AI 相关工具
		if cfg.WelcomeMessage == defaultSupportSettings().WelcomeMessage {
			cfg.WelcomeMessage = supportWelcomeNoBilling
		}
		for _, k := range []string{"get_available_plans", "toggle_extra_usage", "sync_my_pending_order"} {
			cfg.AIAllowedTools[k] = false
		}
	}
	return cfg
}

func (s *Server) supportPublicBootstrap(w http.ResponseWriter, ctx context.Context) map[string]any {
	cfg := s.supportCfg(ctx)
	var onlineCount int
	if s.DB != nil {
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM support_agents WHERE status='active' AND online`).Scan(&onlineCount)
	}
	return map[string]any{
		"enabled":              cfg.Enabled,
		"guestEnabled":         cfg.GuestEnabled,
		"aiEnabled":            cfg.AIEnabled,
		"guestAiEnabled":       cfg.aiFor(true),
		"aiRepliesBeforeHuman": cfg.AIRepliesBeforeHuman,
		"welcomeMessage":       i18n.For(w, cfg.WelcomeMessage), // 默认文案有英文；管理员自己写的原样显示
		"workingHoursNote":     i18n.For(w, cfg.WorkingHoursNote),
		"onlineAgents":         onlineCount,
	}
}
