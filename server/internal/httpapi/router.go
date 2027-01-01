// Package httpapi 组装 HTTP 路由与处理器。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"github.com/lunaris-ai/lunaris/server/internal/storage"
)

type Deps struct {
	Version string
	DB      *pgxpool.Pool // 为空时只提供 health（用于测试与未配置数据库的启动）
	Signer  *auth.Signer
	Vault   *auth.Vault
	// 允许 MCP 等出站请求连接内网地址，仅用于本地开发与测试
	AllowPrivateNet bool
	// TitleFollowChatModel：没有配置“标题生成”默认模型时，用本轮对话的模型起标题（不扣费）。关闭则只截取首句。
	TitleFollowChatModel bool
	// RequireSetup：空实例必须走初始化向导（不再让第一个注册的人自动成为管理员），向导提交需带 SetupToken。
	RequireSetup bool
	SetupToken   string
	// TrustedProxies：除回环外，还相信哪些对端给出的 X-Forwarded-For（见 client_ip.go）
	TrustedProxies []netip.Prefix
	// SourceURL：本站所用版本的源代码地址，界面“下载客户端”页显示
	SourceURL string
	// 多集群部署元信息：节点角色（all | api | worker）、所属集群名与区域
	NodeRole    string
	ClusterName string
	NodeRegion  string
}

type Server struct {
	Deps
	redeemFails  *failTracker
	limiter      *rateLimiter
	live         liveWork
	instanceID   string   // 本进程的标识，见 interrupted.go
	approvals    sync.Map // chatID:callID → *approval
	hub          hub
	taskSem      chan struct{} // 定时任务全局并发上限
	taskWG       sync.WaitGroup
	tg           threadGate    // 进行中的生成与子线程名额
	conc         concGate      // 每个用户进行中的生成数（套餐并发限制）
	imgSem       chan struct{} // 图片生成全局并发上限
	vidSem       chan struct{} // 视频轮询全局并发上限
	kbSem        chan struct{} // 知识库文档处理并发上限（见 kb.go）
	embedDims    sync.Map      // 向量模型 slug → 最近一次返回的维度（见 kb.go）
	genCancels   sync.Map      // 生成任务 id → cancel func
	genWG        sync.WaitGroup
	bill         billingCache      // settings.billing 的短时缓存
	payReconBusy atomic.Bool       // 支付对账正在进行，防止两轮重叠
	extBusy      atomic.Bool       // 外部订单补查正在进行
	extAPI       map[string]string // 测试用：替换网关 API 地址
	syncWG       sync.WaitGroup
	gh           ghCache   // GitHub 响应的内存缓存（市场 / 扫描）
	mailq        mailQueue // 验证码等邮件的发送队列（mailq.go）
	setupFails   *failTracker
	loginFails   *failTracker // 登录 / 验证码失败：按邮箱计（auth_email.go）
	loginIPFail  *failTracker // 登录 / 验证码失败：按 IP 计
	jwks         jwksCache        // OIDC 公钥缓存（oauth.go）
	vid          videoRuntime                     // 视频理解：媒体组件检测、本机处理并发、进行中任务（videos.go）
	store        atomic.Pointer[storage.Manager] // 插件化对象存储（本地磁盘 / S3 / Cloudflare R2 / OSS / COS / MinIO），并发安全
	draining     atomic.Bool                      // 优雅摘流状态（/readyz 立即返回 503）
	activeReqs   atomic.Int64     // 当前处理中的 HTTP 请求数
	activeJobs   atomic.Int64     // 当前执行中的异步任务数
	asyncWake    chan struct{}    // 异步队列即时唤醒信号
	genWake      chan struct{}    // 分布式生成队列即时唤醒信号
}

// NewRouter 只返回路由（测试用）；NewRouterWithBackground 另外返回需要在后台运行的任务（节点健康检查、沙箱回收）。
func NewRouter(d Deps) http.Handler {
	h, _ := NewRouterWithBackground(d)
	return h
}

func NewRouterWithBackground(d Deps) (http.Handler, func(context.Context)) {
	_, h, bg := buildServer(d)
	return h, bg
}

// NewServerWithBackground 返回 Server 实例、路由与后台循环（便于主进程注册优雅摘流 BeginDrain）。
func NewServerWithBackground(d Deps) (*Server, http.Handler, func(context.Context)) {
	return buildServer(d)
}

func buildServer(d Deps) (*Server, http.Handler, func(context.Context)) {
	s := &Server{Deps: d, instanceID: uuid.NewString(), redeemFails: newFailTracker(5, 15*time.Minute), limiter: newRateLimiter(), taskSem: make(chan struct{}, maxTaskConcurrent),
		imgSem: make(chan struct{}, maxImageJobs), vidSem: make(chan struct{}, maxVideoJobs), kbSem: make(chan struct{}, 2),
		loginFails: newFailTracker(loginFailsPerEmail, loginFailWindow), setupFails: newFailTracker(10, 15*time.Minute), loginIPFail: newFailTracker(loginFailsPerIP, loginFailWindow),
		asyncWake: make(chan struct{}, 1), genWake: make(chan struct{}, 1)}
	s.initStorage(context.Background())
	r := chi.NewRouter()
	r.Use(middleware.RequestID, realIP(d.TrustedProxies), middleware.Recoverer, s.trackRequest, i18n.Middleware, withClient)
	r.Get("/healthz", s.healthzHandler)
	r.Get("/readyz", s.readyzHandler)
	if d.DB != nil {
		// 托管站点公开/鉴权访问路径：/s/{slug}
		r.Get("/s/{slug}", s.serveHostedSite)
		r.Head("/s/{slug}", s.serveHostedSite)
		r.Get("/s/{slug}/*", s.serveHostedSite)
		r.Head("/s/{slug}/*", s.serveHostedSite)
		// Cloudflare Email Worker 入站邮件客服 Webhook
		r.Post("/api/webhooks/email-inbound", s.handleEmailInboundWebhook)
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": d.Version})
		})
		r.Get("/healthz", s.healthzHandler)
		r.Get("/readyz", s.readyzHandler)
		if d.DB == nil {
			r.Get("/bootstrap", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{
					"brand": map[string]any{"name": "Lunaris"}, "registration": "open", "modelsConfigured": false,
				})
			})
			return
		}
		r.Get("/bootstrap", s.bootstrap)
		r.Get("/branding", s.publicBrand)
		r.Get("/site/plans", s.sitePlans) // 官网套餐（公开，见 plan_site.go）
		r.Get("/setup/status", s.setupStatus)
		r.Post("/setup/complete", s.setupComplete)
		r.Get("/brand/assets/{id}", s.serveBrandAsset)
		r.Head("/brand/assets/{id}", s.serveBrandAsset)
		r.Post("/webhooks/renewal/stripe", s.renewalHook)
		r.Post("/webhooks/office/dingtalk", s.dingInbound)
		r.Post("/webhooks/email-inbound", s.handleEmailInboundWebhook)
		r.Post("/webhooks/card-platform/{id}", s.handleIntegrationWebhook)
		r.Post("/webhooks/payment/{provider}/{id}", s.handleIntegrationWebhook)
		r.Get("/webhooks/payment/{provider}/{id}", s.handleIntegrationWebhook)
		// 访客客服（官网 / 登录页未登录咨询）与客服头像公开读取
		r.Get("/support/avatars/{id}", s.serveSupportAvatar)
		r.Head("/support/avatars/{id}", s.serveSupportAvatar)
		r.Get("/support/avatar-proxy", s.serveSupportAvatarProxy)
		r.Post("/support/guest/tickets", s.guestCreateSupportTicket)
		r.Get("/support/guest/tickets/{id}", s.guestGetSupportTicket)
		r.Post("/support/guest/tickets/{id}/messages", s.guestSendSupportMessage)
		r.Post("/support/guest/tickets/{id}/escalate", s.guestEscalateSupportTicket)
		// 独立企业内部门户统一登录（管理员 / 运营 / 客服坐席统一认证入口）
		r.Post("/portal/auth/login", s.portalLogin)
		// 独立客服工作台登录与专属鉴权路由（与普通用户账号体系完全隔离）
		r.Post("/support-desk/auth/login", s.supportDeskLogin)
		r.Route("/support-desk", func(r chi.Router) {
			r.Use(s.requireSupportAuth)
			r.Get("/me", s.supportDeskMe)
			r.Patch("/me/status", s.supportDeskSetStatus)
			r.Post("/me/password", s.supportDeskChangePassword)
			r.Post("/me/avatar", s.supportDeskUploadAvatar)
			r.Post("/me/avatar/from-url", s.supportDeskSetAvatarFromURL)
			r.Delete("/me/avatar", s.supportDeskDeleteAvatar)
			r.Get("/avatar-gallery", s.supportAvatarGalleryHandler)
			r.Get("/agents", s.supportDeskListAgents)
			r.Get("/tickets", s.supportDeskListTickets)
			r.Get("/tickets/{id}", s.supportDeskGetTicket)
			r.With(requireSupportPerm("ticket:assign")).Post("/tickets/{id}/claim", s.supportDeskClaimTicket)
			r.With(requireSupportPerm("ticket:reply")).Post("/tickets/{id}/messages", s.supportDeskReplyTicket)
			r.Patch("/tickets/{id}", s.supportDeskPatchTicket)
			r.Get("/users/{userId}/context", s.supportDeskUserContext)
			r.With(requireSupportPerm("user:reset_limits")).Post("/users/{userId}/reset-limits", s.supportDeskResetLimits)
			r.With(requireSupportPerm("user:adjust_credits")).Post("/users/{userId}/adjust-credits", s.supportDeskAdjustCredits)
			r.With(requireSupportPerm("user:manage_plan")).Post("/users/{userId}/plan", s.supportDeskGrantPlan)
			r.With(requireSupportPerm("user:reset_password")).Post("/users/{userId}/reset-password", s.supportDeskResetPassword)
			r.With(requireSupportPerm("user:toggle_status")).Post("/users/{userId}/status", s.supportDeskToggleUserStatus)
			r.With(requireSupportPerm("order:sync")).Post("/orders/{orderId}/sync", s.supportDeskSyncOrder)
			r.With(requireSupportPerm("code:issue_comp")).Post("/comp-code", s.supportDeskIssueCompCode)
			r.Get("/quick-replies", s.listSupportQuickReplies)
			r.With(requireSupportPerm("kb:manage")).Post("/quick-replies", s.createSupportQuickReply)
			r.With(requireSupportPerm("kb:manage")).Patch("/quick-replies/{id}", s.updateSupportQuickReply)
			r.With(requireSupportPerm("kb:manage")).Delete("/quick-replies/{id}", s.deleteSupportQuickReply)
			r.With(requireSupportPerm("kb:manage")).Post("/quick-replies/restore-presets", s.restoreSupportPresetTemplates)
		})
		r.Post("/auth/identify", s.authIdentify)
		r.Post("/auth/register", s.register)
		r.Post("/auth/login", s.login)
		r.Post("/auth/refresh", s.refresh)
		r.Post("/auth/logout", s.logout)
		r.Get("/avatars/{publicId}", s.serveAvatar) // 头像公开读取（随机 ID，见 avatar.go）
		r.Head("/avatars/{publicId}", s.serveAvatar)
		r.Get("/invites/{code}", s.publicInvite)       // 注册页校验邀请码（公开，见 invites.go）
		r.Get("/shares/{token}", s.getPublicChatShare) // 公开只读对话分享快照（见 chat_share.go）
		r.Get("/sites/view/{slug}", s.serveHostedSite)
		r.Head("/sites/view/{slug}", s.serveHostedSite)
		r.Get("/sites/view/{slug}/*", s.serveHostedSite)
		r.Head("/sites/view/{slug}/*", s.serveHostedSite)
		s.authExtraPublicRoutes(r)                     // 邮箱验证码、找回密码、第三方登录（auth_routes.go）
		// 客户端更新：公开接口，不需要登录
		r.Get("/downloads", s.listDownloads)
		r.Get("/updates/{platform}/latest", s.checkUpdate)
		r.Get("/updates/windows/latest.yml", s.latestYML)
		r.Get("/updates/macos/latest-mac.yml", s.latestMacYML)
		r.Get("/updates/{platform}/files/{name}", s.downloadReleaseFile)
		r.Get(`/updates/windows/{name:.+\.(?:exe|blockmap|zip|msi)}`, s.downloadReleaseFile) // 兼容旧版 latest.yml 相对文件名下载
		r.Get(`/updates/macos/{name:.+\.(?:zip|dmg|blockmap)}`, s.downloadMacReleaseFile)    // 兼容 macOS latest-mac.yml 相对文件名下载
		r.Get("/ws", s.handleWS)                                                             // 桌面端 WebSocket，自行鉴权（见 api/ws.md）
		s.agentPublicRoutes(r)                                                               // 代理令牌刷新与设备码授权（公开，见 agent_tokens.go）
		s.payPublicRoutes(r)                                                                 // 支付回调与跳转（公开，严格验签，见 payments_admin.go）
		s.mediaWorkerRoutes(r)                                                               // 远端媒体处理节点的内部接口（worker 令牌认证，见 videos_worker.go）

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth, s.teamPlanGuard) // teamPlanGuard：团队没有有效套餐时只读（team_plan.go）
			r.Get("/me", s.me)
			r.Post("/portal/support-token", s.portalSupportToken)
			r.Get("/me/plan", s.myPlan)
			r.Get("/me/invite", s.myInvite)
			r.Patch("/me", s.patchMe)
			r.Post("/me/avatar", s.uploadAvatar)
			r.Delete("/me/avatar", s.deleteAvatar)
			r.Post("/me/password", s.changePassword)
			r.Get("/me/2fa", s.get2FAStatus)
			r.Post("/me/2fa/setup", s.setup2FA)
			r.Post("/me/2fa/enable", s.enable2FA)
			r.Post("/me/2fa/disable", s.disable2FA)
			s.authExtraMeRoutes(r)
			r.Delete("/me", s.deleteMe)
			r.Get("/me/export", s.exportMe)
			r.Post("/me/reflect", s.reflect)
			r.Get("/me/reflect/stats", s.reflectStats)
			r.Get("/me/default-models", s.getDefaultModels)
			r.Get("/me/reflections", s.listReflections)
			r.Delete("/me/reflections/{id}", s.deleteReflection)
			r.Get("/billing/recurring", s.recurring)
			r.Post("/billing/recurring", s.recurring)
			r.Get("/billing/history", s.billingHistory)
			r.Get("/me/gifts", s.operatorGifts)
			r.Get("/me/office", s.myOffice)
			r.Post("/me/office", s.myOffice)
			r.Delete("/me/office", s.myOffice)
			r.Get("/me/reviews", s.officeReviews)
			r.Post("/me/reviews", s.officeReviews)
			r.Get("/me/ops-access", func(w http.ResponseWriter, r *http.Request) {
				c := claimsOf(r)
				var p protection
				keys := []string{}
				if c.PlatformRole == "ops" && s.loadSetting(r.Context(), protectionKey, &p) {
					keys = append(keys, p.Grants[c.UserID]...)
				}
				writeJSON(w, 200, keys)
			})
			r.Get("/usage/summary", s.usageSummary)
			r.Post("/speech", s.speech)
			r.Delete("/memories", s.clearMemories)
			r.Delete("/chats", s.deleteAllChats)
			r.Post("/artifacts/{chatId}/{identifier}/share", s.shareArtifact)
			r.Delete("/artifacts/shared/{id}", s.deleteSharedArtifact)
			r.Get("/plugins", s.listPlugins)
			r.Post("/plugins/{id}/install", s.installPlugin)
			r.Delete("/plugins/{id}/install", s.uninstallPlugin)
			r.Get("/design-systems", s.listDesigns)
			r.Post("/design-systems", s.createDesign)
			r.Get("/design-systems/{id}", s.getDesign)
			r.Patch("/design-systems/{id}", s.patchDesign)
			r.Delete("/design-systems/{id}", s.deleteDesign)
			r.Get("/chats/{id}/design-system", s.getChatDesign)
			r.Put("/chats/{id}/design-system", s.setChatDesign)
			r.Get("/projects/{id}/design-system", s.getProjectDesign)
			r.Put("/projects/{id}/design-system", s.setProjectDesign)
			r.Get("/models", s.listModels)
			s.mediaRoutes(r)
			r.Post("/transcribe", s.transcribe)
			s.videoRoutes(r) // 视频理解（videos_api.go）
			r.Get("/tasks", s.listTasks)
			r.Post("/tasks", s.createTask)
			r.Get("/tasks/templates", s.taskTemplates)
			r.Patch("/tasks/{id}", s.patchTask)
			r.Delete("/tasks/{id}", s.deleteTask)
			r.Post("/tasks/{id}/run", s.runTaskNow)
			r.Get("/tasks/{id}/runs", s.listTaskRuns)
			r.Put("/me/preferences", s.putPreferences)
			r.Get("/me/personalization", s.getPersonalization)
			r.Put("/me/personalization", s.putPersonalization)
			r.Delete("/me/personalization", s.resetPersonalization)
			r.Get("/me/git", s.getGit)
			r.Put("/me/git", s.putGit)
			r.Delete("/me/git", s.deleteGit)
			r.Get("/artifacts", s.listArtifacts)
			r.Get("/sites/config", s.getHostedSitesConfig)
			r.Get("/sites", s.listHostedSites)
			r.Post("/sites", s.createHostedSite)
			r.Get("/sites/{id}", s.getHostedSite)
			r.Patch("/sites/{id}", s.updateHostedSite)
			r.Delete("/sites/{id}", s.deleteHostedSite)
			r.Post("/sites/{id}/republish", s.republishHostedSite)
			r.Get("/memories", s.listMemories)
			r.Post("/memories", s.createMemory)
			r.Post("/memories/import", s.importMemories)
			routesMemoryImport(r, s) // 记忆迁移：从其他 AI 应用导入（memimport.go）
			r.Get("/memories/export", s.exportMemories)
			r.Patch("/memories/{id}", s.patchMemory)
			r.Delete("/memories/{id}", s.deleteMemory)
			r.Get("/projects", s.listProjects)
			r.Post("/projects", s.createProject)
			r.Get("/projects/{id}", s.getProject)
			r.Patch("/projects/{id}", s.patchProject)
			r.Delete("/projects/{id}", s.deleteProject)
			r.Post("/projects/{id}/files", s.uploadProjectFile)
			r.Delete("/projects/{id}/files/{fid}", s.deleteProjectFile)
			r.Get("/projects/{id}/threads", s.listProjectThreads)
			r.Get("/projects/{id}/library", s.projectLibrary)
			r.Get("/projects/{id}/library/artifact", s.projectLibraryArtifact)
			r.Get("/assistants", s.listAssistants)
			r.Post("/assistants", s.createAssistant)
			r.Patch("/assistants/{id}", s.patchAssistant)
			r.Delete("/assistants/{id}", s.deleteAssistant)
			r.Post("/files", s.uploadFile)
			r.Get("/files/{id}", s.downloadFile)
			r.Get("/api-keys", s.listAPIKeys)
			r.Post("/api-keys", s.createAPIKey)
			r.Delete("/api-keys/{id}", s.deleteAPIKey)
			s.agentRoutes(r)
			r.Get("/orgs", s.listOrgs)
			s.teamRoutes(r) // 团队协作与知识库（team.go / kb.go）
			r.Post("/orgs", s.createOrg)
			r.Get("/orgs/current", s.currentOrg)
			r.Post("/orgs/{id}/leave", s.leaveOrg)
			r.Post("/auth/switch-org", s.switchOrg)
			r.Post("/invitations/accept", s.acceptInvite)
			r.Post("/invitations/preview", s.previewInvite)
			r.Get("/me/invitations", s.myInvitations)
			r.Post("/me/invitations/{id}/accept", s.acceptMyInvite)
			r.Post("/me/invitations/{id}/decline", s.declineMyInvite)
			r.Get("/desktop/devices", s.listDevices) // 别名：同 GET /me/devices
			r.Get("/me/devices", s.listDevices)
			r.Patch("/me/devices/{id}", s.patchDevice)
			r.Delete("/me/devices/{id}", s.deleteDevice)
			r.Get("/me/remote-audit", s.listRemoteAudit)
			r.Get("/mcp", s.listMCP)
			r.Post("/mcp", s.createMCP)
			r.Patch("/mcp/{id}", s.patchMCP)
			r.Delete("/mcp/{id}", s.deleteMCP)
			r.Post("/mcp/{id}/test", s.testMCP)
			r.Get("/catalog/skills", s.listCatalog("skill"))
			r.Get("/catalog/mcp", s.listCatalog("mcp"))
			r.Post("/catalog/skills/{id}/install", s.installCatalogSkill)
			r.Post("/catalog/mcp/{id}/install", s.installCatalogMCP)
			r.Get("/catalog/personas", s.listPersonas)
			r.Post("/catalog/personas/{id}/install", s.installPersona)
			r.Get("/catalog/assistants", s.listAssistantCatalog)
			r.Post("/catalog/assistants/{id}/install", s.installPersona)
			r.Get("/skills", s.listSkills)
			r.Post("/skills", s.uploadSkill)
			r.Post("/skills/scan", s.scanSkillUpload)
			r.Get("/skills/{id}/download", s.downloadSkill)
			r.Put("/skills/{id}/enabled", s.setSkillEnabled)
			r.Delete("/skills/{id}", s.deleteSkill)
			r.Get("/sandbox/files", s.sandboxDownload)
			r.Post("/chats/{id}/approvals", s.answerApproval)
			r.Post("/chats/{id}/git", s.chatGit)
			r.Post("/redeem", s.redeem)
			s.payUserRoutes(r) // 在线购买（payments_*.go）
			r.Get("/usage", s.myUsage)
			r.Get("/pricing", s.pricing)
			r.Get("/announcements", s.listAnnouncements)
			r.Post("/announcements/{id}/dismiss", s.dismissAnnouncement)
			// 登录用户客服工单
			r.Get("/support/tickets", s.userListSupportTickets)
			r.Post("/support/tickets", s.userCreateSupportTicket)
			r.Get("/support/tickets/{id}", s.userGetSupportTicket)
			r.Post("/support/tickets/{id}/messages", s.userSendSupportMessage)
			r.Post("/support/tickets/{id}/escalate", s.userEscalateSupportTicket)
			r.Post("/support/tickets/{id}/close", s.userCloseSupportTicket)

			r.Get("/chats", s.listChats)
			r.Post("/chats", s.createChat)
			r.Get("/chats/{id}", s.getChat)
			r.Patch("/chats/{id}", s.patchChat)
			r.Delete("/chats/{id}", s.deleteChat)
			r.Post("/chats/{id}/messages", s.sendMessage)
			r.Post("/chats/{id}/resolve", s.resolveThread)
			r.Post("/chats/{id}/stop", s.stopThread)
			r.Post("/chats/{id}/share/redact", s.redactChatForShare)
			r.Post("/chats/{id}/shares", s.createChatShare)
			r.Get("/chats/{id}/summary", s.getChatSummary)
			r.Post("/chats/{id}/summary", s.generateChatSummary)
			r.Get("/shares", s.listMyChatShares)
			r.Delete("/shares/{id}", s.deleteChatShare)
			r.Post("/import/preview", s.importPreview)
			r.Post("/import/commit", s.importCommit)

			r.Route("/console", func(r chi.Router) {
				r.With(s.requireAnyConsolePerm).Get("/overview", s.consoleOverview)
				r.With(s.requirePerm("member:read")).Get("/members", s.consoleMembers)
				r.With(s.requireTeamSpace, s.requirePerm("member:write")).Post("/members", s.consoleAddMember)
				r.With(s.requirePerm("member:write")).Patch("/members/{userId}", s.consolePatchMember)
				r.With(s.requirePerm("member:write")).Delete("/members/{userId}", s.consoleRemoveMember)
				r.With(s.requirePerm("member:read")).Get("/roles", s.consoleRoles)
				r.With(s.requireTeamSpace, s.requirePerm("role:write")).Post("/roles", s.consoleCreateRole)
				r.With(s.requireTeamSpace, s.requirePerm("role:write")).Patch("/roles/{id}", s.consolePatchRole)
				r.With(s.requirePerm("role:write")).Delete("/roles/{id}", s.consoleDeleteRole)
				r.With(s.requirePerm("invite:create")).Get("/invitations", s.consoleInvitations)
				r.With(s.requireTeamSpace, s.requirePerm("invite:create")).Post("/invitations", s.consoleCreateInvitation)
				r.With(s.requireTeamSpace, s.requirePerm("invite:create")).Post("/invitations/{id}/resend", s.consoleResendInvitation)
				r.With(s.requirePerm("invite:create")).Delete("/invitations/{id}", s.consoleDeleteInvitation)
				r.With(s.requirePerm("usage:read")).Get("/usage", s.consoleUsage)
				r.With(s.requirePerm("audit:read")).Get("/audit", s.consoleAudit)
				r.With(s.requireAnyConsolePerm).Get("/org", s.consoleGetOrg)
				r.With(s.requirePerm("org:write")).Patch("/org", s.consolePatchOrg)
				r.With(s.requirePerm("org:write")).Delete("/org", s.consoleDeleteOrg)
				r.With(s.requirePerm("org:write")).Post("/org/transfer-owner", s.consoleTransferOwner)
				r.With(s.requireAnyConsolePerm).Get("/assets", s.consoleAssets)
				r.With(s.requirePerm("org:write")).Delete("/assets/assistants/{id}", s.consoleUnshareAssistant)
				r.With(s.requirePerm("org:write")).Delete("/assets/skills/{id}", s.consoleDeleteOrgSkill)
				r.With(s.requirePerm("org:write")).Delete("/assets/mcp/{id}", s.consoleDeleteOrgMCP)
				r.Get("/plugins", s.consoleListPlugins)
				r.Post("/plugins", s.consoleCreatePlugin)
				r.Put("/plugins/{id}", s.consolePutPlugin)
				r.Delete("/plugins/{id}", s.consoleDeletePlugin)
			})

			r.Route("/platform", func(r chi.Router) {
				r.Use(s.platformAccess)
				r.Get("/operator", s.operatorPanel)
				r.Put("/operator", s.operatorPanel)
				r.Post("/operator", s.operatorPanel)
				r.Delete("/operator", s.operatorPanel)
				r.Post("/operator/research", s.operatorResearch)
				r.Post("/operator/proposals", s.operatorProposals)
				r.Get("/releases", s.listReleases)
				r.Post("/releases", s.createRelease)
				r.Patch("/releases/{id}", s.patchRelease)
				r.Delete("/releases/{id}", s.deleteRelease)
				r.Put("/releases/{id}/file", s.uploadReleaseFile)
				// 对象存储（S3 / Cloudflare R2 / OSS / COS / MinIO）与多集群异步队列
				r.Get("/storage", s.getStorageSettings)
				r.Put("/storage", s.putStorageSettings)
				r.Post("/storage/test", s.testStorageSettings)
				r.Get("/cluster/status", s.getClusterStatus)
				r.Get("/sites/settings", s.adminGetSiteSettings)
				r.Put("/sites/settings", s.adminPutSiteSettings)
				r.Get("/sites/nodes", s.adminListSiteNodes)
				r.Post("/sites/nodes", s.adminCreateSiteNode)
				r.Patch("/sites/nodes/{id}", s.adminPatchSiteNode)
				r.Delete("/sites/nodes/{id}", s.adminDeleteSiteNode)
				r.Post("/sites/nodes/{id}/test", s.adminTestSiteNode)
				r.Get("/sites", s.adminListHostedSites)
				r.Patch("/sites/{id}", s.adminPatchHostedSite)
				r.Delete("/sites/{id}", s.adminDeleteHostedSite)
				r.Get("/cluster/jobs", s.listClusterJobs)
				r.Post("/cluster/jobs/{id}/retry", s.retryClusterJob)
				r.Post("/cluster/jobs/{id}/cancel", s.cancelClusterJob)
				r.Post("/cluster/maintenance", s.enqueueClusterMaintenance)
				r.Get("/channels", s.listChannels)
				r.Post("/channels", s.createChannel)
				r.Patch("/channels/{id}", s.patchChannel)
				r.Delete("/channels/{id}", s.deleteChannel)
				r.Post("/channels/{id}/fetch-models", s.fetchChannelModels)
				r.Post("/channels/{id}/test", s.testChannel)
				r.Get("/provider-caps", s.providerCaps)
				r.Post("/channels/{id}/import-models", s.importChannelModels)
				r.Post("/channels/{id}/upstream/balance", s.upstreamBalance)
				r.Post("/channels/{id}/upstream/pricing/preview", s.upstreamPricingPreview)
				r.Post("/channels/{id}/upstream/pricing/apply", s.upstreamPricingApply)
				r.Post("/channels/{id}/upstream/costs/sync", s.upstreamCostsSync)
				r.Get("/channels/{id}/openrouter/models", s.openRouterModels)
				r.Get("/channels/{id}/openrouter/models/{vendor}/{slug}/endpoints", s.openRouterEndpoints)
				r.Post("/routing/auto-split", s.autoSplit)
				r.Get("/routing/rules", s.getRoutingRules)
				r.Put("/routing/rules", s.putRoutingRules)
				r.Post("/routing/rules/preview", s.routingRulesPreview)
				r.Post("/routing/rules/apply", s.routingRulesApply)
				r.Post("/diagnostics/title", s.diagnoseTitle)
				r.Get("/diagnostics/routing", s.diagnoseRouting)
				r.Get("/model-presets", s.modelPresetsHandler)
				r.Post("/model-presets/refresh", s.refreshModelPresets)
				r.Delete("/model-presets/overlay", s.clearPresetOverlay)
				r.Post("/models/prices/official", s.officialPrices)
				r.Get("/models/prices/table", s.getPriceTable)
				r.Post("/models/prices/table/refresh", s.postPriceTableRefresh)
				r.Get("/billing/fx", s.getFx)
				r.Post("/billing/fx/refresh", s.postFxRefresh)
				r.Patch("/redeem-batches/{id}", s.patchBatch)
				r.Get("/revenue/summary", s.revenueSummary)
				r.Get("/revenue/series", s.revenueSeries)
				r.Get("/revenue/breakdown", s.revenueBreakdown)
				r.Get("/revenue/overview", s.revenueOverview)
				r.Get("/revenue/users", s.revenueUsers)
				r.Get("/revenue/users/export.csv", s.revenueUsersCSV)
				r.Get("/revenue/users/{id}/breakdown", s.revenueUserBreakdown)
				r.Get("/revenue/models", s.revenueModels)
				r.Get("/revenue/matrix", s.revenueMatrix)
				r.Get("/revenue/cost-coverage", s.revenueCostCoverage)
				r.Get("/revenue/profitability", s.revenueProfitability)
				r.Get("/revenue/profitability/export.csv", s.revenueProfitabilityCSV)
				r.Post("/brand/assets", s.uploadBrandAsset)
				r.Get("/integrations/adapters", s.listIntegrationAdapters)
				r.Get("/integrations", s.listIntegrations)
				r.Post("/integrations", s.createIntegration)
				r.Patch("/integrations/{id}", s.patchIntegration)
				r.Delete("/integrations/{id}", s.deleteIntegration)
				r.Post("/integrations/{id}/test", s.testIntegration)
				r.Get("/integrations/{id}/events", s.listIntegrationEvents)
				r.Get("/integrations/orders", s.listIntegrationOrders)
				r.Post("/integrations/orders/{id}/codes", s.integrationOrderCodes)
				r.Post("/integrations/orders/{id}/action", s.integrationOrderAction)
				// 客服系统后台管理（独立坐席账号、权限下发、AI 规则、全量工单与操作审计）
				r.Get("/support/overview", s.adminSupportOverview)
				r.Get("/support/permissions", s.adminSupportPermissions)
				r.Get("/support/settings", s.adminGetSupportSettings)
				r.Put("/support/settings", s.adminPutSupportSettings)
				r.Get("/support/agents", s.adminListSupportAgents)
				r.Post("/support/agents", s.adminCreateSupportAgent)
				r.Patch("/support/agents/{id}", s.adminPatchSupportAgent)
				r.Post("/support/agents/{id}/reset-password", s.adminResetSupportAgentPassword)
				r.Post("/support/agents/{id}/avatar", s.adminUploadSupportAgentAvatar)
				r.Post("/support/agents/{id}/avatar/from-url", s.adminSetSupportAgentAvatarFromURL)
				r.Post("/support/agents/{id}/avatar/approve", s.adminApproveSupportAgentAvatar)
				r.Post("/support/agents/{id}/avatar/reject", s.adminRejectSupportAgentAvatar)
				r.Get("/support/avatar-gallery", s.supportAvatarGalleryHandler)
				r.Delete("/support/agents/{id}", s.adminDeleteSupportAgent)
				r.Get("/support/tickets", s.adminListSupportTickets)
				r.Get("/support/audit", s.adminSupportAudit)
				r.Get("/support/quick-replies", s.listSupportQuickReplies)
				r.Post("/support/quick-replies", s.createSupportQuickReply)
				r.Patch("/support/quick-replies/{id}", s.updateSupportQuickReply)
				r.Delete("/support/quick-replies/{id}", s.deleteSupportQuickReply)
				r.Post("/support/quick-replies/restore-presets", s.restoreSupportPresetTemplates)
				r.Get("/model-picker", s.getModelPicker)
				r.Put("/model-picker", s.putModelPicker)
				r.Get("/model-picker/preview", s.previewModelPicker)
				r.Get("/invites", s.listInvites)
				r.Post("/invites", s.createInvites)
				r.Get("/invites/signups", s.inviteSignups)
				r.Get("/invites/channels", s.inviteChannels)
				r.Patch("/invites/{id}", s.patchInvite)
				r.Post("/invites/batches/{batchId}/disable", s.disableInviteBatch)
				r.Get("/ops/overview", s.opsOverview)
				r.Get("/ops/funnel", s.opsFunnel)
				r.Get("/ops/retention", s.opsRetention)
				r.Get("/ops/breakdown", s.opsBreakdown)
				r.Get("/ops/quality", s.opsQuality)
				r.Get("/ops/users/{id}/profile", s.opsUserProfile)
				r.Get("/models", s.listPlatformModels)
				r.Post("/models", s.createModel)
				r.Patch("/models/{id}", s.patchModel)
				r.Delete("/models/{id}", s.deleteModel)
				r.Get("/models/{id}/routes", s.getModelRoutes)
				r.Put("/models/{id}/routes", s.putModelRoutes)
				r.Get("/model-adjustments", s.listModelAdjustments)
				r.Post("/model-adjustments", s.createModelAdjustment)
				r.Patch("/model-adjustments/{id}", s.patchModelAdjustment)
				r.Delete("/model-adjustments/{id}", s.deleteModelAdjustment)
				r.Post("/model-adjustments/{id}/reset", s.resetModelAdjustment)
				r.Get("/announcements", s.adminListAnnouncements)
				r.Post("/announcements", s.adminCreateAnnouncement)
				r.Patch("/announcements/{id}", s.adminPatchAnnouncement)
				r.Delete("/announcements/{id}", s.adminDeleteAnnouncement)
				r.Get("/route-groups", s.listRouteGroups)
				r.Post("/route-groups", s.createRouteGroup)
				r.Get("/route-groups/resolve", s.resolveRouteGroup)
				r.Get("/route-groups/{id}", s.getRouteGroup)
				r.Patch("/route-groups/{id}", s.patchRouteGroup)
				r.Delete("/route-groups/{id}", s.deleteRouteGroup)
				r.Put("/route-groups/{id}/members", s.putRouteGroupMembers)
				r.Put("/route-groups/{id}/bindings", s.putRouteGroupBindings)
				r.Get("/protection", s.protectionSettings)
				r.Put("/protection", s.protectionSettings)
				r.Get("/protection/users", s.protectionUserScores)
				r.Put("/protection/users/{id}", s.updateProtectionUserScore)
				r.Get("/quota/grants", s.listQuotaGrants)
				r.Post("/quota/boost", s.batchQuotaBoost)
				r.Delete("/quota/boost/{id}", s.revokeQuotaBoost)
				r.Post("/quota/reset", s.batchQuotaReset)
				r.Get("/stats", s.stats)
				r.Get("/usage/ranking", s.usageRanking)
				r.Get("/billing/overview", s.billingOverview)
				s.mediaPlatformRoutes(r)
				s.mediaAdminRoutes(r) // 视频理解与链接解析的媒体设置（videos_admin.go）
				r.Get("/system", s.systemStatus)
				r.Get("/updates", s.updates)
				r.Post("/updates", s.updates)
				r.Get("/usage/export", s.usageExport)
				r.Get("/orgs", s.platformOrgs)
				r.Get("/orgs/{id}", s.platformOrgDetail)
				r.Patch("/orgs/{id}", s.platformPatchOrg)
				r.Delete("/orgs/{id}", s.platformDeleteOrg)
				r.Post("/orgs", s.platformCreateOrg)
				s.platformTeamRoutes(r)
				r.Get("/users", s.listUsers)
				r.Get("/users/{id}", s.userDetail)
				r.Patch("/users/{id}", s.patchUser)
				r.Post("/users/{id}/subscription", s.setUserSubscription)
				r.Delete("/users/{id}/subscription", s.cancelUserSubscription)
				r.Get("/subscriptions", s.listSubscriptions)
				r.Post("/users/{id}/logout", s.logoutUser)
				r.Post("/users/{id}/reset-password", s.resetUserPassword)
				r.Put("/users/{id}/quota-boost", s.setQuotaBoost)
				r.Post("/users/{id}/reset-limits", s.resetLimits)
				r.Get("/plans", s.listPlans)
				r.Put("/plans/site-order", s.putPlanSiteOrder)
				r.Post("/plans", s.createPlan)
				r.Patch("/plans/{id}", s.patchPlan)
				r.Delete("/plans/{id}", s.deletePlan)
				r.Post("/plans/{id}/duplicate", s.duplicatePlan)
				r.Get("/plans/{id}/default-models", s.getPlanDefaults)
				r.Put("/plans/{id}/default-models", s.putPlanDefaults)
				r.Get("/redeem-batches", s.listBatches)
				r.Post("/redeem-batches", s.createBatch)
				r.Post("/redeem-batches/{id}/disable", s.disableBatch)
				r.Get("/audit", s.listAudit)
				r.Post("/skills", s.uploadPlatformSkill)
				r.Get("/catalog", s.adminListCatalog)
				r.Post("/catalog/github/scan", s.adminScanGitHub)
				r.Post("/catalog/items", s.adminAddItems)
				r.Patch("/catalog/items/{id}", s.adminPatchItem)
				r.Delete("/catalog/items/{id}", s.adminDeleteItem)
				r.Get("/sandbox-nodes", s.listNodes)
				r.Post("/sandbox-nodes", s.createNode)
				r.Post("/sandbox-nodes/reconnect", s.reconnectAllSandboxNodesHandler)
				r.Patch("/sandbox-nodes/{id}", s.patchNode)
				r.Delete("/sandbox-nodes/{id}", s.deleteNode)
				r.Post("/sandbox-nodes/{id}/test", s.testNode)
				r.Get("/sandboxes", s.listSandboxes)
				r.Post("/sandboxes/{id}/reclaim", s.reclaimSandbox)
				r.Get("/search-providers", s.listSearchProviders)
				r.Post("/search-providers", s.createSearchProvider)
				r.Patch("/search-providers/{id}", s.patchSearchProvider)
				r.Delete("/search-providers/{id}", s.deleteSearchProvider)
				r.Get("/settings", s.getSettings)
				r.Put("/settings/{key}", s.putSetting)
				r.Get("/auth-settings", s.getAuthSettings)
				r.Put("/auth-settings/{kind}", s.putAuthSetting)
				r.Post("/auth-settings/email/test", s.testEmail)
				s.payAdminRoutes(r) // 支付渠道、价目表、订单（payments_*.go）
			})
		})
	})
	// 开放 API（OpenAI 兼容）：/v1/*，使用个人 API Key
	if d.DB != nil {
		r.Route("/v1", func(r chi.Router) {
			r.Use(s.requireAPIKey)
			r.Get("/models", s.v1Models)
			r.Get("/account", s.v1Account)
			r.Post("/chat/completions", s.v1Chat)
		})
	}
	bg := func(ctx context.Context) {
		if d.DB == nil {
			return
		}
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		tt := time.NewTicker(30 * time.Second) // 定时任务到点检查
		defer tt.Stop()
		st := time.NewTicker(syncCheckInterval) // 上游价格 / 余额的定时同步检查
		defer st.Stop()
		ct := time.NewTicker(2 * time.Minute) // 刚结束的调用在上游日志里可能晚几秒到几十秒才出现：对最近 20 分钟内未匹配的记录快速重试
		defer ct.Stop()
		lt := time.NewTicker(time.Hour) // 实际花费补漏：每小时对最近 7 天仍未匹配的记录再同步一次（日志延迟、上游临时不可用、单次读取上限）
		defer lt.Stop()
		s.reloadStorageFromDB(ctx)
		s.instanceBeat(ctx)
		s.syncWG.Add(2)
		go func() { defer s.syncWG.Done(); s.keepInstanceAlive(ctx) }()
		go func() { defer s.syncWG.Done(); s.runClusterBus(ctx) }()
		if s.nodeRole() != "api" {
			s.syncWG.Add(2)
			go func() { defer s.syncWG.Done(); s.runAsyncWorkerLoop(ctx, nil, 4) }()
			go func() { defer s.syncWG.Done(); s.runDistributedGenerationLoop(ctx) }()
		}
		s.withLeaderLock(ctx, leaderLockMaintenance, func(lctx context.Context) {
			s.failInterruptedReplies(lctx)
			s.failInterruptedRuns(lctx)
			s.failInterruptedThreads(lctx)
			s.recoverGenerations(lctx)
			s.recoverKBDocs(lctx)
			s.sweepSandboxes(lctx)
			s.runDueTasks(lctx)
		})
		for {
			select {
			case <-ctx.Done():
				s.taskWG.Wait() // 等进行中的任务收尾（它们的上下文已取消）
				s.genWG.Wait()
				s.syncWG.Wait()
				return
			case <-t.C:
				s.kickVideos() // 视频理解：本机模式领取排队 / 租约过期的任务
				s.syncWG.Add(1)
				go func() { // 集群 Leader 互斥执行：避免多副本重复对账、重复扫库或重复发通知
					defer s.syncWG.Done()
					s.withLeaderLock(ctx, leaderLockMaintenance, func(lctx context.Context) {
						s.failInterruptedReplies(lctx)
						s.sweepSandboxes(lctx)
						s.sweepVideos(lctx)
						s.processInviteRewards(lctx)
						s.reconcilePayments(lctx)
						s.sweepIntegrations(lctx)
						s.notifyRelease(lctx)
						s.notifyRenewals(lctx)
						s.notifyOffice(lctx)
						s.runOperator(lctx, false, false)
					})
				}()
			case <-tt.C:
				s.withLeaderLock(ctx, leaderLockTasks, func(lctx context.Context) {
					s.runDueTasks(lctx)
					s.reconnectDownSandboxNodes(lctx)
				})
			case <-ct.C:
				s.syncWG.Add(1)
				go func() {
					defer s.syncWG.Done()
					s.withLeaderLock(ctx, leaderLockSync, func(lctx context.Context) {
						s.runCostSyncsWithin(lctx, 20*time.Minute)
					})
				}()
			case <-lt.C:
				s.syncWG.Add(1)
				go func() {
					defer s.syncWG.Done()
					s.withLeaderLock(ctx, leaderLockSync, func(lctx context.Context) {
						s.runCostSyncsWithin(lctx, costLookbackLong)
					})
				}()
			case <-st.C:
				s.syncWG.Add(1)
				go func() {
					defer s.syncWG.Done()
					s.withLeaderLock(ctx, leaderLockSync, func(lctx context.Context) {
						s.runDueSyncs(lctx)
						s.runCostSyncs(lctx)
						s.runFxIfDue(lctx)         // 实时汇率：auto 模式每天一次
						s.runPriceTableIfDue(lctx) // 官方标价价格表：每天一次
					})
				}()
			}
		}
	}
	return s, r, bg
}

// ---------- 通用辅助 ----------

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{code, i18n.For(w, msg)})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return false
	}
	return true
}

type ctxKey struct{}

func claimsOf(r *http.Request) *auth.Claims { return r.Context().Value(ctxKey{}).(*auth.Claims) }

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok {
			writeErr(w, http.StatusUnauthorized, "auth.required", "请先登录")
			return
		}
		c, err := s.Signer.Parse(tok)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已过期")
			return
		}
		ctx, done := s.live.track(r.Context(), c.UserID)
		defer done()
		// 令牌版本（改密、重置、强制下线后旧令牌失效）、账号状态与强制改密；角色以数据库为准，撤销管理员立即生效
		a, derr := s.accountState(ctx, c.UserID)
		if derr != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if !a.accepts(c.TokenVersion) {
			writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已失效，请重新登录")
			return
		}
		if a.MustChangePassword && !passwordChangeAllowed(r) {
			writeErr(w, http.StatusForbidden, "auth.password_change_required", "请先设置新密码")
			return
		}
		c.PlatformRole = a.Role
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, ctxKey{}, c)))
	})
}

func requirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claimsOf(r).PlatformRole != "admin" {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "需要平台管理员权限")
			return
		}
		next.ServeHTTP(w, r)
	})
}
