package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import androidx.activity.compose.BackHandler
import androidx.compose.material.icons.outlined.FolderZip
import androidx.compose.material.icons.outlined.Code
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.AttachFile
import androidx.compose.material.icons.outlined.CameraAlt
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Extension
import androidx.compose.material.icons.outlined.FastForward
import androidx.compose.material.icons.outlined.PanTool
import androidx.compose.material.icons.outlined.TravelExplore
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.Psychology
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material3.Icon
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Computer
import androidx.compose.material.icons.outlined.Face
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.SmartToy
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.foundation.border
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.net.Connector
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.LunarisIcons
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.serialization.json.JsonArray

private enum class AddPage { Main, Connectors, Skills, Permissions, Projects, Assistants, ImageModel, Code, Device, Persona }

/**
 * “添加到会话”面板（参照 Claude 安卓版）：相机 / 照片 / 文件三个大块，
 * 下面是联网搜索、云端沙箱、连接器、技能、记忆。连接器与技能点进去是二级列表。
 */
@Composable
fun AddSheet(
    state: ChatUiState,
    searchAvailable: Boolean,
    sandboxAvailable: Boolean,
    researchAvailable: Boolean,
    allowAutoApproval: Boolean,
    onCamera: () -> Unit,
    onPhotos: () -> Unit,
    onFiles: () -> Unit,
    onSearch: () -> Unit,
    onSandbox: () -> Unit,
    onConnector: (String) -> Unit,
    onMemory: () -> Unit,
    onResearch: () -> Unit,
    onApproval: (String) -> Unit,
    onLoadSkills: () -> Unit,
    onSkill: (String, Boolean) -> Unit,
    onTemporary: () -> Unit,
    onProject: (String?) -> Unit,
    onAssistant: (String?) -> Unit,
    onImageModel: (String) -> Unit = {},
    onImageMode: () -> Unit = {},
    onRepo: (String, String) -> Unit = { _, _ -> },
    onPickArchive: () -> Unit = {},
    onLoadDevices: () -> Unit = {},
    onPersona: (String, String?, String) -> Unit = { _, _, _ -> },
    onLoadPersona: () -> Unit = {},
    onDevice: (String?) -> Unit = {},
    onClearArchive: () -> Unit = {},
    onCodePermission: (String) -> Unit = {},
    onDismiss: () -> Unit,
) {
    val c = LunarisTheme.colors
    val plan = app.lunaris.ui.LocalPlan.current
    fun off(feature: String) = !plan.has(feature)
    val noPlan = app.lunaris.ui.NO_PLAN
    var page by remember { mutableStateOf(AddPage.Main) }
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    LaunchedEffect(page) { if (page == AddPage.Skills) onLoadSkills() }
    BackHandler(enabled = page != AddPage.Main) { page = AddPage.Main }

    LunarisSheet(onDismiss, containerColor = c.bg) {
        Column(Modifier.padding(horizontal = Space.s4)) {
            // 顶部栏固定，标题与返回键柔和过渡，不生硬跳变
            Box(Modifier.fillMaxWidth().height(46.dp)) {
                androidx.compose.animation.AnimatedContent(
                    targetState = page == AddPage.Main,
                    transitionSpec = {
                        val d = if (reduce) 0 else 130
                        androidx.compose.animation.ContentTransform(
                            androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(d)),
                            androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween((d * 0.75f).toInt())),
                        )
                    },
                    modifier = Modifier.align(Alignment.CenterStart),
                    label = "addSheetLead",
                ) { isMain ->
                    if (isMain) IconButton44(Icons.Outlined.Close, tr("关闭"), onDismiss, tint = c.text)
                    else IconButton44(Icons.AutoMirrored.Outlined.ArrowBack, tr("返回"), { page = AddPage.Main }, tint = c.text)
                }
                androidx.compose.animation.AnimatedContent(
                    targetState = when (page) { AddPage.Main -> tr("添加到会话"); AddPage.Connectors -> tr("连接器"); AddPage.Skills -> tr("技能"); AddPage.Permissions -> tr("权限"); AddPage.Projects -> tr("项目"); AddPage.Assistants -> tr("助手"); AddPage.ImageModel -> tr("图片生成"); AddPage.Code -> tr("添加代码"); AddPage.Device -> tr("我的电脑"); AddPage.Persona -> tr("人格") },
                    transitionSpec = {
                        val d = if (reduce) 0 else 140
                        androidx.compose.animation.ContentTransform(
                            androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(d)),
                            androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween((d * 0.7f).toInt())),
                        )
                    },
                    modifier = Modifier.align(Alignment.Center),
                    label = "addSheetTitle",
                ) { title ->
                    Text(title, style = MaterialTheme.typography.titleMedium, color = c.text, textAlign = TextAlign.Center)
                }
            }
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s3)) {
            // 子页面切换：与 ModelSheet 统一的短程方向滑入 + 淡入 + 平滑高度插值，消除 100% 宽度斜甩感
            androidx.compose.animation.AnimatedContent(
                targetState = page,
                transitionSpec = {
                    if (reduce) {
                        androidx.compose.animation.ContentTransform(
                            androidx.compose.animation.fadeIn(androidx.compose.animation.core.tween(90)),
                            androidx.compose.animation.fadeOut(androidx.compose.animation.core.tween(70)),
                        )
                    } else {
                        val ease = app.lunaris.ui.theme.Motion.easeOut
                        val slideSpec = androidx.compose.animation.core.tween<androidx.compose.ui.unit.IntOffset>(200, easing = ease)
                        val fadeInSpec = androidx.compose.animation.core.tween<Float>(180, easing = ease)
                        val fadeOutSpec = androidx.compose.animation.core.tween<Float>(110, easing = ease)
                        val fwd = targetState != AddPage.Main
                        androidx.compose.animation.ContentTransform(
                            androidx.compose.animation.slideInHorizontally(slideSpec) { if (fwd) (it * 0.2f).toInt() else -(it * 0.14f).toInt() } + androidx.compose.animation.fadeIn(fadeInSpec),
                            androidx.compose.animation.slideOutHorizontally(slideSpec) { if (fwd) -(it * 0.14f).toInt() else (it * 0.2f).toInt() } + androidx.compose.animation.fadeOut(fadeOutSpec),
                            targetContentZIndex = if (fwd) 1f else -1f,
                            sizeTransform = androidx.compose.animation.SizeTransform(clip = true) { _, _ -> androidx.compose.animation.core.tween(220, easing = ease) },
                        )
                    }
                },
                label = "addPage",
            ) { pg ->
                Column(verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                when (pg) {
                    AddPage.Main -> {
                        Row(horizontalArrangement = Arrangement.spacedBy(Space.s3)) {
                            Tile(Icons.Outlined.CameraAlt, tr("相机"), onCamera)
                            Tile(Icons.Outlined.Image, tr("照片"), onPhotos)
                            Tile(Icons.Outlined.AttachFile, tr("文件"), onFiles)
                        }
                        Group {
                            val codeMode = state.mode == "code"
                            val permLabel = if (codeMode) codePermissions.firstOrNull { it.first == state.codePermission }?.second ?: tr("手动询问")
                            else when (state.toolApproval) { "turbo" -> "Turbo"; "auto" -> tr("自动"); else -> tr("手动询问") }
                            SheetRow(Icons.Outlined.FastForward, tr("权限"), permLabel, onClick = if (codeMode && !state.empty) null else ({ page = AddPage.Permissions })) { if (!(codeMode && !state.empty)) Chevron() }
                        }
                        if (state.mode == "code" && state.empty && state.projectId == null) Group {
                            SheetRow(
                                Icons.Outlined.Code, tr("添加代码"),
                                state.codeArchive?.let { tr("压缩包：{0}", it.name) } ?: state.codeRepo.trim().takeIf { it.isNotEmpty() }?.let { "Git：$it" } ?: tr("从 Git 仓库或压缩包开始"),
                                onClick = { page = AddPage.Code },
                            ) { Chevron() }
                        }
                        Group {
                            SheetRow(Icons.Outlined.Folder, tr("项目"), state.projects.firstOrNull { it.id == state.projectId }?.name, onClick = { page = AddPage.Projects }) { Chevron() }
                            SheetRow(Icons.Outlined.SmartToy, tr("助手"), state.assistants.firstOrNull { it.id == state.assistantId }?.name, onClick = { page = AddPage.Assistants }) { Chevron() }
                            if (state.empty) SheetRow(LunarisIcons.Ghost, tr("临时对话"), tr("不保存历史，也不读写记忆"), onClick = onTemporary) { Toggle(state.temporary, onTemporary) }
                        }
                        Group {
                            if (searchAvailable) SheetRow(
                                Icons.Outlined.Language, tr("联网搜索"),
                                if (off("webSearch")) noPlan else when (state.searchEffective) { "on" -> tr("始终联网搜索"); "off" -> tr("不联网"); else -> tr("自动：需要最新信息时才搜索") },
                                onClick = if (off("webSearch")) null else onSearch,
                            ) {
                                if (!off("webSearch")) Text(
                                    when (state.searchEffective) { "on" -> tr("开启"); "off" -> tr("关闭"); else -> tr("自动") },
                                    style = MaterialTheme.typography.labelMedium, color = if (state.searchEffective == "off") c.text3 else c.accent,
                                )
                            }
                            if (researchAvailable) SheetRow(Icons.Outlined.TravelExplore, tr("研究"), if (off("research")) noPlan else tr("多轮搜索并阅读来源，输出带引用的报告"), onClick = if (off("research")) null else onResearch) { if (!off("research")) Toggle(state.research, onResearch) }
                            if (sandboxAvailable && state.mode != "code") SheetRow(Icons.Outlined.Terminal, tr("云端沙箱"), if (off("sandbox")) noPlan else tr("本对话"), onClick = if (off("sandbox")) null else onSandbox) { if (!off("sandbox")) Toggle(state.sandbox, onSandbox) }
                            val on = state.mcpIds.count { id -> state.connectors.any { it.id == id } }
                            SheetRow(Icons.Outlined.Extension, tr("连接器"), if (off("mcp")) noPlan else if (on > 0) tr("已启用 {0} 个", on) else null, onClick = if (off("mcp")) null else ({ page = AddPage.Connectors })) { if (!off("mcp")) Chevron() }
                            SheetRow(Icons.Outlined.Description, tr("技能"), if (off("skills")) noPlan else null, onClick = if (off("skills")) null else ({ page = AddPage.Skills })) { if (!off("skills")) Chevron() }
                            SheetRow(Icons.Outlined.Psychology, tr("记忆"), if (off("memory")) noPlan else null, onClick = if (off("memory")) null else onMemory) { if (!off("memory")) Toggle(state.memoryOn, onMemory) }
                        }
                        if (state.mode != "code") Group {
                            SheetRow(
                                Icons.Outlined.Face, tr("人格"),
                                when (state.personaMode) {
                                    "off" -> tr("本会话不使用人格")
                                    "preset" -> state.personaName.ifBlank { tr("已选择") } + tr("（本会话）")
                                    else -> if (state.accountPersonaName.isNotBlank()) tr("跟随账号：{0}", state.accountPersonaName) else tr("跟随账号（还没有设置人格）")
                                },
                                onClick = { onLoadPersona(); page = AddPage.Persona },
                            ) { Chevron() }
                        }
                        if (plan.features["remoteControl"] == true && state.mode != "code") Group {
                            SheetRow(
                                Icons.Outlined.Computer, tr("我的电脑"),
                                state.devices.firstOrNull { it.id == state.deviceId }?.name ?: if (state.deviceId != null) tr("已选择") else tr("让模型读取你电脑上的文件（只读）"),
                                onClick = { onLoadDevices(); page = AddPage.Device },
                            ) { Chevron() }
                        }
                        if (state.imageModels.isNotEmpty() || off("imageGen")) Group {
                            SheetRow(
                                Icons.Outlined.Image, tr("生成图片"),
                                if (off("imageGen")) noPlan else tr("直接按提示词出图，模型、比例等在输入栏上方选"),
                                onClick = if (off("imageGen")) null else onImageMode,
                            ) { if (!off("imageGen")) Toggle(state.img.on, onImageMode) }
                            if (!off("imageGen")) {
                                val cur = state.imageModels.firstOrNull { it.id == state.defaults["image"]?.model }
                                SheetRow(Icons.Outlined.Image, tr("对话中画图的模型"), tr("让模型自己画图时使用：") + (cur?.label ?: tr("未选择")), onClick = { page = AddPage.ImageModel }) { Chevron() }
                            }
                        }
                    }
                    AddPage.Code -> {
                        var repo by remember { mutableStateOf(state.codeRepo) }
                        var branch by remember { mutableStateOf(state.codeBranch) }
                        Group {
                            Column(Modifier.fillMaxWidth().background(c.surface).padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                    Box(Modifier.size(40.dp).clip(CircleShape).background(c.subtle), contentAlignment = Alignment.Center) { Icon(Icons.Outlined.Code, null, Modifier.size(21.dp), tint = c.text) }
                                    Column(Modifier.weight(1f)) {
                                        Text(tr("Git 仓库"), style = MaterialTheme.typography.bodyLarge.copy(fontSize = 18.sp, lineHeight = 24.sp), color = c.text)
                                        Text(tr("开始时会克隆到云端沙箱"), style = MaterialTheme.typography.bodyMedium.copy(fontSize = 15.sp, lineHeight = 20.sp), color = c.text3)
                                    }
                                }
                                app.lunaris.ui.components.Field(repo, { repo = it }, tr("https://github.com/用户/仓库.git"), Modifier.fillMaxWidth())
                                app.lunaris.ui.components.Field(branch, { branch = it }, tr("分支（可选，默认主分支）"), Modifier.fillMaxWidth())
                                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                                    if (state.codeRepo.isNotBlank()) androidx.compose.material3.TextButton({ onRepo("", ""); page = AddPage.Main }) { Text(tr("移除"), color = c.text2) }
                                    androidx.compose.material3.TextButton(
                                        { onRepo(repo.trim(), branch.trim()); page = AddPage.Main },
                                        enabled = repo.trim().startsWith("https://"),
                                    ) { Text(tr("使用这个仓库"), color = c.accent) }
                                }
                            }
                            SheetRow(
                                Icons.Outlined.FolderZip, tr("上传压缩包"),
                                state.codeArchive?.let { tr("已选：{0}", it.name) } ?: tr("zip 或 tar.gz，最大 20MB，解压到沙箱"),
                                onClick = if (state.uploading) null else onPickArchive,
                            ) { if (state.codeArchive != null) androidx.compose.material3.TextButton(onClearArchive) { Text(tr("移除"), color = c.text2) } else Chevron() }
                        }
                    }
                    AddPage.Permissions -> if (state.mode == "code") Group {
                        codePermissions.forEach { (k, label) ->
                            SheetRow(Icons.Outlined.FastForward, label, codePermissionHints[k], onClick = { onCodePermission(k) }) { if (state.codePermission == k) Check() }
                        }
                    } else Group {
                        SheetRow(Icons.Outlined.PanTool, tr("手动询问"), tr("调用工具前先问你，AI 可自主申报所需权限"), onClick = { onApproval("ask") }) { if (state.toolApproval != "auto" && state.toolApproval != "turbo") Check() }
                        SheetRow(
                            Icons.Outlined.FastForward, tr("自动"), if (allowAutoApproval) tr("授权范围内直接放行，超出可由 AI 申报") else tr("管理员已禁用自动放行"),
                            onClick = if (allowAutoApproval) ({ onApproval("auto") }) else null,
                        ) { if (state.toolApproval == "auto") Check() }
                        SheetRow(
                            Icons.Outlined.FastForward, "Turbo", if (allowAutoApproval) tr("放行任意非高危操作，高危操作仍须确认") else tr("管理员已禁用自动放行"),
                            onClick = if (allowAutoApproval) ({ onApproval("turbo") }) else null,
                        ) { if (state.toolApproval == "turbo") Check() }
                    }
                    AddPage.Projects -> Group {
                        SheetRow(Icons.Outlined.Folder, tr("不使用项目"), null, onClick = { onProject(null) }) { if (state.projectId == null) Check() }
                        state.projects.forEach { p -> SheetRow(Icons.Outlined.Folder, p.name, null, onClick = { onProject(p.id) }) { if (state.projectId == p.id) Check() } }
                    }
                    AddPage.Persona -> {
                        val api: app.lunaris.net.LunarisApi = org.koin.compose.koinInject()
                        var query by remember { mutableStateOf("") }
                        var list by remember { mutableStateOf<List<app.lunaris.net.PersonaItem>>(emptyList()) }
                        androidx.compose.runtime.LaunchedEffect(query) {
                            if (query.isNotEmpty()) kotlinx.coroutines.delay(400)
                            runCatching { api.personas(query.trim(), null, 1) }.onSuccess { list = it.data }
                        }
                        Group {
                            SheetRow(Icons.Outlined.Face, tr("跟随账号"), state.accountPersonaName.ifBlank { tr("还没有设置人格") }, onClick = { onPersona("inherit", null, ""); page = AddPage.Main }) { if (state.personaMode == "inherit") Check() }
                            SheetRow(Icons.Outlined.Face, tr("本会话不使用人格"), tr("其它个性化设置仍然生效"), onClick = { onPersona("off", null, ""); page = AddPage.Main }) { if (state.personaMode == "off") Check() }
                        }
                        app.lunaris.ui.components.Field(query, { query = it }, tr("搜索人格，选中后只对本会话生效"), Modifier.fillMaxWidth())
                        Group {
                            list.forEach { p ->
                                SheetRow(Icons.Outlined.Face, p.name, p.description, onClick = { onPersona("preset", p.id, p.name); page = AddPage.Main }) { if (state.personaMode == "preset" && state.personaPreset == p.id) Check() }
                            }
                        }
                    }
                    AddPage.Device -> Group {
                        SheetRow(Icons.Outlined.Computer, tr("不使用电脑"), null, onClick = { onDevice(null); page = AddPage.Main }) { if (state.deviceId == null) Check() }
                        if (state.devices.isEmpty()) SheetRow(Icons.Outlined.Computer, tr("还没有可用的电脑"), tr("在电脑上登录 Lunaris 桌面版并开启远程控制"), onClick = null) {}
                        state.devices.forEach { d ->
                            SheetRow(
                                Icons.Outlined.Computer,
                                d.name + if (state.remoteLevel == "read") tr("（只读）") else "",
                                if (d.selectable) (if (d.online) tr("在线") else "") .ifEmpty { null } else d.reasonText,
                                onClick = if (d.selectable) ({ onDevice(d.id); page = AddPage.Main }) else null,
                            ) { if (state.deviceId == d.id) Check() }
                        }
                    }
                    AddPage.ImageModel -> Group {
                        state.imageModels.forEach { m ->
                            SheetRow(
                                Icons.Outlined.Image, m.label,
                                if (m.locked) m.lockHint else m.media?.unitPrice?.takeIf { it > 0 }?.let { tr("每张约 ") + app.lunaris.ui.money(app.lunaris.ui.LocalCurrencySymbol.current, it) },
                                onClick = if (m.locked) null else ({ onImageModel(m.id) }),
                            ) { if (m.locked) Icon(Icons.Outlined.Lock, tr("未解锁"), Modifier.size(18.dp), tint = c.text3) else if (state.defaults["image"]?.model == m.id) Check() }
                        }
                    }
                    AddPage.Assistants -> Group {
                        SheetRow(Icons.Outlined.SmartToy, tr("不使用助手"), null, onClick = { onAssistant(null) }) { if (state.assistantId == null) Check() }
                        state.assistants.forEach { a -> SheetRow(Icons.Outlined.SmartToy, a.name, null, onClick = { onAssistant(a.id) }) { if (state.assistantId == a.id) Check() } }
                    }
                    AddPage.Connectors -> Group {
                        if (state.connectors.isEmpty()) SheetRow(Icons.Outlined.Extension, tr("没有已启用的连接器"), tr("在侧栏的“连接器”里添加并启用"), onClick = null) {}
                        state.connectors.forEach { con ->
                            SheetRow(Icons.Outlined.Extension, con.name, toolCount(con), onClick = { onConnector(con.id) }) { Toggle(con.id in state.mcpIds) { onConnector(con.id) } }
                        }
                    }
                    AddPage.Skills -> Group {
                        if (state.skills.isEmpty()) SheetRow(Icons.Outlined.Description, tr("还没有技能"), tr("在侧栏的“技能”里上传"), onClick = null) {}
                        state.skills.forEach { k ->
                            SheetRow(Icons.Outlined.Description, k.name, k.description, onClick = { onSkill(k.id, !k.enabled) }) { Toggle(k.enabled) { onSkill(k.id, !k.enabled) } }
                        }
                    }
                }
                }
            }
            Spacer(Modifier.height(Space.s4))
            }
        }
    }
}

private fun toolCount(c: Connector): String = tr("{0} 个工具", (c.tools as? JsonArray)?.size ?: 0)

@Composable
private fun RowScope.Tile(icon: ImageVector, label: String, onClick: () -> Unit) {
    val c = LunarisTheme.colors
    Column(
        Modifier
            .weight(1f)
            .pressable(onClick = onClick)
            .clip(RoundedCornerShape(16.dp))
            .background(c.surface)
            .border(0.5.dp, c.line, RoundedCornerShape(16.dp))
            .padding(vertical = 13.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        Box(Modifier.size(40.dp).clip(CircleShape).background(c.subtle), contentAlignment = Alignment.Center) {
            Icon(icon, null, Modifier.size(19.dp), tint = c.text)
        }
        Text(label, style = MaterialTheme.typography.labelMedium, color = c.text)
    }
}

@Composable
private fun Group(content: @Composable () -> Unit) {
    val c = LunarisTheme.colors
    Column(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .border(0.5.dp, c.line, RoundedCornerShape(16.dp))
            .background(c.line),
        verticalArrangement = Arrangement.spacedBy(0.5.dp),
    ) { content() }
}

@Composable
private fun SheetRow(icon: ImageVector, title: String, subtitle: String?, onClick: (() -> Unit)?, trailing: @Composable () -> Unit) {
    val c = LunarisTheme.colors
    Row(
        Modifier
            .fillMaxWidth()
            .background(c.surface)
            .then(if (onClick != null) Modifier.pressable(onClick = onClick) else Modifier)
            .defaultMinSize(minHeight = 48.dp)
            .padding(horizontal = 13.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Box(Modifier.size(32.dp).clip(CircleShape).background(c.subtle), contentAlignment = Alignment.Center) {
            Icon(icon, null, Modifier.size(17.dp), tint = c.text2)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(title, style = MaterialTheme.typography.bodyLarge.copy(fontSize = 14.5.sp, lineHeight = 20.sp), color = c.text, maxLines = 1)
            if (subtitle != null) Text(subtitle, style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp, lineHeight = 16.sp), color = c.text3, maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis)
        }
        trailing()
    }
}

@Composable
private fun Toggle(on: Boolean, onChange: () -> Unit) {
    Switch(
        checked = on,
        onCheckedChange = { onChange() },
        modifier = Modifier.scale(0.82f),
        colors = SwitchDefaults.colors(checkedTrackColor = LunarisTheme.colors.accent),
    )
}

@Composable
private fun Check() {
    Icon(Icons.Outlined.Check, tr("当前"), Modifier.size(18.dp), tint = LunarisTheme.colors.accent)
}

@Composable
private fun Chevron() {
    Icon(Icons.Outlined.ChevronRight, null, Modifier.size(18.dp), tint = LunarisTheme.colors.text3)
}

/** Code 会话的权限模式。 */
private val codePermissions = listOf("ask" to tr("手动询问"), "auto" to tr("自动执行"), "turbo" to "Turbo", "plan" to tr("只做计划"))
private val codePermissionHints = mapOf(
    "ask" to tr("改文件、运行命令前先问你，AI 可自主申报所需权限"),
    "auto" to tr("授权范围内直接改文件和运行命令"),
    "turbo" to tr("放行任意非高危本机与工具操作，高危操作仍须确认"),
    "plan" to tr("只给方案，不动文件"),
)
