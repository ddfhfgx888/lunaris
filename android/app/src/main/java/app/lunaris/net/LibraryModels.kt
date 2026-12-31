package app.lunaris.net

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

// 项目、助手、记忆、连接器（MCP）、技能：与 server/internal/httpapi 的 JSON 字段对应。

@Serializable
data class Project(
    val id: String,
    val name: String = "",
    val instructions: String = "",
    val defaultModel: String? = null,
    val fileCount: Int = 0,
    val goal: String = "",
    val icon: String = "",
    val pinned: Boolean = false,
    val code: app.lunaris.net.CodeCfg? = null,
    val mainChatId: String? = null,
    val chatCount: Int = 0,
    val lastActivityAt: String = "",
    val deviceId: String? = null,
)

@Serializable
data class ProjectIn(
    val name: String? = null, val instructions: String? = null, val goal: String? = null, val pinned: Boolean? = null,
    val icon: String? = null, val defaultModel: String? = null, val code: CodeCfg? = null, val deviceId: String? = null,
)

@Serializable
data class Assistant(
    val id: String,
    val name: String = "",
    val description: String = "",
    val instructions: String = "",
    val defaultModel: String? = null,
    val visibility: String = "private",
    val mine: Boolean = false,
)

@Serializable
data class AssistantIn(
    val name: String? = null,
    val description: String? = null,
    val instructions: String? = null,
    val visibility: String? = null,
)

@Serializable
data class Memory(val id: String, val content: String = "", val projectName: String? = null)

@Serializable
data class MemoryList(val data: List<Memory> = emptyList(), val enabled: Boolean = true)

@Serializable
data class MemoryIn(val content: String)

@Serializable
data class McpTool(val name: String = "", val description: String = "")

@Serializable
data class McpServer(
    val id: String,
    val scope: String = "user",
    val name: String = "",
    val url: String = "",
    val runMode: String = "remote",
    val enabled: Boolean = false,
    val toolPolicies: Map<String, String>? = null,
    val tools: List<McpTool>? = null,
    val lastError: String? = null,
    val mine: Boolean = false,
    val headerNames: List<String>? = null,
)

@Serializable
data class McpIn(val name: String, val url: String, val headers: Map<String, String> = emptyMap())

@Serializable
data class McpPatch(val enabled: Boolean? = null)

@Serializable
data class McpCreated(val id: String = "", val warning: String? = null)

@Serializable
data class Skill(
    val id: String,
    val scope: String = "user",
    val name: String = "",
    val description: String = "",
    val version: Int = 1,
    val enabled: Boolean = false,
    val mine: Boolean = false,
    val files: JsonElement? = null,
)

@Serializable
data class EnabledReq(val enabled: Boolean)

@Serializable
data class Decision(val question: String = "", val options: List<String> = emptyList())

/** 项目里的子线程；status：waiting / running / idle / resolved。 */
@Serializable
data class ProjectThread(
    val id: String,
    val title: String = "",
    val status: String = "idle",
    val updatedAt: String = "",
    val summary: String = "",
    val decision: Decision? = null,
)

/** 文件库里的一项：项目文件（kind=file）或某个对话里生成的 Artifact（kind=artifact）。 */
@Serializable
data class LibItem(
    val id: String,
    val kind: String = "file",
    val name: String = "",
    val mime: String = "",
    val size: Long = 0,
    val updatedAt: String = "",
    val chatId: String? = null,
    val identifier: String? = null,
)

@Serializable
data class LibArtifact(val title: String = "", val type: String = "", val content: String = "")

@Serializable
data class ResolveReq(val resolved: Boolean)

@Serializable
data class ResolveResp(val id: String = "", val status: String = "")

@Serializable
data class LedgerItem(val id: Long = 0, val delta: Long = 0, val amount: Double = 0.0, val balanceAfter: Long = 0, val reason: String = "", val createdAt: String = "")

@Serializable
data class BillingResp(val balance: Long = 0, val ledger: List<LedgerItem> = emptyList())

@Serializable
data class Sharer(val email: String = "", val displayName: String? = null)

@Serializable
data class SharedArtifact(
    val id: String, val identifier: String = "", val title: String = "", val type: String = "", val content: String = "",
    val chatTitle: String = "", val sharedBy: Sharer? = null, val sharedAt: String = "",
)

@Serializable
data class HostedSiteShare(
    val id: String = "",
    val targetType: String = "email",
    val targetValue: String = "",
    val role: String = "viewer",
)

@Serializable
data class HostedSite(
    val id: String,
    val slug: String = "",
    val title: String = "",
    val description: String = "",
    val runtime: String = "html",
    val visibility: String = "link",
    val published: Boolean = true,
    val nodeName: String = "",
    val url: String = "",
    val previewUrl: String = "",
    val version: Int = 1,
    val views: Long = 0,
    val shares: List<HostedSiteShare> = emptyList(),
    val isOwner: Boolean = false,
    val ownerEmail: String = "",
    val updatedAt: String = "",
)

@Serializable
data class HostedSiteCreateReq(
    val chatId: String? = null,
    val artifactIdentifier: String? = null,
    val title: String,
    val slug: String? = null,
    val runtime: String = "html",
    val content: String,
    val visibility: String = "link",
    val published: Boolean = true,
    val shares: List<HostedSiteShare> = emptyList(),
)

@Serializable
data class HostedSitePatchReq(
    val title: String? = null,
    val visibility: String? = null,
    val published: Boolean? = null,
    val shares: List<HostedSiteShare>? = null,
)

@Serializable
data class HostedSiteResp(val site: HostedSite)

@Serializable
data class Plugin(val id: String, val name: String = "", val description: String = "", val installed: Boolean = false)

@Serializable
data class ProfileIn(val displayName: String)

@Serializable
data class ProfileResp(val displayName: String? = null, val avatarUrl: String? = null)

@Serializable
data class CodeCfg(val environment: String = "cloud", val repo: String? = null, val branch: String? = null, val permission: String? = null, val dir: String? = null, val archiveFileId: String? = null, val archive: String? = null)

@Serializable
data class Reflection(val id: String, val period: String = "", val title: String = "", val content: String = "", val createdAt: String = "")

@Serializable
data class ReflectReq(val period: String)

@Serializable
data class GitCfg(val configured: Boolean = false, val username: String = "", val name: String = "", val email: String = "")

@Serializable
data class GitIn(val username: String, val token: String? = null, val name: String, val email: String)

@Serializable
data class GitReq(val action: String, val message: String? = null, val branch: String? = null)

@Serializable
data class GitResp(val action: String = "", val ok: Boolean = false, val output: String = "", val truncated: Boolean = false)

@Serializable
data class UsageTotals(val credits: Long = 0, val costAmount: Double = 0.0, val inputTokens: Long = 0, val outputTokens: Long = 0, val requests: Long = 0)

@Serializable
data class UsageDay(val date: String = "", val credits: Long = 0, val costAmount: Double = 0.0, val requests: Long = 0)

@Serializable
data class UsageSummary(val days: Int = 30, val totals: UsageTotals = UsageTotals(), val daily: List<UsageDay> = emptyList())

@Serializable
data class ShareReq(val email: String)

@Serializable
data class PasswordReq(val password: String)

@Serializable
data class SpeechReq(val text: String)

@Serializable
data class DefaultModelItem(val model: String = "", val source: String = "")

@Serializable
data class MemoryImportReq(val text: String)

@Serializable
data class MemoryImportResp(val imported: Int = 0, val skipped: Int = 0)

@Serializable
data class AvatarReq(val avatarFileId: String?)
