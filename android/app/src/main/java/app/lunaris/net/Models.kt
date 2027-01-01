package app.lunaris.net

import app.lunaris.i18n.tr
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.json.JsonElement

// 与 server/internal/httpapi 的 JSON 字段一一对应；未知字段一律忽略（见 ApiClient 的 Json 配置）。

@Serializable
data class Brand(val name: String = "Lunaris", val accent: String? = null, val siteUrl: String? = null, val helpUrl: String? = null)

@Serializable
data class Bootstrap(
    val brand: Brand = Brand(),
    val registration: String = "closed",
    val modelsConfigured: Boolean = false,
    val needsSetup: Boolean = false,
    val searchConfigured: Boolean = false,
    val sandboxConfigured: Boolean = false,
    val transcribeConfigured: Boolean = false,
    val researchConfigured: Boolean = false,
    val allowAutoApproval: Boolean = true,
    val speechConfigured: Boolean = false,
    val billing: BillingInfo = BillingInfo(),
    val emailEnabled: Boolean = false,
    val passwordResetEnabled: Boolean = false,
    val requireEmailVerification: Boolean = false,
    val oauth: OAuthInfo = OAuthInfo(),
    val turnstile: TurnstileInfo = TurnstileInfo(),
    val orgCreation: OrgCreationInfo = OrgCreationInfo(),
)

@Serializable
data class OrgCreationInfo(val enabled: Boolean = true, val maxPerUser: Int = 5)

@Serializable
data class OAuthInfo(val google: OAuthProvider = OAuthProvider(), val github: OAuthProvider = OAuthProvider(), val wechat: OAuthProvider = OAuthProvider(), val qq: OAuthProvider = OAuthProvider())

@Serializable
data class OAuthProvider(val enabled: Boolean = false)

@Serializable
data class TurnstileInfo(val enabled: Boolean = false, val siteKey: String = "")

@Serializable
data class LoginReq(val email: String, val password: String, val cfTurnstileToken: String? = null, val totpCode: String? = null)

@Serializable
data class RegisterReq(
    val email: String, val password: String, val inviteToken: String? = null, val inviteCode: String? = null,
    val emailCode: String? = null, val cfTurnstileToken: String? = null,
)

@Serializable
data class EmailCodeReq(val email: String, val purpose: String, val cfTurnstileToken: String? = null)

@Serializable
data class EmailLoginReq(val email: String, val code: String, val totpCode: String? = null)

@Serializable
data class ForgotReq(val email: String, val cfTurnstileToken: String? = null)

@Serializable
data class ResetReq(val email: String, val code: String, val newPassword: String)

@Serializable
data class OAuthExchangeReq(val code: String, val codeVerifier: String, val totpCode: String? = null)

@Serializable
data class OkResp(val ok: Boolean = true, val expiresIn: Int = 0, val resendAfter: Int = 60)

@Serializable
data class BillingInfo(val currency: String = "CNY", val symbol: String = "¥", /** false = 平台没有启用套餐与计费：不显示任何套餐、购买、余额与配额入口 */ val enabled: Boolean = true)

@Serializable
data class TokenPair(val accessToken: String, val refreshToken: String, val expiresIn: Int = 0, val mustChangePassword: Boolean = false)

@Serializable
data class ChangePasswordReq(val oldPassword: String? = null, val newPassword: String)

@Serializable
data class Credentials(val email: String, val password: String, val inviteToken: String? = null)

@Serializable
data class Me(
    val realtimeModel: String = "",
    val id: String,
    val email: String,
    val displayName: String? = null,
    val orgId: String = "",
    val platformRole: String = "",
    val balance: Long = 0,
    val balanceAmount: Double = 0.0,
    val extraCreditsAmount: Double = 0.0,
    /** 管理员重置过密码：登录后只能先改密码。 */
    val mustChangePassword: Boolean = false,
    val totpEnabled: Boolean = false,
    val plan: String? = null,
    val planEndsAt: String? = null,
    val preferences: MePrefs? = null,
    val avatarUrl: String? = null,
)

@Serializable
data class MePrefs(
    val memory: Boolean? = null,
    val toolApproval: String? = null,
    val allowExtraUsage: Boolean? = null,
    val searchMode: String? = null,
    val autoImageGen: Boolean? = null,
    val remoteSaveResults: Boolean? = null,
    val searchHistory: Boolean? = null,
    val generateFromChats: Boolean? = null,
    val includeSensitive: Boolean? = null,
    val voice: String? = null,
    val dictationLang: String? = null,
    val defaultModels: Map<String, String>? = null,
    val personalization: PersonalizationSummary? = null,
)

/** 思考档位“自动”：由服务端按问题难度选档。后端接口（effort=auto）写进 api/CHANGES.md 后把开关改为 true。 */
const val AUTO_EFFORT = "auto"
const val AUTO_EFFORT_SUPPORTED = true

@Serializable
data class ModelInfo(
    val id: String,
    val displayName: String,
    val capabilities: List<String>? = null,
    val contextWindow: Int = 0,
    /** 支持的思考强度（low / medium / high）；为空表示不支持 */
    val efforts: List<String> = emptyList(),
    val reasoning: Reasoning? = null,
    /** 套餐档位不够时为 true（只在 includeLocked=1 的列表里出现）。 */
    val locked: Boolean = false,
    val minTier: String = "",
    val needTier: String? = null,
    val needPlan: NeedPlan? = null,
    /** 临时禁用原因（来自后台模型临时调整）。 */
    val lockReason: String? = null,
    /** 限时 / 限量特价或临时开放标签（来自后台模型临时调整）。 */
    val promo: ModelPromo? = null,
    /** 厂商（按模型家族归类），用于选择器分组。 */
    val vendor: String = "",
    val vendorLabel: String = "",
    /** 管理员标为“推荐”：出现在选择器的“常用”里。 */
    val featured: Boolean = false,
    val defaultEffort: String = "",
) {
    /** 档位的显示名：优先用后端给的 label，其次是内置中文名。 */
    /** 实际使用的思考档位：记住的档位仍在可选档位里才沿用，否则用后端的默认档位（再不行取第一档）；不支持思考时为空。 */
    fun effectiveEffort(saved: String): String =
        if (efforts.isEmpty()) "" else if (saved == AUTO_EFFORT && AUTO_EFFORT_SUPPORTED) AUTO_EFFORT else if (saved in efforts) saved else (reasoning?.default?.takeIf { it in efforts } ?: efforts.first())

    fun effortName(id: String): String = reasoning?.levels?.firstOrNull { it.id == id }?.label?.takeIf { it.isNotBlank() } ?: id
}

@Serializable
data class ModelPromo(
    val id: String = "",
    val name: String = "",
    val badge: String = "",
    val accessMode: String = "keep",
    val discountRate: Double? = null,
    val efforts: List<String> = emptyList(),
    val endsAt: String? = null,
    val remainingUses: Int? = null,
    val userRemainingUses: Int? = null,
)

@Serializable
data class AnnouncementBlockItem(
    val label: String = "",
    val value: String = "",
    val slug: String = "",
    val badge: String = "",
    val note: String = "",
)

@Serializable
data class AnnouncementBlock(
    val type: String = "",
    val text: String = "",
    val url: String = "",
    val caption: String = "",
    val label: String = "",
    val actionType: String = "",
    val target: String = "",
    val items: List<AnnouncementBlockItem> = emptyList(),
)

@Serializable
data class Announcement(
    val id: String,
    val title: String = "",
    val summary: String = "",
    val kind: String = "info",
    val displayMode: String = "banner",
    val blocks: List<AnnouncementBlock> = emptyList(),
    val platforms: List<String> = emptyList(),
    val pinned: Boolean = false,
    val dismissible: Boolean = true,
    val startsAt: String? = null,
    val endsAt: String? = null,
    val updatedAt: String? = null,
    val dismissed: Boolean = false,
)

@Serializable
data class NeedPlan(val name: String = "")

@Serializable
data class Reasoning(val type: String = "none", val default: String = "", val levels: List<ReasoningLevel> = emptyList())

@Serializable
data class ReasoningLevel(val id: String, val label: String = "")

@Serializable
data class DataList<T>(val data: List<T> = emptyList())

@Serializable
data class ChatItem(
    val id: String,
    val title: String = "",
    val pinned: Boolean = false,
    val updatedAt: String = "",
    val projectId: String? = null,
    val deviceId: String? = null,
    val mode: String = "chat",
    val code: CodeCfg? = null,
)

@Serializable
data class ChatDetail(
    val id: String,
    val title: String = "",
    val pinned: Boolean = false,
    val currentLeafId: String? = null,
    val projectId: String? = null,
    val assistantId: String? = null,
    val deviceId: String? = null,
    val persona: PersonaOverride? = null,
    val messages: List<Msg> = emptyList(),
    val mode: String = "chat",
    val code: CodeCfg? = null,
    val kind: String = "chat",
    val threadStatus: String? = null,
    /** 是否本人的对话；是否在团队空间；是否共享给团队。 */
    val mine: Boolean = true,
    val team: Boolean = false,
    val teamShared: Boolean = false,
)

@Serializable
data class Msg(
    val id: String,
    val parentId: String? = null,
    val role: String,
    val content: MsgContent = MsgContent(),
    val model: String? = null,
    val status: String = "done",
    /** 团队对话里是谁发的。 */
    val author: String? = null,
)

/** 思考信息；自动档位时带 effort（实际档位 id）和 auto。 */
@Serializable
data class ReasoningInfo(val visibility: String = "", val used: Boolean = false, val effort: String? = null, val auto: Boolean = false)

@Serializable
data class MsgContent(
    val text: String = "",
    val reasoning: String? = null,
    val reasoningInfo: ReasoningInfo? = null,
    val media: List<MediaRef>? = null,
    val error: String? = null,
    val steps: List<Step>? = null,
    val citations: List<Citation>? = null,
    val files: List<FileRef>? = null,
)

@Serializable
data class Step(
    val id: String,
    val name: String,
    val args: JsonElement? = null,
    val summary: String = "",
    val error: String? = null,
    /** 服务端自动发起的步骤（自动联网搜索、补搜）。 */
    val auto: Boolean = false,
    /** 在用户的电脑上远程执行的步骤。 */
    val remote: Boolean = false,
    // 以下仅在流式过程中由客户端维护
    @Transient val running: Boolean = false,
    @Transient val confirming: Boolean = false,
    @Transient val label: String? = null,
)

@Serializable
data class Citation(val n: Int = 0, val title: String = "", val url: String = "", val snippet: String? = null)

@Serializable
data class FileRef(
    val id: String,
    val name: String,
    val mime: String = "",
    val size: Long? = null,
    val kind: String? = null,
)

@Serializable
data class UploadedFile(val id: String, val name: String, val mime: String = "", val size: Long = 0, val readable: Boolean = false)

@Serializable
data class CreateChatReq(
    val title: String = "",
    val isTemporary: Boolean = false,
    val projectId: String? = null,
    val assistantId: String? = null,
    val mode: String? = null,
    val code: CodeCfg? = null,
)

@Serializable
data class IdResp(val id: String)

@Serializable
data class PatchChatReq(
    val title: String? = null,
    val pinned: Boolean? = null,
    val archived: Boolean? = null,
    val currentLeafId: String? = null,
    /** 绑定的远程电脑；传空字符串解除绑定。 */
    val deviceId: String? = null,
    /** 会话级人格切换。 */
    val persona: PersonaPatch? = null,
    /** 团队可见。 */
    val teamShared: Boolean? = null,
)

@Serializable
data class ImageParamsReq(
    val n: Int? = null,
    val size: String? = null,
    val aspectRatio: String? = null,
    val quality: String? = null,
)

@Serializable
data class SendReq(
    val text: String,
    val model: String,
    val parentId: String? = null,
    val root: Boolean = false,
    val tools: List<String> = emptyList(),
    val fileIds: List<String> = emptyList(),
    val mcpIds: List<String> = emptyList(),
    val effort: String? = null,
    val research: Boolean? = null,
    /** 联网搜索三态：auto / on / off（服务端缺省按偏好，旧客户端不传时“没勾选”会变成自动，所以总是显式带上）。 */
    val search: String? = null,
    /** 用户明确选过的生图模型 slug；没选就不传，由服务端按默认顺序挑。 */
    val imageModel: String? = null,
    /** 用户在折叠参数里手动指定的生图偏好（可选；不传则完全由对话模型传导）。 */
    val imageParams: ImageParamsReq? = null,
    /** 要远程操作的电脑（GET /me/devices 里 selectable 的）；对话随即绑定，之后可不带。 */
    val deviceId: String? = null,
)

@Serializable
data class ApprovalReq(val callId: String, val allow: Boolean)

@Serializable
data class RedeemReq(val code: String)

@Serializable
data class RedeemResp(
    val kind: String = "",
    val effect: String = "",
    val extraCreditsAmount: Double = 0.0,
    val type: String = "",
    val credits: Long = 0,
    val balance: Long = 0,
    val plan: String? = null,
    val endsAt: String? = null,
)

@Serializable
data class UsageRecord(
    val model: String = "",
    val inputTokens: Int = 0,
    val outputTokens: Int = 0,
    val credits: Long = 0,
    val costAmount: Double = 0.0,
    val status: String = "",
    val createdAt: String = "",
)

@Serializable
data class UsageResp(
    val balance: Long = 0,
    val extraCreditsAmount: Double = 0.0,
    val records: List<UsageRecord> = emptyList(),
    val plan: String? = null,
    val planEndsAt: String? = null,
)

@Serializable
data class OrgInfo(
    val id: String,
    val name: String = "",
    val type: String = "personal",
    val description: String = "",
    val announcement: String = "",
    val role: String = "",
    val permissions: List<String> = emptyList(),
    val isOwner: Boolean = false,
    val memberCount: Int = 0,
    val active: Boolean = false,
    val icon: String = "",
    /** 平台没启用计费时为空。 */
    val plan: SpacePlan? = null,
)

@Serializable
data class CreateOrgReq(val name: String, val description: String = "")

@Serializable
data class CreateOrgResp(val id: String, val name: String = "", val type: String = "team")

@Serializable
data class AcceptInviteReq(val token: String)

@Serializable
data class AcceptInviteResp(val orgId: String, val joined: Boolean = true)

@Serializable
data class LeaveOrgResp(val left: Boolean = true, val fallbackOrgId: String = "")

@Serializable
data class DeleteOrgResp(val deleted: Boolean = true, val fallbackOrgId: String = "")

@Serializable
data class OrgPolicyInfo(
    val systemPrompt: String = "",
    val allowMemberShare: Boolean = true,
    val monthlyBudgetAmount: Double = 0.0,
    val defaultInviteRoleId: String = "",
)

@Serializable
data class OrgOverviewOrg(
    val id: String = "",
    val name: String = "",
    val type: String = "team",
    val description: String = "",
    val announcement: String = "",
    val isOwner: Boolean = false,
    val settings: OrgPolicyInfo = OrgPolicyInfo(),
)

@Serializable
data class OrgOverviewStats(
    val membersTotal: Int = 0,
    val membersActive: Int = 0,
    val pendingInvites: Int = 0,
    val requests30d: Long = 0,
    val cost30dAmount: Double = 0.0,
    val monthCostAmount: Double = 0.0,
    val monthlyBudgetAmount: Double = 0.0,
    val budgetPercent: Double = 0.0,
)

@Serializable
data class OrgOverviewAssets(
    val assistants: Int = 0,
    val skills: Int = 0,
    val mcp: Int = 0,
    val plugins: Int = 0,
    val total: Int = 0,
)

@Serializable
data class OrgOverviewResp(
    val org: OrgOverviewOrg = OrgOverviewOrg(),
    val stats: OrgOverviewStats = OrgOverviewStats(),
    val assets: OrgOverviewAssets = OrgOverviewAssets(),
)

@Serializable
data class OrgMemberItem(
    val userId: String,
    val email: String = "",
    val displayName: String = "",
    val status: String = "active",
    val roleId: String = "",
    val role: String = "",
    val isOwner: Boolean = false,
    val joinedAt: String = "",
)

@Serializable
data class OrgRoleItem(
    val id: String,
    val name: String = "",
    val permissions: List<String> = emptyList(),
    val builtin: Boolean = false,
    val memberCount: Int = 0,
)

@Serializable
data class OrgRolesResp(val data: List<OrgRoleItem> = emptyList(), val knownPermissions: List<String> = emptyList())

@Serializable
data class PatchOrgMemberReq(val roleId: String? = null, val status: String? = null, val confirm: Boolean = false)

@Serializable
data class CreateOrgInviteReq(val email: String = "", val roleId: String = "", val days: Int = 7, val maxUses: Int = 1, val note: String = "")

@Serializable
data class CreateOrgInviteResp(val id: String = "", val token: String = "", val path: String = "", val maxUses: Int = 1, val link: String = "", val emailSent: Boolean = false)

@Serializable
data class PatchOrgSettingsReq(
    val systemPrompt: String? = null,
    val allowMemberShare: Boolean? = null,
    val monthlyBudgetAmount: Double? = null,
)

@Serializable
data class PatchOrgReq(
    val name: String? = null,
    val description: String? = null,
    val announcement: String? = null,
    val settings: PatchOrgSettingsReq? = null,
)

@Serializable
data class DeleteOrgReq(val confirmName: String)

@Serializable
data class TransferOwnerReq(val targetUserId: String, val demoteSelf: Boolean = true, val confirm: Boolean = false)

@Serializable
data class ImportFileIn(val path: String, val content: String)

@Serializable
data class ImportReq(
    val source: String = "",
    val files: List<ImportFileIn>,
    val conversationKeys: List<String> = emptyList(),
    val projectKeys: List<String> = emptyList(),
)

@Serializable
data class ImportPreviewProject(
    val key: String,
    val name: String = "",
    val instructions: String = "",
    val fileCount: Int = 0,
    val chatCount: Int = 0,
)

@Serializable
data class ImportPreviewConv(
    val key: String,
    val title: String = "",
    val source: String = "",
    val sourceLabel: String = "",
    val model: String = "",
    val messageCount: Int = 0,
    val preview: String = "",
)

@Serializable
data class ImportPreviewResp(
    val detectedSource: String = "",
    val sourceLabel: String = "",
    val warnings: List<String> = emptyList(),
    val projects: List<ImportPreviewProject> = emptyList(),
    val conversations: List<ImportPreviewConv> = emptyList(),
)

@Serializable
data class ImportCommitResp(
    val source: String = "",
    val projectsCreated: Int = 0,
    val chatsCreated: Int = 0,
    val messagesCreated: Int = 0,
    val firstChatId: String = "",
    val firstProjectId: String = "",
)

@Serializable
data class SwitchOrgReq(val refreshToken: String, val orgId: String)

@Serializable
data class RefreshReq(val refreshToken: String)

@Serializable
data class Connector(
    val id: String,
    val name: String = "",
    val runMode: String = "remote",
    val enabled: Boolean = false,
    val tools: JsonElement? = null,
)

@Serializable
data class NamedItem(val id: String, val name: String = "", val defaultModel: String? = null)

@Serializable
data class Preferences(val memory: Boolean? = null, val toolApproval: String? = null, val codeEngine: String? = null)

@Serializable
data class ApiErrorBody(val code: String = "error", val message: String = tr("请求失败"))

@Serializable
data class PlanLimits(val maxProjects: Int = 0, val maxStorageMB: Int = 0, val maxFileMB: Int = 0, val maxScheduledTasks: Int = 0, val maxApiKeys: Int = 0)

@Serializable
data class PlanUsage(val projects: Int = 0, val storageMB: Double = 0.0, val scheduledTasks: Int = 0, val apiKeys: Int = 0, val concurrent: Int = 0)

/** `GET /me/plan`：当前套餐的功能开关、数量上限与已用量。没有套餐时全部不限制。 */
@Serializable
data class PlanWindow(
    val bonusAmount: Double = 0.0,
    val boostPercent: Int = 0,
    val bonusUntil: String? = null,
    val limitAmount: Double = 0.0,
    val usedAmount: Double = 0.0,
    val remainingAmount: Double? = null,
    val percent: Double = 0.0,
    val unlimited: Boolean = true,
    val exceeded: Boolean = false,
    val resetAt: String? = null,
)

@Serializable
data class PlanWindows(val fiveHour: PlanWindow = PlanWindow(), val sevenDay: PlanWindow = PlanWindow())

@Serializable
data class ExtraUsage(val enabled: Boolean = false, val creditsAmount: Double = 0.0)

@Serializable
data class ImageQuota(val limit: Int = 0, val used: Int = 0, val remaining: Int? = null, val unlimited: Boolean = true, val unavailable: Boolean = false, val resetAt: String? = null)

@Serializable
data class ImageTierQuota(val perDay: ImageQuota = ImageQuota(), val per7d: ImageQuota = ImageQuota())

@Serializable
data class PlanImages(val basic: ImageTierQuota = ImageTierQuota(), val advanced: ImageTierQuota = ImageTierQuota())

@Serializable
data class LockedModel(val id: String = "", val displayName: String = "", val needPlan: NeedPlan? = null)

@Serializable
data class PlanInfo(
    val name: String = "",
    val endsAt: String? = null,
    val slug: String = "",
    val tier: Int = 0,
    val windows: PlanWindows = PlanWindows(),
    val limitsResetAt: String? = null,
    val usageRegion: String = "",
    val extraUsage: ExtraUsage = ExtraUsage(),
    val images: PlanImages = PlanImages(),
    val lockedModels: List<LockedModel> = emptyList(),
    val concurrency: Int = 0,
    val limits: PlanLimits = PlanLimits(),
    val features: Map<String, Boolean> = emptyMap(),
    val usage: PlanUsage = PlanUsage(),
) {
    /** 功能是否可用（缺省为可用）。 */
    fun has(feature: String): Boolean = features[feature] ?: true
}

@Serializable
data class IdentityItem(val provider: String = "", val email: String? = null)

@Serializable
data class IdentitiesInfo(
    val email: String = "", val emailVerified: Boolean = false, val hasPassword: Boolean = true,
    val identities: List<IdentityItem> = emptyList(), val providers: Map<String, Boolean> = emptyMap(), val emailEnabled: Boolean = false,
)

@Serializable
data class LinkTicket(val ticket: String = "", val url: String = "")

@Serializable
data class LinkReq(@kotlinx.serialization.SerialName("return") val ret: String = "/")

@Serializable
data class EmailVerifyReq(val code: String)

@Serializable
data class InviteRules(
    val inviteeAmount: Double = 0.0, val inviterAmount: Double = 0.0, val inviterTrigger: String = "first_use",
    val inviterMaxRewards: Int = 0, val delayHours: Int = 0,
)

@Serializable
data class InviteStats(val registered: Int = 0, val used: Int = 0, val paid: Int = 0, val pendingRewards: Int = 0, val rewardAmount: Double = 0.0)

@Serializable
data class InviteeItem(val email: String = "", val registeredAt: String = "", val used: Boolean = false, val paid: Boolean = false)

@Serializable
data class InviteInfo(
    val enabled: Boolean = false, val code: String? = null, val path: String = "", val currency: String = "CNY",
    val rules: InviteRules = InviteRules(), val stats: InviteStats = InviteStats(), val invitees: List<InviteeItem> = emptyList(),
)

// ---- 对话概要总结 & 选择性分享（含 AI 脱敏） ----

@Serializable
data class ChatSummaryResp(
    val exists: Boolean = false,
    val chatId: String = "",
    val overview: String = "",
    val keyPoints: List<String> = emptyList(),
    val decisions: List<String> = emptyList(),
    val actionItems: List<String> = emptyList(),
    val topics: List<String> = emptyList(),
    val messageCount: Int = 0,
    val currentMessageCount: Int = 0,
    val model: String = "",
    val updatedAt: String? = null,
    val stale: Boolean = false,
)

@Serializable
data class ShareMsgItem(
    val id: String = "",
    val role: String = "",
    val text: String = "",
    val model: String = "",
    val createdAt: String = "",
    val changed: Boolean = false,
)

@Serializable
data class RedactReq(
    val messageIds: List<String>? = null,
    val items: List<ShareMsgItem>? = null,
)

@Serializable
data class RedactFinding(
    val category: String = "",
    val count: Int = 0,
)

@Serializable
data class RedactResp(
    val items: List<ShareMsgItem> = emptyList(),
    val findings: List<RedactFinding> = emptyList(),
    val changedCount: Int = 0,
    val method: String = "",
)

@Serializable
data class CreateShareReq(
    val title: String = "",
    val messageIds: List<String>? = null,
    val items: List<ShareMsgItem>? = null,
    val redacted: Boolean = false,
    val anonymous: Boolean = true,
    val expiresInDays: Int? = null,
)

@Serializable
data class ChatShareItem(
    val id: String = "",
    val token: String = "",
    val path: String = "",
    val chatId: String? = null,
    val title: String = "",
    val messageCount: Int = 0,
    val redacted: Boolean = false,
    val anonymous: Boolean = true,
    val authorName: String = "",
    val viewCount: Int = 0,
    val expiresAt: String? = null,
    val expired: Boolean = false,
    val createdAt: String = "",
)
