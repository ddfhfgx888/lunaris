package app.lunaris.ui.screens

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.FileUpload
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Group
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.MenuBook
import androidx.compose.material.icons.outlined.SmartToy
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import app.lunaris.i18n.tr
import app.lunaris.net.ApiException
import app.lunaris.net.InviteCard
import app.lunaris.net.KbDoc
import app.lunaris.net.KbHit
import app.lunaris.net.KnowledgeBase
import app.lunaris.net.LunarisApi
import app.lunaris.net.OrgInfo
import app.lunaris.net.SpacePlan
import app.lunaris.net.TeamBilling
import app.lunaris.net.TeamChat
import app.lunaris.net.TeamHome
import app.lunaris.net.acceptInvitation
import app.lunaris.net.createKnowledgeBase
import app.lunaris.net.declineInvitation
import app.lunaris.net.deleteKbDoc
import app.lunaris.net.kbDocs
import app.lunaris.net.knowledgeBases
import app.lunaris.net.myInvitations
import app.lunaris.net.searchKb
import app.lunaris.net.teamBilling
import app.lunaris.net.teamChats
import app.lunaris.net.teamHome
import app.lunaris.net.teamPlanUrl
import app.lunaris.net.uploadKbDoc
import app.lunaris.net.userMessage
import app.lunaris.ui.LocalBillingOn
import app.lunaris.ui.LocalCurrencySymbol
import app.lunaris.ui.chat.LunarisSheet
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupBlock
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.money
import app.lunaris.ui.readUri
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.koin.compose.koinInject
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter

// ---------- 小工具 ----------

const val PERM_BILLING = "billing:manage"
const val PERM_KB = "kb:manage"

/** 内置角色翻译，自定义角色按原名显示。 */
internal fun roleLabel(name: String): String = when (name) {
    "所有者" -> tr("所有者")
    "管理员" -> tr("管理员")
    "成员", "" -> tr("成员")
    "数据查看者" -> tr("数据查看者")
    else -> name
}

/** 空间旁边的套餐标签；平台没启用计费时不显示。 */
internal fun planBadge(p: SpacePlan?, billingOn: Boolean): String = when {
    !billingOn || p == null -> ""
    p.locked -> tr("未开通")
    p.trial -> tr("{0} 试用", p.name)
    else -> p.name
}

private val dayFmt = DateTimeFormatter.ofPattern("yyyy-MM-dd")
private val minuteFmt = DateTimeFormatter.ofPattern("MM-dd HH:mm")
private fun local(iso: String?) = iso?.let { runCatching { OffsetDateTime.parse(it).atZoneSameInstant(ZoneId.systemDefault()) }.getOrNull() }
internal fun dayText(iso: String?): String = local(iso)?.format(dayFmt) ?: ""

/** 今年的只写月日和时间，往年的写日期。 */
internal fun whenText(iso: String?): String = local(iso)?.let { if (it.year == LocalDate.now().year) it.format(minuteFmt) else it.format(dayFmt) } ?: ""

internal fun sizeText(bytes: Long): String = when {
    bytes >= 1024 * 1024 -> "%.1f MB".format(java.util.Locale.US, bytes / 1048576.0)
    bytes >= 1024 -> "${bytes / 1024} KB"
    else -> "$bytes B"
}

/** 团队没有生效套餐时由统一的提示框说明，这里不再重复弹消息。 */
internal fun Throwable.isTeamLocked() = this is ApiException && code == "team.plan_required"
internal fun Context.showError(e: Throwable) {
    if (e is CancellationException) throw e
    if (!e.isTeamLocked()) Toast.makeText(this, e.userMessage(), Toast.LENGTH_SHORT).show()
}

internal fun Context.openWeb(url: String) {
    runCatching { startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
        .onFailure { Toast.makeText(this, tr("无法打开浏览器"), Toast.LENGTH_SHORT).show() }
}

@Composable
internal fun SpaceIcon(name: String, icon: String, size: Dp = 40.dp, personal: Boolean = false) {
    val c = LunarisTheme.colors
    Box(Modifier.size(size).clip(RoundedCornerShape(size * 0.28f)).background(if (personal) c.subtle else c.accent.copy(alpha = 0.16f)), contentAlignment = Alignment.Center) {
        val ch = icon.ifBlank { name.trim().take(if (name.trim().firstOrNull()?.isHighSurrogate() == true) 2 else 1).uppercase() }
        Text(ch, color = if (personal) c.text2 else c.accent, style = if (size < 32.dp) MaterialTheme.typography.labelMedium else MaterialTheme.typography.titleMedium, maxLines = 1)
    }
}

@Composable
internal fun Badge(text: String, locked: Boolean = false) {
    if (text.isBlank()) return
    val c = LunarisTheme.colors
    Text(
        text, Modifier.clip(CircleShape).background(if (locked) c.subtle else c.accent.copy(alpha = 0.14f)).padding(horizontal = 10.dp, vertical = 4.dp),
        style = MaterialTheme.typography.labelSmall, color = if (locked) c.text2 else c.accent, maxLines = 1,
    )
}

@Composable
private fun Panel(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(22.dp)).background(LunarisTheme.colors.surface).padding(Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s3), content = content)
}

@Composable
private fun LoadingOrError(error: String?, onRetry: () -> Unit) {
    if (error == null) Box(Modifier.fillMaxWidth().padding(Space.s6), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(24.dp), color = LunarisTheme.colors.text3, strokeWidth = 2.dp) }
    else Panel {
        Text(error, color = LunarisTheme.colors.text2, style = MaterialTheme.typography.bodyMedium)
        SecondaryButton(tr("重试"), onRetry, Modifier.fillMaxWidth())
    }
}

// ---------- 套餐未生效 ----------

@Composable
private fun lockedBody() = tr("已有的对话、项目和知识库都还在，可以继续查看。新建对话、共享、上传和邀请需要先开通团队套餐。")

@Composable
internal fun LockedNotice(canManage: Boolean, onBuy: () -> Unit) {
    val c = LunarisTheme.colors
    Panel {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s3), verticalAlignment = Alignment.CenterVertically) {
            Icon(Icons.Outlined.Lock, null, Modifier.size(20.dp), tint = c.text2)
            Text(tr("团队套餐未生效"), style = MaterialTheme.typography.titleMedium, color = c.text)
        }
        Text(lockedBody(), style = MaterialTheme.typography.bodyMedium, color = c.text2)
        if (canManage) PrimaryButton(tr("在网页开通团队套餐"), onBuy, Modifier.fillMaxWidth())
        else Text(tr("请联系团队所有者开通。"), style = MaterialTheme.typography.bodyMedium, color = c.text)
    }
}

/** 全应用唯一的“需要开通团队套餐”提示。 */
@Composable
fun TeamLockedDialog(canManage: Boolean, onBuy: () -> Unit, onDismiss: () -> Unit) {
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(tr("团队套餐未生效")) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                Text(lockedBody(), color = c.text2)
                if (!canManage) Text(tr("请联系团队所有者开通。"), color = c.text)
            }
        },
        confirmButton = { TextButton({ onDismiss(); if (canManage) onBuy() }) { Text(if (canManage) tr("在网页开通") else tr("知道了"), color = c.accent) } },
        dismissButton = if (canManage) ({ TextButton(onDismiss) { Text(tr("知道了"), color = c.text) } }) else null,
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

// ---------- 切换空间 ----------

/** 切换空间面板：个人空间与每个团队，右侧是各自的套餐；下面是待处理的邀请和创建 / 加入团队。 */
@Composable
fun SpaceSwitcherSheet(orgs: List<OrgInfo>, onSwitch: (String) -> Unit, onManage: () -> Unit, onDismiss: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val billingOn = LocalBillingOn.current
    var pending by remember { mutableIntStateOf(0) }
    LaunchedEffect(Unit) { runCatching { api.myInvitations() }.onSuccess { l -> pending = l.count { !it.alreadyMember } } }
    LunarisSheet(onDismiss) {
        Text(tr("切换空间"), Modifier.padding(horizontal = Space.s6, vertical = Space.s2), style = MaterialTheme.typography.titleMedium, color = c.text2)
        Column(Modifier.heightIn(max = 460.dp).verticalScroll(rememberScrollState())) {
            orgs.forEach { o ->
                val personal = o.type == "personal"
                val name = if (personal) tr("个人空间") else o.name
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = !o.active) { onDismiss(); onSwitch(o.id) }.padding(horizontal = Space.s6, vertical = Space.s3),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s3),
                ) {
                    SpaceIcon(name, o.icon, personal = personal)
                    Column(Modifier.weight(1f)) {
                        Text(name, color = c.text, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(
                            if (personal) tr("只有你自己能看到") else roleLabel(o.role) + tr(" · {0} 人", o.memberCount),
                            color = c.text3, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Badge(planBadge(o.plan, billingOn), o.plan?.locked == true)
                    if (o.active) Icon(Icons.Outlined.Check, tr("当前空间"), tint = c.accent)
                }
            }
        }
        Row(
            Modifier.fillMaxWidth().clickable { onDismiss(); onManage() }.padding(horizontal = Space.s6, vertical = Space.s3),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s3),
        ) {
            Box(Modifier.size(40.dp).clip(RoundedCornerShape(11.dp)).background(c.subtle), contentAlignment = Alignment.Center) { Icon(Icons.Outlined.Add, null, tint = c.text) }
            Text(tr("创建或加入团队"), Modifier.weight(1f), color = c.text, style = MaterialTheme.typography.titleMedium)
            if (pending > 0) Badge(tr("{0} 个邀请", pending))
        }
    }
}

/** 发给自己的团队邀请：接受后切换过去，也可以拒绝。没有邀请时不占位置。 */
@Composable
internal fun PendingInvites(onJoined: (String) -> Unit) {
    val api: LunarisApi = koinInject()
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<InviteCard>>(emptyList()) }
    var busy by remember { mutableStateOf<String?>(null) }
    var tick by remember { mutableIntStateOf(0) }
    LaunchedEffect(tick) { runCatching { api.myInvitations() }.onSuccess { l -> list = l.filter { !it.alreadyMember } } }
    if (list.isEmpty()) return
    SectionLabel(tr("发给你的邀请"))
    list.forEach { card ->
        Panel {
            InviteCardBody(card)
            if (card.linkRequired) Text(tr("请先验证邮箱，或打开邀请邮件里的链接来接受。"), style = MaterialTheme.typography.bodyMedium, color = LunarisTheme.colors.warning)
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                SecondaryButton(tr("拒绝"), {
                    busy = card.id
                    scope.launch { runCatching { api.declineInvitation(card.id) }.onFailure { ctx.showError(it) }; busy = null; tick++ }
                }, Modifier.weight(1f), enabled = busy == null && !card.linkRequired)
                PrimaryButton(tr("加入"), {
                    busy = card.id
                    scope.launch {
                        runCatching { api.acceptInvitation(card.id) }.onSuccess { onJoined(it.orgId) }.onFailure { ctx.showError(it) }
                        busy = null
                    }
                }, Modifier.weight(1f), enabled = busy == null && !card.linkRequired, loading = busy == card.id)
            }
        }
    }
}

@Composable
internal fun InviteCardBody(card: InviteCard) {
    val c = LunarisTheme.colors
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s3)) {
        SpaceIcon(card.orgName, card.icon)
        Column(Modifier.weight(1f)) {
            Text(card.orgName, style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(roleLabel(card.role) + tr(" · {0} 人", card.memberCount), style = MaterialTheme.typography.bodyMedium, color = c.text3)
        }
    }
    if (card.description.isNotBlank()) Text(card.description, style = MaterialTheme.typography.bodyMedium, color = c.text2)
    if (card.invitedBy.isNotBlank()) Text(tr("{0} 邀请你加入", card.invitedBy), style = MaterialTheme.typography.bodyMedium, color = c.text2)
    Text(tr("团队看不到你个人空间里的内容。邀请 {0} 前有效。", dayText(card.expiresAt)), style = MaterialTheme.typography.bodySmall, color = c.text3)
}

// ---------- 团队主页 ----------

/** 团队主页：公告、套餐与额度、团队内容入口、最近共享。购买、续费和加席位打开网页。 */
@Composable
fun TeamHomeScreen(
    org: OrgInfo, server: String, onBack: () -> Unit, onOpen: (app.lunaris.ui.Dest) -> Unit, onChat: (String) -> Unit, onProject: (String) -> Unit,
) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val ctx = LocalContext.current
    var home by remember(org.id) { mutableStateOf<TeamHome?>(null) }
    var billing by remember(org.id) { mutableStateOf<TeamBilling?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var tick by remember { mutableIntStateOf(0) }
    LaunchedEffect(org.id, tick) {
        error = null
        runCatching { api.teamHome() }.onSuccess { home = it }.onFailure { if (it is CancellationException) throw it; error = it.userMessage() }
        runCatching { api.teamBilling() }.onSuccess { billing = it }
    }
    // 从浏览器付完款回来时刷新
    var first by remember { mutableStateOf(true) }
    androidx.lifecycle.compose.LifecycleResumeEffect(Unit) {
        if (first) first = false else tick++
        onPauseOrDispose { }
    }
    val buy = { ctx.openWeb(teamPlanUrl(server, org.id)) }
    Page(tr("团队主页"), onBack) {
        val h = home
        if (h == null) { LoadingOrError(error) { tick++ }; return@Page }
        val canBill = PERM_BILLING in h.permissions
        Panel {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s3)) {
                SpaceIcon(h.name, h.icon, 48.dp)
                Column(Modifier.weight(1f)) {
                    Text(h.name, style = MaterialTheme.typography.titleLarge, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(roleLabel(org.role) + tr(" · {0} 人", h.counts.members), style = MaterialTheme.typography.bodyMedium, color = c.text3)
                }
            }
            if (h.description.isNotBlank()) Text(h.description, style = MaterialTheme.typography.bodyMedium, color = c.text2)
            if (h.announcement.isNotBlank()) Text(
                tr("公告：{0}", h.announcement), Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(c.subtle).padding(Space.s3),
                style = MaterialTheme.typography.bodyMedium, color = c.text,
            )
        }

        if (h.locked) LockedNotice(canBill, buy)

        GroupCard {
            GroupRow(tr("共享对话"), icon = Icons.Outlined.ChatBubbleOutline, value = "${h.counts.chats}", onClick = { onOpen(app.lunaris.ui.Dest.TeamChats) })
            GroupRow(tr("知识库"), icon = Icons.Outlined.MenuBook, value = "${h.counts.knowledge}", onClick = { onOpen(app.lunaris.ui.Dest.TeamKnowledge) })
            GroupRow(tr("团队项目"), icon = Icons.Outlined.Folder, value = "${h.counts.projects}", onClick = { onOpen(app.lunaris.ui.Dest.Projects) })
            GroupRow(tr("团队助手"), icon = Icons.Outlined.SmartToy, value = "${h.counts.assistants}", onClick = { onOpen(app.lunaris.ui.Dest.Assistants) })
            GroupRow(
                tr("成员与邀请"), icon = Icons.Outlined.Group, value = "${h.counts.members}",
                subtitle = if (h.counts.invites > 0) tr("{0} 个邀请待接受", h.counts.invites) else null, onClick = { onOpen(app.lunaris.ui.Dest.OrgDetail) },
            )
        }

        if (!h.billingDisabled && !h.locked) QuotaPanel(h, billing, canBill, buy)

        SectionLabel(tr("最近共享"))
        if (h.recent.isEmpty()) Hint(tr("还没有共享的内容。在对话右上角可以把对话共享给团队。"))
        else GroupCard {
            h.recent.forEach { r ->
                GroupRow(
                    r.name.ifBlank { tr("新对话") },
                    icon = when (r.kind) { "project" -> Icons.Outlined.Folder; "assistant" -> Icons.Outlined.SmartToy; else -> Icons.Outlined.ChatBubbleOutline },
                    subtitle = listOf(r.author, whenText(r.at)).filter { it.isNotBlank() }.joinToString(" · "),
                    onClick = {
                        when (r.kind) { "project" -> onProject(r.id); "assistant" -> onOpen(app.lunaris.ui.Dest.Assistants); else -> onChat(r.id) }
                    },
                )
            }
        }
        Hint(tr("只统计用量数字，管理员看不到成员的私人对话"))
    }
}

@Composable
private fun QuotaPanel(h: TeamHome, b: TeamBilling?, canBill: Boolean, onBuy: () -> Unit) {
    val c = LunarisTheme.colors
    val q = h.quota
    SectionLabel(tr("套餐与额度"))
    Panel {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(b?.plan?.name?.ifBlank { null } ?: tr("团队套餐"), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text)
            if (b?.period?.free == true) Badge(tr("试用"))
        }
        val until = dayText(b?.period?.paidThrough)
        Text(
            tr("席位 {0} / {1}", q.members, q.seats) + (if (until.isNotEmpty()) tr(" · 有效期至 {0}", until) else ""),
            style = MaterialTheme.typography.bodyMedium, color = c.text2,
        )
        if (q.limited) {
            Text(if (q.quotaMode == "shared") tr("全队共用一份额度") else tr("每人一份额度，下面是你自己的"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
            WindowBar(tr("5 小时配额"), q.windows.fiveHour)
            WindowBar(tr("7 天配额"), q.windows.sevenDay)
            q.memberWindows?.let { m ->
                Text(tr("你个人的上限"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
                WindowBar(tr("5 小时配额"), m.fiveHour)
                WindowBar(tr("7 天配额"), m.sevenDay)
            }
        }
        val sym = LocalCurrencySymbol.current
        Text(
            when {
                !q.extraEnabled -> tr("额度用完后需要等待恢复。团队没有开启额外用量，不会动用你的个人余额。")
                q.creditCapAmount != null -> tr("额度用完后使用团队额外用量：你本月已用 {0}，上限 {1}。", money(sym, q.creditUsedMonthAmount), money(sym, q.creditCapAmount))
                else -> tr("额度用完后使用团队额外用量：你本月已用 {0}。", money(sym, q.creditUsedMonthAmount))
            },
            style = MaterialTheme.typography.bodySmall, color = c.text3,
        )
        if (canBill) SecondaryButton(tr("在网页续费或加席位"), onBuy, Modifier.fillMaxWidth())
    }
}

// ---------- 共享对话 ----------

@Composable
fun TeamChatsScreen(onBack: () -> Unit, onChat: (String) -> Unit) {
    val api: LunarisApi = koinInject()
    var list by remember { mutableStateOf<List<TeamChat>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var query by rememberSaveable { mutableStateOf("") }
    var tick by remember { mutableIntStateOf(0) }
    LaunchedEffect(tick) {
        error = null
        runCatching { api.teamChats() }.onSuccess { list = it }.onFailure { if (it is CancellationException) throw it; error = it.userMessage() }
    }
    Page(tr("共享对话"), onBack) {
        val all = list
        if (all == null) { LoadingOrError(error) { tick++ }; return@Page }
        if (all.isEmpty()) { Hint(tr("还没有共享的对话。打开自己的对话，点右上角的“共享给团队”，同事就能查看并接着发言。")); return@Page }
        Field(query, { query = it }, tr("搜索标题或同事"), Modifier.fillMaxWidth())
        val q = query.trim()
        val shown = all.filter { q.isEmpty() || it.title.contains(q, true) || it.author.contains(q, true) || it.projectName.contains(q, true) }
        if (shown.isEmpty()) Hint(tr("没有找到符合条件的内容。"))
        else GroupCard {
            shown.forEach { ch ->
                GroupRow(
                    ch.title.ifBlank { tr("新对话") }, icon = Icons.Outlined.ChatBubbleOutline,
                    subtitle = listOf(if (ch.mine) tr("我") else ch.author, ch.projectName, whenText(ch.updatedAt)).filter { it.isNotBlank() }.joinToString(" · "),
                    onClick = { onChat(ch.id) },
                )
            }
        }
    }
}

// ---------- 知识库 ----------

/** 知识库：列表 → 文档列表、查找内容、上传。新建与上传需要“维护知识库”权限。 */
@Composable
fun TeamKnowledgeScreen(org: OrgInfo, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    val canManage = PERM_KB in org.permissions
    var list by remember { mutableStateOf<List<KnowledgeBase>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var openId by rememberSaveable { mutableStateOf<String?>(null) }
    var creating by remember { mutableStateOf(false) }
    var tick by remember { mutableIntStateOf(0) }
    LaunchedEffect(tick) {
        error = null
        runCatching { api.knowledgeBases() }.onSuccess { list = it }.onFailure { if (it is CancellationException) throw it; error = it.userMessage() }
    }
    val open = list?.firstOrNull { it.id == openId }
    if (open != null) { KnowledgeDetail(open, canManage) { openId = null; tick++ }; return }

    Page(tr("知识库"), onBack) {
        val all = list
        if (all == null) { LoadingOrError(error) { tick++ }; return@Page }
        if (all.isEmpty()) Hint(if (canManage) tr("还没有知识库。新建一个并上传文档，团队对话就能引用里面的内容。") else tr("还没有知识库。团队管理员上传文档后会出现在这里。"))
        else GroupCard {
            all.forEach { k ->
                GroupRow(
                    k.name, icon = Icons.Outlined.MenuBook,
                    subtitle = tr("{0} 个文档", k.docCount) + (if (k.size > 0) " · " + sizeText(k.size) else "") + (if (k.description.isNotBlank()) " · " + k.description else ""),
                    value = if (k.readyCount < k.docCount) tr("处理中") else null, onClick = { openId = k.id },
                )
            }
        }
        if (canManage) SecondaryButton(tr("新建知识库"), { creating = true }, Modifier.fillMaxWidth())
    }
    if (creating) {
        var name by remember { mutableStateOf("") }
        var desc by remember { mutableStateOf("") }
        var busy by remember { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { if (!busy) creating = false },
            title = { Text(tr("新建知识库")) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                    Field(name, { name = it.take(60) }, tr("名称"), Modifier.fillMaxWidth())
                    Field(desc, { desc = it.take(500) }, tr("说明（可选）"), Modifier.fillMaxWidth(), singleLine = false)
                }
            },
            confirmButton = {
                TextButton({
                    busy = true
                    scope.launch {
                        runCatching { api.createKnowledgeBase(name, desc) }.onSuccess { id -> creating = false; openId = id; tick++ }.onFailure { creating = !it.isTeamLocked(); ctx.showError(it) }
                        busy = false
                    }
                }, enabled = !busy && name.isNotBlank()) { Text(tr("新建"), color = c.accent) }
            },
            dismissButton = { TextButton({ creating = false }, enabled = !busy) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface, shape = RoundedCornerShape(28.dp),
        )
    }
}

@Composable
private fun KnowledgeDetail(kb: KnowledgeBase, canManage: Boolean, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var docs by remember { mutableStateOf<List<KbDoc>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var tick by remember { mutableIntStateOf(0) }
    var uploading by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf<KbDoc?>(null) }
    var query by remember { mutableStateOf("") }
    var searching by remember { mutableStateOf(false) }
    var hits by remember { mutableStateOf<List<KbHit>?>(null) }
    LaunchedEffect(tick) {
        // 文档在后台解析，处理完之前每 3 秒刷新一次
        while (true) {
            runCatching { api.kbDocs(kb.id) }.onSuccess { docs = it; error = null }.onFailure { if (it is CancellationException) throw it; error = it.userMessage() }
            if (docs?.any { it.working } != true) break
            delay(3000)
        }
    }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetMultipleContents()) { uris ->
        if (uris.isEmpty()) return@rememberLauncherForActivityResult
        scope.launch {
            uploading = true
            for (uri in uris) {
                val f = withContext(Dispatchers.IO) { readUri(ctx, uri) }
                if (f == null) { Toast.makeText(ctx, tr("无法读取文件，或文件超过 20MB"), Toast.LENGTH_SHORT).show(); continue }
                val r = runCatching { api.uploadKbDoc(kb.id, f.first, f.second, f.third) }.onFailure { ctx.showError(it) }
                if (r.exceptionOrNull()?.isTeamLocked() == true) break
            }
            uploading = false
            tick++
        }
    }
    Page(kb.name, onBack) {
        if (kb.description.isNotBlank()) Hint(kb.description)
        if (canManage) PrimaryButton(tr("上传文档"), { picker.launch("*/*") }, Modifier.fillMaxWidth(), loading = uploading)
        val list = docs
        if (list == null) { LoadingOrError(error) { tick++ }; return@Page }
        if (list.any { it.status == "ready" }) {
            SectionLabel(tr("查找内容"))
            GroupCard {
                GroupBlock {
                    Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                        Field(query, { query = it }, tr("输入问题或关键词"), Modifier.fillMaxWidth())
                        SecondaryButton(tr("查找"), {
                            searching = true
                            scope.launch { runCatching { api.searchKb(kb.id, query) }.onSuccess { hits = it }.onFailure { ctx.showError(it) }; searching = false }
                        }, Modifier.fillMaxWidth(), enabled = query.isNotBlank(), loading = searching)
                        hits?.let { found ->
                            if (found.isEmpty()) Text(tr("没有找到相关内容。"), color = c.text2, style = MaterialTheme.typography.bodyMedium)
                            found.forEach { h ->
                                Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(c.subtle).padding(Space.s3), verticalArrangement = Arrangement.spacedBy(Space.s1)) {
                                    Text(h.doc, style = MaterialTheme.typography.labelMedium, color = c.text2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    Text(h.content, style = MaterialTheme.typography.bodyMedium, color = c.text, maxLines = 12, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        }
                    }
                }
            }
        }
        SectionLabel(tr("文档"))
        if (list.isEmpty()) Hint(tr("还没有文档。"))
        else GroupCard {
            list.forEach { d ->
                GroupRow(
                    d.name, icon = if (d.working) Icons.Outlined.FileUpload else Icons.Outlined.Description,
                    subtitle = if (d.status == "error") d.error.ifBlank { tr("处理失败") } else listOf(sizeText(d.size), d.createdBy, whenText(d.createdAt)).filter { it.isNotBlank() }.joinToString(" · "),
                    value = when (d.status) { "ready" -> null; "error" -> tr("失败"); else -> tr("处理中") },
                    onClick = if (canManage) ({ deleting = d }) else null,
                )
            }
        }
    }
    deleting?.let { d ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(tr("删除这个文档？")) },
            text = { Text(tr("“{0}”会从知识库里移除，团队对话不再引用它。删除后无法恢复。", d.name)) },
            confirmButton = {
                TextButton({
                    deleting = null
                    scope.launch { runCatching { api.deleteKbDoc(kb.id, d.id) }.onFailure { ctx.showError(it) }; tick++ }
                }) { Text(tr("删除"), color = c.danger) }
            },
            dismissButton = { TextButton({ deleting = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface, shape = RoundedCornerShape(28.dp),
        )
    }
}
