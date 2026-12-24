package app.lunaris.net

import io.ktor.http.HttpMethod
import kotlinx.serialization.Serializable

/** 团队空间的数据类型与接口。套餐属于团队：locked 表示团队没有生效的套餐，已有内容只读。 */

@Serializable
data class SpacePlan(val name: String = "", val endsAt: String? = null, val locked: Boolean = false, val trial: Boolean = false, val seats: Int = 0)

@Serializable
data class TeamCounts(val members: Int = 0, val invites: Int = 0, val chats: Int = 0, val projects: Int = 0, val assistants: Int = 0, val knowledge: Int = 0)

@Serializable
data class TeamRecent(val kind: String = "", val id: String = "", val name: String = "", val at: String = "", val author: String = "")

@Serializable
data class TeamQuota(
    val limited: Boolean = false,
    val windows: PlanWindows = PlanWindows(),
    /** 统一额度下管理员给每人设的上限；没有设置时为空。 */
    val memberWindows: PlanWindows? = null,
    val seats: Int = 0,
    val members: Int = 0,
    val quotaMode: String = "member",
    val extraEnabled: Boolean = false,
    val creditUsedMonthAmount: Double = 0.0,
    val creditCapAmount: Double? = null,
)

@Serializable
data class TeamHome(
    val id: String = "",
    val name: String = "",
    val icon: String = "",
    val description: String = "",
    val announcement: String = "",
    val permissions: List<String> = emptyList(),
    val billingDisabled: Boolean = false,
    val locked: Boolean = false,
    val counts: TeamCounts = TeamCounts(),
    val recent: List<TeamRecent> = emptyList(),
    val quota: TeamQuota = TeamQuota(),
)

@Serializable
data class TeamPeriodInfo(val source: String = "", val free: Boolean = false, val endsAt: String = "", val paidThrough: String = "")

@Serializable
data class TeamSeats(val total: Int = 0, val used: Int = 0, val pending: Int = 0, val available: Int? = null)

@Serializable
data class TeamPlanName(val name: String = "")

@Serializable
data class TeamBilling(
    val billingDisabled: Boolean = false,
    val locked: Boolean = false,
    val plan: TeamPlanName? = null,
    val period: TeamPeriodInfo? = null,
    val seats: TeamSeats = TeamSeats(),
    val canManage: Boolean = false,
)

@Serializable
data class TeamChat(
    val id: String,
    val title: String = "",
    val updatedAt: String = "",
    val projectName: String = "",
    val author: String = "",
    val mine: Boolean = false,
)

@Serializable
data class KnowledgeBase(
    val id: String,
    val name: String = "",
    val description: String = "",
    val docCount: Int = 0,
    val readyCount: Int = 0,
    val size: Long = 0,
)

@Serializable
data class KbDoc(
    val id: String,
    val name: String = "",
    val size: Long = 0,
    /** pending / processing / ready / error */
    val status: String = "pending",
    val error: String = "",
    val createdAt: String = "",
    val createdBy: String = "",
) {
    val working: Boolean get() = status != "ready" && status != "error"
}

@Serializable
data class KbHit(val doc: String = "", val content: String = "")

@Serializable
data class KbIn(val name: String, val description: String = "")

@Serializable
data class KbQuery(val query: String)

@Serializable
data class InviteCard(
    val id: String = "",
    val orgId: String = "",
    val orgName: String = "",
    val icon: String = "",
    val description: String = "",
    val role: String = "",
    val invitedBy: String = "",
    val expiresAt: String = "",
    val memberCount: Int = 0,
    val alreadyMember: Boolean = false,
    /** 邮箱还没验证：只能通过邀请链接接受。 */
    val linkRequired: Boolean = false,
)

@Serializable
data class OrgInvitation(
    val id: String,
    val email: String = "",
    val role: String = "",
    val expiresAt: String = "",
    val maxUses: Int = 1,
    val useCount: Int = 0,
    val pending: Boolean = false,
)

/** 购买、续费和加席位都在网页完成；网页会按 team 切到对应的团队。 */
fun teamPlanUrl(server: String, orgId: String): String =
    server.trimEnd('/') + "/?view=team-plan&team=" + java.net.URLEncoder.encode(orgId, "UTF-8")

suspend fun LunarisApi.teamHome(): TeamHome = client.get("/team/home")
suspend fun LunarisApi.teamBilling(): TeamBilling = client.get("/team/billing")
suspend fun LunarisApi.teamChats(): List<TeamChat> = client.get<DataList<TeamChat>>("/team/chats").data
suspend fun LunarisApi.setChatShared(id: String, shared: Boolean) = patchChat(id, PatchChatReq(teamShared = shared))

suspend fun LunarisApi.knowledgeBases(): List<KnowledgeBase> = client.get<DataList<KnowledgeBase>>("/team/kbs").data
suspend fun LunarisApi.createKnowledgeBase(name: String, description: String): String =
    client.call<IdResp, KbIn>("/team/kbs", HttpMethod.Post, KbIn(name.trim(), description.trim())).id
suspend fun LunarisApi.kbDocs(kb: String): List<KbDoc> = client.get<DataList<KbDoc>>("/team/kbs/$kb/documents").data
suspend fun LunarisApi.uploadKbDoc(kb: String, name: String, mime: String, bytes: ByteArray) = client.uploadRaw("/team/kbs/$kb/documents", name, mime, bytes)
suspend fun LunarisApi.deleteKbDoc(kb: String, doc: String) = client.call<Unit, Unit>("/team/kbs/$kb/documents/$doc", HttpMethod.Delete, null)
suspend fun LunarisApi.searchKb(kb: String, query: String): List<KbHit> =
    client.call<DataList<KbHit>, KbQuery>("/team/kbs/$kb/search", HttpMethod.Post, KbQuery(query.trim())).data

suspend fun LunarisApi.myInvitations(): List<InviteCard> = client.get<DataList<InviteCard>>("/me/invitations").data
suspend fun LunarisApi.acceptInvitation(id: String): AcceptInviteResp = client.call<AcceptInviteResp, Unit>("/me/invitations/$id/accept", HttpMethod.Post, null)
suspend fun LunarisApi.declineInvitation(id: String) = client.call<Unit, Unit>("/me/invitations/$id/decline", HttpMethod.Post, null)
suspend fun LunarisApi.previewInvite(token: String): InviteCard = client.call("/invitations/preview", HttpMethod.Post, AcceptInviteReq(token.trim()))

suspend fun LunarisApi.orgInvitations(): List<OrgInvitation> = client.get<DataList<OrgInvitation>>("/console/invitations").data
suspend fun LunarisApi.revokeInvitation(id: String) = client.call<Unit, Unit>("/console/invitations/$id", HttpMethod.Delete, null)
