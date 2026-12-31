package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.outlined.BarChart
import androidx.compose.material.icons.outlined.Build
import androidx.compose.material.icons.outlined.Group
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material3.Icon
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextOverflow
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.Mono
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Extension
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Interests
import androidx.compose.material.icons.outlined.Psychology
import androidx.compose.material.icons.outlined.SmartToy
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.net.Assistant
import app.lunaris.net.McpServer
import app.lunaris.net.Memory
import app.lunaris.net.Project
import app.lunaris.net.Skill
import app.lunaris.ui.components.Backdrop
import app.lunaris.ui.components.ConfirmDelete
import app.lunaris.ui.components.PendingDelete
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupBlock
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.readUri
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space

/** 功能页骨架：可选返回键 + 居中标题 + 可选右上角操作。 */
@Composable
fun Page(
    title: String,
    onBack: () -> Unit,
    action: (@Composable () -> Unit)? = null,
    showBack: Boolean = true,
    content: @Composable ColumnScope.() -> Unit,
) {
    val c = LunarisTheme.colors
    BackHandler(enabled = showBack, onBack = onBack)
    Backdrop(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize().statusBarsPadding().navigationBarsPadding().imePadding()) {
            Row(Modifier.fillMaxWidth().height(50.dp).padding(horizontal = Space.s1), verticalAlignment = Alignment.CenterVertically) {
                if (showBack) IconButton44(Icons.AutoMirrored.Outlined.ArrowBack, tr("返回"), onBack, tint = c.text)
                else Spacer(Modifier.size(Space.touch))
                Text(
                    title,
                    Modifier.weight(1f),
                    style = MaterialTheme.typography.bodyLarge.copy(
                        fontSize = 16.sp,
                        fontWeight = androidx.compose.ui.text.font.FontWeight.Medium,
                    ),
                    color = c.text,
                    textAlign = TextAlign.Center,
                )
                if (action != null) action() else Spacer(Modifier.size(Space.touch))
            }
            Column(
                Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = Space.s4),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                content()
                Spacer(Modifier.height(Space.s6))
            }
        }
    }
}

@Composable
internal fun Hint(text: String) {
    Text(text, color = LunarisTheme.colors.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(horizontal = Space.s2, vertical = Space.s2))
}

@Composable
private fun FormDialog(
    title: String,
    onDismiss: () -> Unit,
    onConfirm: (() -> Unit)? = null,
    canConfirm: Boolean = true,
    confirmLabel: String = tr("保存"),
    neutral: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val c = LunarisTheme.colors
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = { Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s3)) { content() } },
        confirmButton = { if (onConfirm != null) TextButton(onConfirm, enabled = canConfirm) { Text(confirmLabel, color = c.accent) } },
        dismissButton = {
            Row {
                neutral?.invoke()
                TextButton(onDismiss) { Text(tr("关闭"), color = c.text) }
            }
        },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

@Composable
internal fun Toasts(vm: LibraryViewModel) {
    val context = LocalContext.current
    LaunchedEffect(vm) { vm.toast.collect { Toast.makeText(context, it, Toast.LENGTH_SHORT).show() } }
}

@Composable
private fun AddAction(label: String, onClick: () -> Unit) {
    IconButton44(Icons.Outlined.Add, label, onClick, tint = LunarisTheme.colors.text)
}

// ---------------- 助手 ----------------

@Composable
fun AssistantsScreen(vm: LibraryViewModel, onBack: () -> Unit, onStartChat: (Assistant) -> Unit) {
    val st by vm.state.collectAsState()
    var editing by remember { mutableStateOf<Assistant?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    var creating by remember { mutableStateOf(false) }
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadAssistants() }
    Page(tr("助手"), onBack, action = { AddAction(tr("新建助手")) { creating = true } }) {
        val list = st.assistants
        if (list != null && list.isEmpty()) Hint(tr("还没有助手。助手是一组预设的指令，可以随时选来开始对话。"))
        if (!list.isNullOrEmpty()) GroupCard {
            list.forEach { a ->
                GroupRow(a.name, icon = Icons.Outlined.SmartToy, subtitle = a.description.ifBlank { a.instructions.ifBlank { tr("无指令") } }, value = if (a.visibility == "org") tr("组织共享") else null, onClick = { editing = a })
            }
        }
    }
    if (creating) AssistantDialog(null, { creating = false }, onSave = { n, d, i, s -> creating = false; vm.saveAssistant(null, n, d, i, s) })
    editing?.let { a ->
        AssistantDialog(a, { editing = null }, onSave = { n, d, i, s -> editing = null; vm.saveAssistant(a.id, n, d, i, s) },
            onDelete = if (a.mine) ({ pending = PendingDelete(tr("删除助手「{0}」？已有对话不受影响。", a.name)) { editing = null; vm.deleteAssistant(a.id) } }) else null, onStart = { editing = null; onStartChat(a) })
    }
}

@Composable
private fun AssistantDialog(
    a: Assistant?, onDismiss: () -> Unit, onSave: (String, String, String, Boolean) -> Unit,
    onDelete: (() -> Unit)? = null, onStart: (() -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val editable = a == null || a.mine
    var name by remember { mutableStateOf(a?.name.orEmpty()) }
    var desc by remember { mutableStateOf(a?.description.orEmpty()) }
    var ins by remember { mutableStateOf(a?.instructions.orEmpty()) }
    var shared by remember { mutableStateOf(a?.visibility == "org") }
    FormDialog(
        if (a == null) tr("新建助手") else if (editable) tr("编辑助手") else a.name, onDismiss,
        onConfirm = if (editable) ({ onSave(name, desc, ins, shared) }) else null, canConfirm = name.isNotBlank(),
        neutral = {
            if (onStart != null) TextButton(onStart) { Text(tr("新对话"), color = c.accent) }
            if (onDelete != null) TextButton(onDelete) { Text(tr("删除"), color = c.danger) }
        },
    ) {
        if (editable) {
            Field(name, { name = it }, tr("助手名称"), Modifier.fillMaxWidth())
            Field(desc, { desc = it }, tr("一句话描述（可选）"), Modifier.fillMaxWidth())
            Field(ins, { ins = it }, tr("指令：这个助手应该怎样工作"), Modifier.fillMaxWidth(), singleLine = false)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(tr("与组织共享"), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, color = c.text)
                Switch(shared, { shared = it }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent))
            }
        } else {
            Text(a?.description?.ifBlank { null } ?: a?.instructions.orEmpty().ifBlank { tr("无指令") }, color = c.text2, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

// ---------------- 连接器（MCP） ----------------

@Composable
fun ConnectorsScreen(vm: LibraryViewModel, onMarket: () -> Unit = {}, onBack: () -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    var detail by remember { mutableStateOf<McpServer?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    var creating by remember { mutableStateOf(false) }
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadServers() }
    val plan = app.lunaris.ui.LocalPlan.current
    val ctx = androidx.compose.ui.platform.LocalContext.current
    Page(tr("连接器"), onBack, action = { AddAction(tr("添加连接器")) { if (plan.has("mcp")) creating = true else Toast.makeText(ctx, app.lunaris.ui.NO_PLAN, Toast.LENGTH_SHORT).show() } }) {
        app.lunaris.ui.components.Pill(tr("浏览市场"), onMarket, icon = Icons.Outlined.Interests)
        Hint(tr("连接器让模型使用外部工具（MCP 服务器），目前支持远程服务器。每次调用工具前会请你确认。"))
        val list = st.servers
        if (list != null && list.isEmpty()) Hint(tr("还没有连接器。"))
        if (!list.isNullOrEmpty()) GroupCard {
            list.forEach { s ->
                val sub = s.lastError?.takeIf { it.isNotBlank() }?.let { tr("连接失败：{0}", it) } ?: tr("{0} 个工具 · {1}", s.tools?.size ?: 0, hostOf(s.url))
                GroupRow(
                    s.name, icon = Icons.Outlined.Extension, subtitle = sub, onClick = { detail = s },
                    trailing = if (s.mine) ({ Switch(s.enabled, { vm.setServerEnabled(s.id, it) }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) }) else null,
                )
            }
        }
    }
    if (creating) {
        var name by remember { mutableStateOf("") }
        var url by remember { mutableStateOf("") }
        var headers by remember { mutableStateOf("") }
        FormDialog(tr("添加连接器"), { creating = false }, onConfirm = { creating = false; vm.addServer(name, url, headers) }, canConfirm = name.isNotBlank() && url.isNotBlank(), confirmLabel = tr("添加并连接")) {
            Field(name, { name = it }, tr("名称（字母、数字、下划线）"), Modifier.fillMaxWidth())
            Field(url, { url = it }, tr("服务器地址 https://…/mcp"), Modifier.fillMaxWidth())
            Field(headers, { headers = it }, tr("请求头（可选，每行 Key: Value）"), Modifier.fillMaxWidth(), singleLine = false)
        }
    }
    detail?.let { s ->
        FormDialog(
            s.name, { detail = null },
            neutral = {
                if (s.mine) {
                    TextButton({ detail = null; vm.refreshServer(s.id) }) { Text(tr("刷新工具"), color = c.accent) }
                    TextButton({ pending = PendingDelete(tr("删除连接器「{0}」？保存的地址和请求头会一起删除。", s.name)) { detail = null; vm.deleteServer(s.id) } }) { Text(tr("删除"), color = c.danger) }
                }
            },
        ) {
            Text(s.url, color = c.text2, style = MaterialTheme.typography.bodyMedium)
            val tools = s.tools.orEmpty()
            if (tools.isEmpty()) Text(tr("暂无工具"), color = c.text3, style = MaterialTheme.typography.bodyMedium)
            tools.forEach { t ->
                Column {
                    Text(t.name, color = c.text, style = MaterialTheme.typography.labelMedium)
                    if (t.description.isNotBlank()) Text(t.description, color = c.text3, style = MaterialTheme.typography.bodySmall, maxLines = 2)
                }
            }
        }
    }
}

private fun hostOf(url: String): String = runCatching { java.net.URI(url).host }.getOrNull() ?: url

// ---------------- 技能 ----------------

@Composable
fun SkillsScreen(vm: LibraryViewModel, onMarket: () -> Unit = {}, onBack: () -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    val context = LocalContext.current
    var detail by remember { mutableStateOf<Skill?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadSkills() }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) {
            val f = readUri(context, uri)
            if (f == null) Toast.makeText(context, tr("无法读取文件，或文件超过 20MB"), Toast.LENGTH_SHORT).show() else skillArchive(f.first, f.third).let { (n, b) -> vm.uploadSkill(n, b) }
        }
    }
    val plan = app.lunaris.ui.LocalPlan.current
    Page(tr("技能"), onBack, action = { AddAction(tr("上传技能")) { if (plan.has("skills")) picker.launch("*/*") else Toast.makeText(context, app.lunaris.ui.NO_PLAN, Toast.LENGTH_SHORT).show() } }) {
        app.lunaris.ui.components.Pill(tr("浏览市场"), onMarket, icon = Icons.Outlined.Interests)
        Hint(tr("技能是打包成 zip 的文件夹（含 SKILL.md）；也可以直接选一个 SKILL.md。启用后，模型只在任务匹配时才读取完整说明；技能里的脚本只在云端沙箱运行。"))
        val list = st.skills
        if (list != null && list.isEmpty()) Hint(tr("还没有技能。点右上角上传 zip。"))
        if (!list.isNullOrEmpty()) GroupCard {
            list.forEach { k ->
                GroupRow(
                    k.name, icon = Icons.Outlined.Description, subtitle = k.description, onClick = { detail = k },
                    trailing = { Switch(k.enabled, { vm.setSkillEnabled(k.id, it) }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
                )
            }
        }
    }
    detail?.let { k ->
        val scope = mapOf("user" to tr("个人"), "org" to tr("组织"), "platform" to tr("平台内置"))[k.scope] ?: k.scope
        FormDialog(
            k.name, { detail = null },
            neutral = { if (k.mine && k.scope != "platform") TextButton({ pending = PendingDelete(tr("删除技能「{0}」？", k.name)) { detail = null; vm.deleteSkill(k.id) } }) { Text(tr("删除"), color = c.danger) } },
        ) {
            Text("$scope · v${k.version}", color = c.text3, style = MaterialTheme.typography.labelMedium)
            Text(k.description, color = c.text2, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

// ---------------- 记忆 ----------------

@Composable
fun MemoriesScreen(vm: LibraryViewModel, onBack: () -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    var text by remember { mutableStateOf("") }
    var editing by remember { mutableStateOf<Memory?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    var confirmClear by remember { mutableStateOf(false) }
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadMemories() }
    Page(tr("记忆"), onBack) {
        GroupCard {
            GroupRow(
                tr("启用记忆"), icon = Icons.Outlined.Psychology, subtitle = tr("模型可以保存并参考关于你的信息；临时对话不使用"),
                trailing = { Switch(st.memoryOn, { vm.setMemoryOn(it) }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
            )
            GroupBlock {
                Field(text, { text = it }, tr("手动添加一条记忆"), Modifier.fillMaxWidth())
                Spacer(Modifier.height(Space.s3))
                PrimaryButton(tr("添加"), { vm.addMemory(text); text = "" }, Modifier.fillMaxWidth(), enabled = text.isNotBlank())
            }
        }
        val list = st.memories
        if (list != null && list.isEmpty()) Hint(tr("还没有记忆。"))
        if (!list.isNullOrEmpty()) {
            GroupCard {
                list.forEach { m -> GroupRow(m.content, subtitle = m.projectName?.takeIf { it.isNotBlank() }?.let { tr("项目：{0}", it) }, onClick = { editing = m }) }
            }
            SecondaryButton(tr("清空全部"), { confirmClear = true }, Modifier.fillMaxWidth(), danger = true)
        }
    }
    editing?.let { m ->
        var v by remember(m.id) { mutableStateOf(m.content) }
        FormDialog(
            tr("编辑记忆"), { editing = null }, onConfirm = { editing = null; vm.editMemory(m.id, v) }, canConfirm = v.isNotBlank(),
            neutral = { TextButton({ pending = PendingDelete(tr("删除这条记忆？")) { editing = null; vm.deleteMemory(m.id) } }) { Text(tr("删除"), color = c.danger) } },
        ) { Field(v, { v = it }, "", Modifier.fillMaxWidth(), singleLine = false) }
    }
    if (confirmClear) {
        AlertDialog(
            onDismissRequest = { confirmClear = false },
            title = { Text(tr("清空全部记忆？")) },
            text = { Text(tr("清空后无法恢复。")) },
            confirmButton = { TextButton({ confirmClear = false; vm.clearMemories() }) { Text(tr("清空"), color = c.danger) } },
            dismissButton = { TextButton({ confirmClear = false }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

// ---------------- Artifacts 总览 ----------------

private data class CreateIdea(
    val name: String,
    val prompt: String,
    val placeholder: String,
    val icon: ImageVector,
)

private val createIdeas = listOf(
    CreateIdea(tr("网页"), tr("做一个单页网页：\n"), tr("描述你想做的单页网页主题、内容与风格…"), Icons.Outlined.Language),
    CreateIdea(tr("图表"), tr("用 SVG 画一张图：\n"), tr("描述要绘制的流程图、架构图或数据图…"), Icons.Outlined.BarChart),
    CreateIdea(tr("文档"), tr("帮我写一份文档：\n"), tr("描述文档主题、受众或核心要点…"), Icons.Outlined.Description),
    CreateIdea(tr("小工具"), tr("做一个可交互的小工具：\n"), tr("描述小工具的功能与交互方式…"), Icons.Outlined.Build),
)

/** Artifacts 总览（参照 Claude）：创建新内容、全部 / 我的 / 与您共享，缩略卡片两列排布。 */
@Composable
fun ArtifactsScreen(vm: LibraryViewModel, onBack: () -> Unit, onCreate: (app.lunaris.ui.chat.ComposerPreset) -> Unit, onGallery: () -> Unit = {}, onOpen: (ArtifactEntry) -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    var tab by remember { mutableStateOf(0) }
    var sharedOpen by remember { mutableStateOf<app.lunaris.net.SharedArtifact?>(null) }
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadArtifacts(); vm.loadShared() }
    Page("Artifacts", onBack) {
        GroupCard { GroupRow(tr("图片"), icon = Icons.Outlined.Interests, subtitle = tr("生成过的图片，可查看、删除、用同一提示词再生成"), onClick = onGallery) }
        SectionLabel(tr("创建新内容"))
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            createIdeas.forEach { idea ->
                Column(
                    Modifier.width(104.dp).clip(RoundedCornerShape(18.dp)).background(c.surface).clickable {
                        onCreate(
                            app.lunaris.ui.chat.ComposerPreset(
                                kind = "artifact",
                                badge = tr("产物 · {0}", idea.name),
                                promptPrefix = idea.prompt,
                                placeholder = idea.placeholder,
                            )
                        )
                    }.padding(Space.s3),
                    verticalArrangement = Arrangement.spacedBy(Space.s3),
                ) {
                    Icon(idea.icon, null, Modifier.size(24.dp), tint = c.accent)
                    Text(idea.name, style = MaterialTheme.typography.titleSmall, color = c.text)
                }
            }
        }
        UnderlineTabs(listOf(tr("全部"), tr("我的"), tr("与您共享"), tr("站点")), tab) { tab = it }
        LaunchedEffect(tab) { if (tab == 3) vm.loadSites() }
        var manageSite by remember { mutableStateOf<app.lunaris.net.HostedSite?>(null) }
        val ctx = LocalContext.current
        val list = st.artifacts
        when {
            tab == 3 -> {
                val sites = st.sites
                if (sites == null) Hint(tr("正在加载托管站点…"))
                else if (sites.isEmpty()) EmptyPane(Icons.Outlined.Language, tr("还没有托管站点"), tr("在对话产物中发布网页或应用后，会显示在这里并支持浏览器直接打开。")) {}
                else GroupCard {
                    sites.forEach { s ->
                        val visLabel = when (s.visibility) {
                            "public" -> tr("公开")
                            "users" -> tr("指定对象")
                            "org" -> tr("组织内")
                            "private" -> tr("仅自己")
                            else -> tr("持链接")
                        }
                        val sub = listOfNotNull(
                            s.url.takeIf { it.isNotBlank() },
                            "${if (s.published) tr("已上线") else tr("已下线")} · $visLabel · v${s.version}",
                        ).joinToString("\n")
                        GroupRow(
                            s.title,
                            icon = Icons.Outlined.Language,
                            subtitle = sub,
                            onClick = { manageSite = s },
                        )
                    }
                }
            }
            tab == 2 -> {
                val sh = st.shared
                if (sh == null) Hint(tr("正在加载…"))
                else if (sh.isEmpty()) EmptyPane(Icons.Outlined.Group, tr("还没有人与您共享"), tr("同一组织的同事分享给你的内容会出现在这里。")) {}
                else GroupCard {
                    sh.forEach { a ->
                        GroupRow(a.title, icon = Icons.Outlined.Interests, subtitle = tr("来自 {0} · {1}", a.sharedBy?.displayName?.takeIf { it.isNotBlank() } ?: a.sharedBy?.email.orEmpty(), a.sharedAt.take(10)), onClick = { sharedOpen = a })
                    }
                }
            }
            list == null -> Hint(tr("正在汇总最近对话里的 Artifacts…"))
            list.isEmpty() -> EmptyPane(Icons.Outlined.Interests, tr("还没有 Artifacts"), tr("让模型生成网页、SVG 或较长的文档时，成品会出现在这里。")) {}
            else -> list.sortedByDescending { it.updatedAt }.chunked(2).forEach { row ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    row.forEach { e -> ArtifactCard(e, Modifier.weight(1f)) { onOpen(e) } }
                    if (row.size == 1) Box(Modifier.weight(1f))
                }
            }
        }
        manageSite?.let { s ->
            var vis by remember(s.id) { mutableStateOf(s.visibility) }
            var emailsText by remember(s.id) { mutableStateOf(s.shares.joinToString("\n") { it.targetValue }) }
            FormDialog(
                title = s.title,
                onDismiss = { manageSite = null },
                onConfirm = if (s.isOwner) {
                    {
                        vm.updateSiteSharing(s, vis, emailsText.lines())
                        manageSite = null
                    }
                } else null,
                confirmLabel = tr("保存分享"),
                neutral = if (s.isOwner) {
                    {
                        TextButton({
                            vm.deleteSite(s.id)
                            manageSite = null
                        }) { Text(tr("删除"), color = c.danger) }
                    }
                } else null,
            ) {
                Text(s.url, style = MaterialTheme.typography.bodySmall, color = c.accent, fontFamily = Mono)
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    PrimaryButton(
                        tr("浏览器打开"),
                        {
                            runCatching {
                                ctx.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(s.url)))
                            }
                        },
                        Modifier.weight(1f),
                    )
                    if (s.isOwner) {
                        SecondaryButton(
                            if (s.published) tr("下线") else tr("上线"),
                            {
                                vm.toggleSitePublished(s)
                                manageSite = null
                            },
                            Modifier.weight(1f),
                        )
                    }
                }
                if (s.isOwner) {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                        listOf("link" to tr("持链接"), "public" to tr("公开"), "users" to tr("指定对象"), "org" to tr("组织内"), "private" to tr("私密")).forEach { (k, label) ->
                            val selected = vis == k
                            TextButton({ vis = k }) { Text(label, color = if (selected) c.accent else c.text2) }
                        }
                    }
                    if (vis == "users") {
                        Field(emailsText, { emailsText = it }, tr("分享对象邮箱（每行一个）"), singleLine = false)
                    }
                }
            }
        }
    }
    sharedOpen?.let { a ->
        app.lunaris.ui.chat.ArtifactSheet(listOf(app.lunaris.data.Artifact(a.identifier, a.type, a.title, a.content, false))) { sharedOpen = null }
    }
}

@Composable
fun PluginsScreen(vm: LibraryViewModel, onBack: () -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    Toasts(vm)
    LaunchedEffect(Unit) { vm.loadPlugins() }
    Page(tr("插件"), onBack) {
        Hint(tr("插件是管理员配置好的一组连接器和技能，安装后会自动创建连接器并启用技能。"))
        val list = st.plugins
        if (list == null) Hint(tr("正在加载…"))
        else if (list.isEmpty()) EmptyPane(Icons.Outlined.Extension, tr("还没有可用插件"), tr("管理员添加后会出现在这里。")) {}
        else GroupCard {
            list.forEach { p ->
                GroupRow(
                    p.name, icon = Icons.Outlined.Extension, subtitle = p.description.ifBlank { null },
                    trailing = { Switch(p.installed, { vm.setPlugin(p.id, it) }, enabled = !st.busy, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
                )
            }
        }
    }
}

@Composable
private fun ArtifactCard(e: ArtifactEntry, modifier: Modifier, onClick: () -> Unit) {
    val c = LunarisTheme.colors
    val a = e.artifact
    Column(modifier.clip(RoundedCornerShape(18.dp)).background(c.surface).clickable(onClick = onClick)) {
        Box(Modifier.fillMaxWidth().height(104.dp).background(c.subtle).padding(Space.s3)) {
            Text(
                a.content.lines().filter { it.isNotBlank() }.take(7).joinToString("\n"),
                fontFamily = Mono, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 7, overflow = TextOverflow.Clip,
            )
            Text(
                a.type.uppercase(),
                Modifier.align(Alignment.BottomEnd).clip(CircleShape).background(c.surface).padding(horizontal = 8.dp, vertical = 2.dp),
                style = MaterialTheme.typography.labelSmall, color = c.text2,
            )
        }
        Column(Modifier.padding(Space.s3), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(a.title, style = MaterialTheme.typography.titleSmall, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(
                listOfNotNull(e.updatedAt.take(10).takeIf { it.isNotBlank() }, e.chatTitle.takeIf { it.isNotBlank() }).joinToString(" · "),
                style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/** Claude 风格的文字页签：选中项加粗并带下划线。 */
@Composable
fun UnderlineTabs(labels: List<String>, selected: Int, onSelect: (Int) -> Unit) {
    val c = LunarisTheme.colors
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s6)) {
        labels.forEachIndexed { i, label ->
            val on = i == selected
            Column(Modifier.clickable { onSelect(i) }.padding(vertical = Space.s2), horizontalAlignment = Alignment.CenterHorizontally) {
                Text(label, style = MaterialTheme.typography.titleMedium, color = if (on) c.text else c.text3)
                Box(Modifier.padding(top = 6.dp).height(2.dp).width(24.dp).background(if (on) c.accent else Color.Transparent))
            }
        }
    }
}

/** 空状态：图标 + 标题 + 说明 + 操作按钮。 */
@Composable
fun EmptyPane(icon: ImageVector, title: String, text: String, actions: @Composable ColumnScope.() -> Unit) {
    val c = LunarisTheme.colors
    Column(Modifier.fillMaxWidth().padding(vertical = Space.s8), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(Space.s3)) {
        Icon(icon, null, Modifier.size(40.dp), tint = c.text3)
        Text(title, style = MaterialTheme.typography.titleLarge, color = c.text)
        Text(text, style = MaterialTheme.typography.bodyMedium, color = c.text2, textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = Space.s6))
        actions()
    }
}


/** 技能要求 zip（内含 SKILL.md）；选到单个 SKILL.md / 文本文件时在本机打成 zip 再上传。 */
internal fun skillArchive(name: String, bytes: ByteArray): Pair<String, ByteArray> {
    val isZip = bytes.size > 3 && bytes[0] == 'P'.code.toByte() && bytes[1] == 'K'.code.toByte()
    if (isZip) return name to bytes
    val out = java.io.ByteArrayOutputStream()
    java.util.zip.ZipOutputStream(out).use { z ->
        z.putNextEntry(java.util.zip.ZipEntry("SKILL.md"))
        z.write(bytes)
        z.closeEntry()
    }
    return (name.substringBeforeLast('.').ifBlank { "skill" } + ".zip") to out.toByteArray()
}
