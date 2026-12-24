package app.lunaris.ui.screens

import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AccountCircle
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Business
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Group
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material.icons.outlined.Mail
import androidx.compose.material.icons.outlined.PersonAdd
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.RadioButtonDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.lunaris.i18n.tr
import app.lunaris.net.CreateOrgInviteReq
import app.lunaris.net.CreateOrgInviteResp
import app.lunaris.net.InviteCard
import app.lunaris.net.LunarisApi
import app.lunaris.net.OrgInfo
import app.lunaris.net.OrgInvitation
import app.lunaris.net.OrgMemberItem
import app.lunaris.net.OrgOverviewResp
import app.lunaris.net.OrgRoleItem
import app.lunaris.net.PatchOrgReq
import app.lunaris.net.PatchOrgSettingsReq
import app.lunaris.net.TeamSeats
import app.lunaris.net.orgInvitations
import app.lunaris.net.previewInvite
import app.lunaris.net.revokeInvitation
import app.lunaris.net.teamBilling
import app.lunaris.net.userMessage
import app.lunaris.ui.LocalBillingOn
import app.lunaris.ui.LocalCurrencySymbol
import app.lunaris.ui.Phase
import app.lunaris.ui.chat.rememberCopier
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.money
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

/** 所有者角色的固定 id（与服务端一致）。 */
private const val ROLE_OWNER = "00000000-0000-0000-0000-0000000000a1"
private const val ROLE_MEMBER = "00000000-0000-0000-0000-0000000000a3"

@Composable
private fun OrgDialog(
    title: String, confirm: String, onConfirm: () -> Unit, onDismiss: () -> Unit,
    enabled: Boolean = true, danger: Boolean = false, busy: Boolean = false, content: @Composable ColumnScope.() -> Unit,
) {
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text(title) },
        text = { Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s3), content = content) },
        confirmButton = { TextButton(onConfirm, enabled = enabled && !busy) { Text(if (busy) tr("请稍候…") else confirm, color = if (danger) c.danger else c.accent) } },
        dismissButton = { TextButton(onDismiss, enabled = !busy) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

@Composable
private fun RolePicker(roles: List<OrgRoleItem>, selected: String, onSelect: (String) -> Unit) {
    val c = LunarisTheme.colors
    Column {
        roles.forEach { r ->
            Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).clickable { onSelect(r.id) }, verticalAlignment = Alignment.CenterVertically) {
                RadioButton(r.id == selected, { onSelect(r.id) }, colors = RadioButtonDefaults.colors(selectedColor = c.accent))
                Text(roleLabel(r.name), style = MaterialTheme.typography.bodyLarge, color = c.text)
            }
        }
    }
}

/** 空间与团队：切换、收到的邀请、创建团队、粘贴邀请链接加入。 */
@Composable
fun OrganizationsScreen(
    session: Phase.SignedIn,
    onBack: () -> Unit,
    onSwitchOrg: (String) -> Unit,
    onOpenDetail: () -> Unit,
    onOpenHome: () -> Unit,
) {
    val api: LunarisApi = koinInject()
    val c = LunarisTheme.colors
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    val billingOn = LocalBillingOn.current
    val canCreate = session.me.platformRole == "admin" || session.boot.orgCreation.enabled
    val team = session.orgs.firstOrNull { it.active && it.type == "team" }
    var createOpen by remember { mutableStateOf(false) }
    var joinOpen by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }

    Page(tr("空间与团队"), onBack) {
        PendingInvites(onSwitchOrg)
        SectionLabel(tr("我的空间"))
        GroupCard {
            session.orgs.forEach { o ->
                val personal = o.type == "personal"
                GroupRow(
                    label = if (personal) tr("个人空间") else o.name,
                    icon = if (personal) Icons.Outlined.AccountCircle else Icons.Outlined.Business,
                    subtitle = listOf(if (personal) tr("只有你自己能看到") else roleLabel(o.role) + tr(" · {0} 人", o.memberCount), planBadge(o.plan, billingOn)).filter { it.isNotBlank() }.joinToString(" · "),
                    onClick = if (o.active) null else ({ onSwitchOrg(o.id) }),
                    trailing = { if (o.active) Icon(Icons.Outlined.Check, tr("当前空间"), tint = c.accent) },
                )
            }
        }
        if (team != null) {
            SectionLabel(team.name)
            GroupCard {
                GroupRow(tr("团队主页"), icon = Icons.Outlined.Business, onClick = onOpenHome)
                GroupRow(tr("成员与邀请"), icon = Icons.Outlined.Group, onClick = onOpenDetail)
            }
        }
        SectionLabel(tr("创建或加入团队"))
        GroupCard {
            if (canCreate) GroupRow(tr("创建团队"), icon = Icons.Outlined.Add, subtitle = tr("和同事共享对话、项目、助手与知识库"), onClick = { createOpen = true })
            GroupRow(tr("通过邀请加入"), icon = Icons.Outlined.Key, subtitle = tr("粘贴同事发来的邀请链接"), onClick = { joinOpen = true })
        }
    }

    if (createOpen) {
        var name by remember { mutableStateOf("") }
        var desc by remember { mutableStateOf("") }
        OrgDialog(tr("创建团队"), tr("创建并进入"), {
            busy = true
            scope.launch {
                runCatching { api.createOrg(name, desc) }
                    .onSuccess { r -> createOpen = false; onSwitchOrg(r.id) }
                    .onFailure { ctx.showError(it) }
                busy = false
            }
        }, { createOpen = false }, enabled = name.isNotBlank(), busy = busy) {
            Field(name, { name = it }, tr("团队名称"), Modifier.fillMaxWidth())
            Field(desc, { desc = it }, tr("团队简介（可选）"), Modifier.fillMaxWidth(), singleLine = false)
            Text(tr("你的个人空间保持不变，团队看不到里面的内容。"), style = MaterialTheme.typography.bodySmall, color = c.text2)
        }
    }

    if (joinOpen) {
        var token by remember { mutableStateOf("") }
        var card by remember { mutableStateOf<InviteCard?>(null) }
        var error by remember { mutableStateOf<String?>(null) }
        // 先看清楚是哪个团队、谁邀请、什么角色，再确认加入
        OrgDialog(tr("通过邀请加入"), if (card == null) tr("查看邀请") else if (card?.alreadyMember == true) tr("进入团队") else tr("加入团队"), {
            busy = true; error = null
            scope.launch {
                val cur = card
                if (cur == null) runCatching { api.previewInvite(token) }.onSuccess { card = it }.onFailure { error = it.userMessage() }
                else if (cur.alreadyMember) { joinOpen = false; onSwitchOrg(cur.orgId) }
                else runCatching { api.acceptInvite(token) }.onSuccess { r -> joinOpen = false; onSwitchOrg(r.orgId) }.onFailure { error = it.userMessage() }
                busy = false
            }
        }, { joinOpen = false }, enabled = token.isNotBlank(), busy = busy) {
            val cur = card
            if (cur == null) Field(token, { token = it; error = null }, tr("邀请链接"), Modifier.fillMaxWidth())
            else {
                InviteCardBody(cur)
                if (cur.alreadyMember) Text(tr("你已经在这个团队里了。"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
            }
            error?.let { Text(it, style = MaterialTheme.typography.bodyMedium, color = c.danger) }
        }
    }
}

/** 等待用户确认的成员操作。 */
private sealed interface MemberConfirm {
    val m: OrgMemberItem
    data class Owner(override val m: OrgMemberItem) : MemberConfirm
    data class Transfer(override val m: OrgMemberItem) : MemberConfirm
    data class Remove(override val m: OrgMemberItem) : MemberConfirm
    data class Disable(override val m: OrgMemberItem) : MemberConfirm
}

/** 成员与邀请：成员角色、停用与移除、邮箱 / 链接邀请、待接受的邀请、团队资料、退出或解散。 */
@Composable
fun OrgDetailScreen(
    org: OrgInfo,
    meId: String,
    siteBase: String,
    onBack: () -> Unit,
    onRefreshOrgs: () -> Unit,
    onSwitchedOrg: (String) -> Unit,
) {
    val api: LunarisApi = koinInject()
    val c = LunarisTheme.colors
    val ctx = LocalContext.current
    val copy = rememberCopier()
    val scope = rememberCoroutineScope()
    val billingOn = LocalBillingOn.current
    val sym = LocalCurrencySymbol.current
    fun toast(t: String) = Toast.makeText(ctx, t, Toast.LENGTH_SHORT).show()

    val canRead = "member:read" in org.permissions
    val canWrite = "member:write" in org.permissions
    val canInvite = "invite:create" in org.permissions
    val canEdit = "org:write" in org.permissions

    var overview by remember { mutableStateOf<OrgOverviewResp?>(null) }
    var members by remember { mutableStateOf<List<OrgMemberItem>?>(null) }
    var roles by remember { mutableStateOf<List<OrgRoleItem>>(emptyList()) }
    var invites by remember { mutableStateOf<List<OrgInvitation>>(emptyList()) }
    var seats by remember { mutableStateOf<TeamSeats?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var tick by remember { mutableIntStateOf(0) }
    var query by remember { mutableStateOf("") }

    var inviteOpen by remember { mutableStateOf(false) }
    var lastInvite by remember { mutableStateOf<CreateOrgInviteResp?>(null) }
    var editOpen by remember { mutableStateOf(false) }
    var leaveOpen by remember { mutableStateOf(false) }
    var dissolveOpen by remember { mutableStateOf(false) }
    var action by remember { mutableStateOf<OrgMemberItem?>(null) }
    var confirm by remember { mutableStateOf<MemberConfirm?>(null) }
    var revoking by remember { mutableStateOf<OrgInvitation?>(null) }
    var busy by remember { mutableStateOf(false) }

    LaunchedEffect(org.id, tick) {
        error = null
        if (org.permissions.isNotEmpty()) runCatching { api.consoleOverview() }.onSuccess { overview = it }
        if (canRead) runCatching { api.consoleMembers() }.onSuccess { members = it }.onFailure { error = it.userMessage() }
        if (canRead || canInvite) runCatching { api.consoleRoles() }.onSuccess { roles = it.data }
        if (canInvite) runCatching { api.orgInvitations() }.onSuccess { l -> invites = l.filter { it.pending } }
        if (billingOn) runCatching { api.teamBilling() }.onSuccess { b -> seats = b.seats.takeIf { !b.locked } }
    }
    val isOwner = members?.firstOrNull { it.userId == meId }?.isOwner ?: org.isOwner
    // 只有所有者能授予所有者
    val grantable = roles.filter { isOwner || it.id != ROLE_OWNER }

    /** 执行一个成员操作：成功提示、刷新；套餐未生效时由统一提示说明。 */
    fun run(done: String, block: suspend () -> Unit) {
        busy = true
        scope.launch {
            runCatching { block() }.onSuccess { toast(done); onRefreshOrgs(); tick++ }.onFailure { ctx.showError(it) }
            busy = false; confirm = null; revoking = null
        }
    }

    Page(tr("成员与邀请"), onBack) {
        seats?.let { s ->
            Hint(tr("席位 {0} / {1}", s.used, s.total) + tr("。待接受的邀请不占席位，对方加入时才占用。"))
        }
        if (canInvite || canEdit) GroupCard {
            if (canInvite) GroupRow(tr("邀请同事"), icon = Icons.Outlined.PersonAdd, subtitle = tr("按邮箱发送，或生成链接"), onClick = { inviteOpen = true })
            if (canEdit) GroupRow(tr("团队资料与指令"), icon = Icons.Outlined.Settings, subtitle = tr("名称、公告、团队指令、成员共享"), onClick = { editOpen = true })
        }

        lastInvite?.let { r ->
            val url = r.link.ifBlank { siteBase.trimEnd('/') + r.path }
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(22.dp)).background(c.surface).padding(Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                Text(if (r.emailSent) tr("邀请邮件已发送。也可以把这个链接发给对方：") else tr("把这个链接发给对方（只显示这一次）："), style = MaterialTheme.typography.bodyMedium, color = c.text2)
                Text(url, style = MaterialTheme.typography.bodySmall, color = c.text, maxLines = 2, overflow = TextOverflow.Ellipsis)
                SecondaryButton(tr("复制邀请链接"), { copy(url) }, Modifier.fillMaxWidth())
            }
        }

        overview?.stats?.let { st ->
            GroupCard {
                GroupRow(tr("近 30 天请求"), value = "${st.requests30d}")
                if (billingOn) GroupRow(tr("本月用量"), value = money(sym, st.monthCostAmount) + (if (st.monthlyBudgetAmount > 0) " / " + money(sym, st.monthlyBudgetAmount) else ""))
            }
        }

        if (invites.isNotEmpty()) {
            SectionLabel(tr("待接受的邀请（{0}）", invites.size))
            GroupCard {
                invites.forEach { i ->
                    GroupRow(
                        i.email.ifBlank { tr("公开链接") }, icon = if (i.email.isBlank()) Icons.Outlined.Key else Icons.Outlined.Mail,
                        subtitle = roleLabel(i.role) + " · " + tr("{0} 前有效", dayText(i.expiresAt)) + (if (i.email.isBlank()) " · " + (if (i.maxUses == 0) tr("已用 {0} 次，不限次数", i.useCount) else tr("已用 {0} / {1} 次", i.useCount, i.maxUses)) else ""),
                        onClick = { revoking = i },
                    )
                }
            }
        }

        if (canRead) {
            val all = members
            SectionLabel(tr("成员（{0}）", all?.size ?: org.memberCount))
            if (all == null) Hint(error ?: tr("正在加载…"))
            else {
                if (all.size > 8) Field(query, { query = it }, tr("搜索姓名或邮箱"), Modifier.fillMaxWidth())
                val q = query.trim()
                GroupCard {
                    all.filter { q.isEmpty() || it.email.contains(q, true) || it.displayName.contains(q, true) }.forEach { m ->
                        GroupRow(
                            label = m.displayName.ifBlank { m.email.substringBefore('@') } + (if (m.userId == meId) tr("（我）") else ""),
                            icon = Icons.Outlined.AccountCircle,
                            subtitle = m.email + (if (m.status == "active") "" else " · " + tr("已停用")),
                            value = if (m.roleId.startsWith("00000000-")) roleLabel(m.role) else m.role,
                            onClick = if (canWrite && m.userId != meId && (isOwner || !m.isOwner)) ({ action = m }) else null,
                        )
                    }
                }
            }
        }

        GroupCard {
            GroupRow(tr("退出团队"), subtitle = tr("退出后会回到个人空间。"), danger = true, onClick = { leaveOpen = true })
            if (isOwner) GroupRow(tr("解散团队"), subtitle = tr("永久删除团队和里面的全部内容"), danger = true, onClick = { dissolveOpen = true })
        }
    }

    // 成员操作：先选动作，影响大的再单独确认
    action?.let { m ->
        var role by remember(m.userId) { mutableStateOf(m.roleId) }
        val who = m.displayName.ifBlank { m.email }
        OrgDialog(who, tr("保存角色"), {
            action = null
            if (role == ROLE_OWNER) confirm = MemberConfirm.Owner(m)
            else run(tr("角色已更新")) { api.consolePatchMember(m.userId, roleId = role) }
        }, { action = null }, enabled = role != m.roleId && roles.isNotEmpty()) {
            Text(m.email, style = MaterialTheme.typography.bodyMedium, color = c.text2)
            if (roles.isNotEmpty()) RolePicker(grantable, role) { role = it }
            if (m.status == "active") SecondaryButton(tr("停用"), { action = null; confirm = MemberConfirm.Disable(m) }, Modifier.fillMaxWidth())
            else SecondaryButton(tr("重新启用"), { action = null; run(tr("已启用成员")) { api.consolePatchMember(m.userId, status = "active") } }, Modifier.fillMaxWidth())
            if (isOwner && !m.isOwner && m.status == "active") SecondaryButton(tr("移交所有者"), { action = null; confirm = MemberConfirm.Transfer(m) }, Modifier.fillMaxWidth())
            SecondaryButton(tr("移出团队"), { action = null; confirm = MemberConfirm.Remove(m) }, Modifier.fillMaxWidth(), danger = true)
        }
    }

    confirm?.let { k ->
        val who = k.m.displayName.ifBlank { k.m.email }
        when (k) {
            is MemberConfirm.Owner -> OrgDialog(tr("设为所有者？"), tr("确认"), { run(tr("角色已更新")) { api.consolePatchMember(k.m.userId, roleId = ROLE_OWNER, confirm = true) } }, { confirm = null }, busy = busy, danger = true) {
                Text(tr("把「{0}」设为所有者？所有者可以管理套餐、移除成员和解散团队。", who), color = c.text2)
            }
            is MemberConfirm.Transfer -> OrgDialog(tr("移交团队所有者"), tr("确认移交"), { run(tr("已移交团队所有者")) { api.consoleTransferOwner(k.m.userId) } }, { confirm = null }, busy = busy, danger = true) {
                Text(tr("把所有者身份移交给「{0}」？对方会接管套餐、席位与团队额度，你会变成管理员。", who), color = c.text2)
            }
            is MemberConfirm.Remove -> OrgDialog(tr("移出团队？"), tr("移除"), { run(tr("已移出团队")) { api.consoleRemoveMember(k.m.userId) } }, { confirm = null }, busy = busy, danger = true) {
                Text(tr("把 {0} 移出团队？席位会立即空出来；对方在团队里的内容保留，但不再能访问，已发出的公开链接也会失效。", k.m.email), color = c.text2)
            }
            is MemberConfirm.Disable -> OrgDialog(tr("停用成员？"), tr("停用"), { run(tr("已停用成员")) { api.consolePatchMember(k.m.userId, status = "disabled") } }, { confirm = null }, busy = busy, danger = true) {
                Text(tr("{0} 将不能再进入团队，席位会空出来。之后可以重新启用。", who), color = c.text2)
            }
        }
    }

    revoking?.let { i ->
        OrgDialog(tr("撤销邀请？"), tr("撤销"), { run(tr("邀请已撤销")) { api.revokeInvitation(i.id) } }, { revoking = null }, busy = busy, danger = true) {
            Text(if (i.email.isBlank()) tr("这个链接会立即失效，已经加入的人不受影响。") else tr("发给 {0} 的邀请会立即失效。", i.email), color = c.text2)
        }
    }

    if (inviteOpen) {
        var byLink by remember { mutableStateOf(false) }
        var email by remember { mutableStateOf("") }
        var role by remember { mutableStateOf(ROLE_MEMBER) }
        var maxUses by remember { mutableIntStateOf(10) }
        OrgDialog(tr("邀请同事"), if (byLink) tr("生成链接") else tr("发送邀请"), {
            busy = true
            scope.launch {
                runCatching { api.consoleCreateInvite(if (byLink) CreateOrgInviteReq(roleId = role, maxUses = maxUses) else CreateOrgInviteReq(email = email.trim(), roleId = role)) }
                    .onSuccess { r -> inviteOpen = false; lastInvite = r; tick++ }
                    .onFailure { if (it.isTeamLocked()) inviteOpen = false; ctx.showError(it) }
                busy = false
            }
        }, { inviteOpen = false }, enabled = byLink || '@' in email, busy = busy) {
            Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                Pill(tr("按邮箱"), { byLink = false }, selected = !byLink)
                Pill(tr("用链接"), { byLink = true }, selected = byLink)
            }
            if (byLink) {
                Text(tr("可用次数"), style = MaterialTheme.typography.labelMedium, color = c.text2)
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    listOf(1 to "1", 10 to "10", 50 to "50", 0 to tr("不限")).forEach { (n, label) -> Pill(label, { maxUses = n }, selected = maxUses == n) }
                }
            } else Field(email, { email = it }, tr("对方的邮箱"), Modifier.fillMaxWidth(), keyboardType = KeyboardType.Email)
            val list = roles.filter { it.id != ROLE_OWNER }
            if (list.isNotEmpty()) {
                Text(tr("加入后的角色"), style = MaterialTheme.typography.labelMedium, color = c.text2)
                RolePicker(list, role) { role = it }
            }
            Text(tr("邀请 7 天内有效，对方确认后才会加入。"), style = MaterialTheme.typography.bodySmall, color = c.text3)
        }
    }

    if (editOpen) {
        val ov = overview?.org
        var name by remember { mutableStateOf(org.name) }
        var desc by remember { mutableStateOf(org.description) }
        var ann by remember { mutableStateOf(org.announcement) }
        // 团队指令没读到时不让改，避免用空内容覆盖
        var prompt by remember(ov) { mutableStateOf(ov?.settings?.systemPrompt ?: "") }
        var share by remember(ov) { mutableStateOf(ov?.settings?.allowMemberShare ?: true) }
        OrgDialog(tr("团队资料与指令"), tr("保存"), {
            busy = true
            scope.launch {
                runCatching {
                    api.consolePatchOrg(
                        PatchOrgReq(
                            name = name.trim(), description = desc.trim(), announcement = ann.trim(),
                            settings = if (ov == null) null else PatchOrgSettingsReq(systemPrompt = prompt.trim(), allowMemberShare = share),
                        ),
                    )
                }.onSuccess { editOpen = false; toast(tr("已保存")); onRefreshOrgs(); tick++ }.onFailure { ctx.showError(it) }
                busy = false
            }
        }, { editOpen = false }, enabled = name.isNotBlank(), busy = busy) {
            Field(name, { name = it }, tr("团队名称"), Modifier.fillMaxWidth())
            Field(desc, { desc = it }, tr("团队简介（可选）"), Modifier.fillMaxWidth(), singleLine = false)
            Field(ann, { ann = it }, tr("公告（可选）"), Modifier.fillMaxWidth(), singleLine = false)
            if (ov != null) {
                Field(prompt, { prompt = it }, tr("团队指令：对团队里的所有对话生效"), Modifier.fillMaxWidth(), singleLine = false)
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(tr("允许成员共享内容"), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, color = c.text)
                    Switch(share, { share = it }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent))
                }
            }
        }
    }

    if (leaveOpen) OrgDialog(tr("退出团队？"), tr("退出"), {
        busy = true
        scope.launch {
            runCatching { api.leaveOrg(org.id) }
                .onSuccess { r -> leaveOpen = false; onRefreshOrgs(); if (r.fallbackOrgId.isNotBlank()) onSwitchedOrg(r.fallbackOrgId) else onBack() }
                .onFailure { ctx.showError(it) }
            busy = false
        }
    }, { leaveOpen = false }, busy = busy, danger = true) {
        Text(tr("退出「{0}」后会回到个人空间，不能再访问团队里的内容。", org.name), color = c.text2)
        if (isOwner) Text(tr("你是所有者：如果没有其他所有者，请先移交。"), color = c.text2)
    }

    if (dissolveOpen) {
        var typed by remember { mutableStateOf("") }
        OrgDialog(tr("解散团队？"), tr("永久解散"), {
            busy = true
            scope.launch {
                runCatching { api.consoleDeleteOrg(typed.trim()) }
                    .onSuccess { r -> dissolveOpen = false; if (r.fallbackOrgId.isNotBlank()) onSwitchedOrg(r.fallbackOrgId) else onBack() }
                    .onFailure { ctx.showError(it) }
                busy = false
            }
        }, { dissolveOpen = false }, enabled = typed.trim() == org.name, busy = busy, danger = true) {
            Text(tr("会永久删除「{0}」和里面的对话、项目、知识库，所有成员都会失去访问权。", org.name), color = c.text2)
            org.plan?.takeIf { billingOn && !it.locked && it.endsAt != null }?.let { p ->
                Text(tr("团队套餐有效期到 {0}，解散后剩余时间作废，不会自动退款。", dayText(p.endsAt)), color = c.danger)
            }
            Text(tr("输入团队名称以确认："), color = c.text2)
            Field(typed, { typed = it }, org.name, Modifier.fillMaxWidth())
        }
    }
}
