package app.lunaris.ui.screens

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ArrowUpward
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.Computer
import androidx.compose.material.icons.outlined.EditNote
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.LaptopMac
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.i18n.tr
import app.lunaris.net.ChatItem
import app.lunaris.net.Device
import app.lunaris.ui.chat.ChatViewModel
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.LocalReduceMotion
import app.lunaris.ui.components.card
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.theme.Space
import app.lunaris.ui.theme.displayFont

private data class CodeProjectGroup(
    val key: String,
    val title: String,
    val subtitle: String? = null,
    val projectId: String? = null,
    val deviceId: String? = null,
    val rootLabel: String? = null,
    val chats: List<ChatItem>,
)

/**
 * 独立的 Code 与远程控制工作台（仿 Claude 暖瓷极简美学 + 远程环境/项目/会话分层管理）：
 * - 汇总网页端、桌面端与手机端全部 Code / 远程操控会话，彻底与左侧日常对话分离
 * - 顶部环境筛选条：全部 | Cloud | 已连接的远程设备（实时在线绿点状态）
 * - 分组视图：「项目」（含绑定项目、远程电脑工作目录与代码仓库，可折叠并一键新建会话）与「最近」
 * - 底部悬浮极简指令框：直接面向当前选中环境（Cloud 或指定远程电脑）发起任务
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun CodeHubScreen(
    vm: ChatViewModel,
    onBack: () -> Unit,
    onOpenChat: (String) -> Unit,
    onStartSession: (projectId: String?, deviceId: String?, prompt: String?) -> Unit,
    onManageDevices: () -> Unit,
) {
    val state by vm.state.collectAsState()
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current

    // envKey: "all" | "cloud" | "dev:<deviceId>"
    var envKey by rememberSaveable { mutableStateOf("all") }
    var searching by rememberSaveable { mutableStateOf(false) }
    var query by rememberSaveable { mutableStateOf("") }
    var composerText by rememberSaveable { mutableStateOf("") }
    var moreMenu by remember { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<ChatItem?>(null) }
    var renaming by remember { mutableStateOf<ChatItem?>(null) }
    var deleting by remember { mutableStateOf<ChatItem?>(null) }
    val expandedMap = remember { mutableStateMapOf<String, Boolean>() }

    LaunchedEffect(Unit) { vm.refreshCodeHub() }

    val selectedDevice: Device? = remember(envKey, state.devices) {
        if (envKey.startsWith("dev:")) state.devices.firstOrNull { it.id == envKey.removePrefix("dev:") } else null
    }
    val deviceNames = remember(state.devices) { state.devices.associate { it.id to it.name } }
    val projectNames = remember(state.projects) { state.projects.associate { it.id to it.name } }

    // 按当前环境与关键词过滤全部 Code 会话
    val filteredChats = remember(state.codeChatsList, envKey, query, projectNames, deviceNames) {
        val q = query.trim()
        state.codeChatsList.filter { chat ->
            val envOk = when {
                envKey == "all" -> true
                envKey == "cloud" -> chat.deviceId.isNullOrBlank() && chat.code?.environment != "local"
                envKey.startsWith("dev:") -> {
                    val did = envKey.removePrefix("dev:")
                    chat.deviceId == did || (chat.deviceId.isNullOrBlank() && chat.code?.environment == "local" && state.devices.size == 1)
                }
                else -> true
            }
            if (!envOk) return@filter false
            if (q.isEmpty()) return@filter true
            chat.title.contains(q, ignoreCase = true) ||
                (chat.code?.repo?.contains(q, ignoreCase = true) == true) ||
                (chat.projectId?.let { projectNames[it] }?.contains(q, ignoreCase = true) == true) ||
                (chat.deviceId?.let { deviceNames[it] }?.contains(q, ignoreCase = true) == true)
        }
    }

    // 构造「项目」折叠分组：1) 有 Code 会话的项目 2) 选中远程设备的工作目录 3) 按 Git 仓库归组的会话
    val (projectGroups, recentChats) = remember(filteredChats, state.projects, selectedDevice, envKey, query) {
        val groups = mutableListOf<CodeProjectGroup>()
        val usedChatIds = mutableSetOf<String>()
        val q = query.trim()

        // 1. 平台项目分组
        val byProject = filteredChats.filter { !it.projectId.isNullOrBlank() }.groupBy { it.projectId!! }
        state.projects.forEach { proj ->
            val list = byProject[proj.id].orEmpty()
            val showEmptyProj = envKey == "all" && q.isEmpty() && list.isNotEmpty()
            if (list.isNotEmpty() || showEmptyProj) {
                groups += CodeProjectGroup(
                    key = "proj:${proj.id}",
                    title = proj.name,
                    projectId = proj.id,
                    deviceId = selectedDevice?.id,
                    chats = list,
                )
                list.forEach { usedChatIds += it.id }
            }
        }

        // 2. 已选中远程电脑的授权工作目录（如 WIN-VGPU 下的项目文件夹）
        if (selectedDevice != null) {
            selectedDevice.roots.forEach { root ->
                val matchesQ = q.isEmpty() || root.label.contains(q, ignoreCase = true)
                if (matchesQ) {
                    val matched = filteredChats.filter { chat ->
                        chat.id !in usedChatIds && (
                            chat.code?.repo?.contains(root.label, ignoreCase = true) == true ||
                                chat.title.contains(root.label, ignoreCase = true)
                            )
                    }
                    groups += CodeProjectGroup(
                        key = "root:${selectedDevice.id}:${root.id}",
                        title = root.label.ifBlank { root.id },
                        subtitle = selectedDevice.name,
                        deviceId = selectedDevice.id,
                        rootLabel = root.label.ifBlank { root.id },
                        chats = matched,
                    )
                    matched.forEach { usedChatIds += it.id }
                }
            }
        }

        // 3. 按 Git 仓库归组的 Code 会话（云端或桌面端）
        val byRepo = filteredChats
            .filter { it.id !in usedChatIds && !it.code?.repo.isNullOrBlank() }
            .groupBy { repoShortName(it.code?.repo.orEmpty()) }
        byRepo.forEach { (repoLabel, list) ->
            groups += CodeProjectGroup(
                key = "repo:$repoLabel",
                title = repoLabel,
                subtitle = if (list.any { it.code?.environment == "local" }) tr("本机仓库") else "Cloud",
                deviceId = selectedDevice?.id,
                chats = list,
            )
            list.forEach { usedChatIds += it.id }
        }

        // 4. 其余独立 Code 会话归入「最近」
        val standalone = filteredChats.filter { it.id !in usedChatIds }
        groups to standalone
    }

    val onlineColor = Color(0xFF2E8B57)
    val targetDeviceId = selectedDevice?.id

    Box(Modifier.fillMaxSize().background(c.bg)) {
        Column(Modifier.fillMaxSize().statusBarsPadding()) {
            // 顶部栏（Claude 极简比例：返回圆钮 + 衬线标题 + 右侧胶囊操作组）
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    Modifier
                        .size(40.dp)
                        .pressable(onClick = onBack)
                        .clip(CircleShape)
                        .background(c.surface)
                        .border(0.5.dp, c.line, CircleShape)
                        .semantics { contentDescription = tr("返回") },
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(Icons.AutoMirrored.Outlined.ArrowBack, null, Modifier.size(19.dp), tint = c.text)
                }

                Column(Modifier.weight(1f)) {
                    Text(
                        "Code",
                        style = MaterialTheme.typography.displaySmall.copy(
                            fontFamily = displayFont("Code"),
                            fontSize = 23.sp,
                            lineHeight = 28.sp,
                            fontWeight = FontWeight(450),
                        ),
                        color = c.text,
                        maxLines = 1,
                    )
                }

                // 右侧精致胶囊（搜索 / 远程设备 / 更多）
                Row(
                    Modifier
                        .height(40.dp)
                        .clip(CircleShape)
                        .background(c.surface)
                        .border(0.5.dp, c.line, CircleShape)
                        .padding(horizontal = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Box(
                        Modifier
                            .size(34.dp)
                            .pressable { searching = !searching; if (!searching) query = "" }
                            .clip(CircleShape)
                            .background(if (searching) c.selected else Color.Transparent)
                            .semantics { contentDescription = tr("搜索 Code 会话") },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(if (searching) Icons.Outlined.Close else Icons.Outlined.Search, null, Modifier.size(18.dp), tint = c.text)
                    }
                    Box(
                        Modifier
                            .size(34.dp)
                            .pressable(onClick = onManageDevices)
                            .clip(CircleShape)
                            .semantics { contentDescription = tr("管理远程设备") },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(Icons.Outlined.Computer, null, Modifier.size(18.dp), tint = c.text)
                    }
                    Box {
                        Box(
                            Modifier
                                .size(34.dp)
                                .pressable { moreMenu = true }
                                .clip(CircleShape)
                                .semantics { contentDescription = tr("更多操作") },
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(Icons.Outlined.MoreVert, null, Modifier.size(18.dp), tint = c.text)
                        }
                        DropdownMenu(moreMenu, { moreMenu = false }, containerColor = c.surface, shape = RoundedCornerShape(16.dp)) {
                            DropdownMenuItem(
                                text = { Text(tr("刷新设备与会话"), color = c.text) },
                                leadingIcon = { Icon(Icons.Outlined.Refresh, null, Modifier.size(18.dp), tint = c.text2) },
                                onClick = { moreMenu = false; vm.refreshCodeHub() },
                            )
                            DropdownMenuItem(
                                text = { Text(tr("管理已连接设备"), color = c.text) },
                                leadingIcon = { Icon(Icons.Outlined.Computer, null, Modifier.size(18.dp), tint = c.text2) },
                                onClick = { moreMenu = false; onManageDevices() },
                            )
                            DropdownMenuItem(
                                text = { Text(tr("新建空白 Code 会话"), color = c.text) },
                                leadingIcon = { Icon(Icons.Outlined.EditNote, null, Modifier.size(18.dp), tint = c.text2) },
                                onClick = { moreMenu = false; onStartSession(null, targetDeviceId, null) },
                            )
                        }
                    }
                }
            }

            // 搜索栏
            AnimatedVisibility(
                visible = searching,
                enter = if (reduce) fadeIn(tween(80)) else expandVertically(tween(170, easing = Motion.easeOut)) + fadeIn(tween(140)),
                exit = if (reduce) fadeOut(tween(60)) else shrinkVertically(tween(130, easing = Motion.easeOut)) + fadeOut(tween(90)),
            ) {
                Field(
                    value = query,
                    onValueChange = { query = it },
                    placeholder = tr("搜索项目、仓库或 Code 会话"),
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
                )
            }

            // 环境与远程设备筛选条：全部 | ☁ Cloud | ● 🖥 WIN-VGPU ...
            Row(
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                EnvFilterPill(
                    selected = envKey == "all",
                    label = tr("全部"),
                    onClick = { envKey = "all" },
                )
                EnvFilterPill(
                    selected = envKey == "cloud",
                    label = "Cloud",
                    leading = {
                        Icon(
                            Icons.Outlined.Cloud,
                            null,
                            Modifier.size(15.dp),
                            tint = if (envKey == "cloud") c.text else c.text2,
                        )
                    },
                    onClick = { envKey = "cloud" },
                )
                state.devices.forEach { dev ->
                    val key = "dev:${dev.id}"
                    val sel = envKey == key
                    EnvFilterPill(
                        selected = sel,
                        label = dev.name.ifBlank { tr("未命名设备") },
                        leading = {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Box(
                                    Modifier
                                        .size(7.dp)
                                        .clip(CircleShape)
                                        .background(if (dev.online) onlineColor else c.text3.copy(alpha = 0.55f)),
                                )
                                Icon(
                                    Icons.Outlined.LaptopMac,
                                    null,
                                    Modifier.size(15.dp),
                                    tint = if (sel) c.text else c.text2,
                                )
                            }
                        },
                        onClick = { envKey = key },
                    )
                }
            }

            HorizontalDivider(Modifier.padding(top = 4.dp), thickness = 0.5.dp, color = c.line)

            // 主内容区
            LazyColumn(
                Modifier.weight(1f).fillMaxWidth(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 112.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                // 选中具体远程设备时，展示精炼的设备状态条
                if (selectedDevice != null) {
                    item(key = "device-card") {
                        DeviceStatusStrip(
                            device = selectedDevice,
                            onlineColor = onlineColor,
                            onManage = onManageDevices,
                        )
                        Spacer(Modifier.height(10.dp))
                    }
                } else if (state.devices.isEmpty() && !state.codeHubLoading && envKey == "all") {
                    item(key = "no-device-hint") {
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(c.surface)
                                .border(0.5.dp, c.line, RoundedCornerShape(14.dp))
                                .pressable(onClick = onManageDevices)
                                .padding(horizontal = 14.dp, vertical = 11.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Icon(Icons.Outlined.Computer, null, Modifier.size(18.dp), tint = c.accent)
                            Column(Modifier.weight(1f)) {
                                Text(tr("连接你的电脑进行远程操控"), style = MaterialTheme.typography.titleSmall, color = c.text)
                                Text(tr("在桌面端开启远程控制后，这里可直接选择设备与目录"), style = MaterialTheme.typography.labelSmall, color = c.text3)
                            }
                        }
                        Spacer(Modifier.height(10.dp))
                    }
                }

                // 「项目」折叠分组区
                if (projectGroups.isNotEmpty()) {
                    item(key = "sec-projects") {
                        Text(
                            tr("项目"),
                            Modifier.padding(start = 4.dp, top = 4.dp, bottom = 6.dp),
                            style = MaterialTheme.typography.labelMedium,
                            color = c.text3,
                        )
                    }
                    projectGroups.forEach { group ->
                        val expanded = expandedMap[group.key] ?: true
                        item(key = "grp-${group.key}") {
                            ProjectGroupHeader(
                                group = group,
                                expanded = expanded,
                                onToggle = { expandedMap[group.key] = !expanded },
                                onNewChat = {
                                    onStartSession(group.projectId, group.deviceId ?: targetDeviceId, null)
                                    group.rootLabel?.let { root ->
                                        vm.setPreset(
                                            app.lunaris.ui.chat.ComposerPreset(
                                                kind = "dir",
                                                badge = tr("目录 · {0}", root),
                                                promptPrefix = tr("在目录 {0} 中：\n", root),
                                                placeholder = tr("描述要在此目录执行的任务…"),
                                            )
                                        )
                                    }
                                },
                            )
                        }
                        if (expanded) {
                            if (group.chats.isEmpty()) {
                                item(key = "grp-empty-${group.key}") {
                                    Text(
                                        tr("点击右侧按钮在此目录新建远程会话"),
                                        Modifier.padding(start = 38.dp, top = 2.dp, bottom = 8.dp),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = c.text3,
                                    )
                                }
                            } else {
                                items(group.chats, key = { "g-${group.key}-${it.id}" }) { item ->
                                    CodeChatRow(
                                        item = item,
                                        indented = true,
                                        envBadge = null,
                                        menuOpen = menuFor?.id == item.id,
                                        onOpen = { onOpenChat(item.id) },
                                        onLongClick = { menuFor = item },
                                        onDismissMenu = { menuFor = null },
                                        onPin = { menuFor = null; vm.togglePin(item) },
                                        onRename = { menuFor = null; renaming = item },
                                        onDelete = { menuFor = null; deleting = item },
                                    )
                                }
                            }
                        }
                    }
                }

                // 「最近」独立 Code 会话区
                if (recentChats.isNotEmpty() || projectGroups.isEmpty()) {
                    item(key = "sec-recent") {
                        Text(
                            tr("最近"),
                            Modifier.padding(start = 4.dp, top = if (projectGroups.isNotEmpty()) 14.dp else 4.dp, bottom = 6.dp),
                            style = MaterialTheme.typography.labelMedium,
                            color = c.text3,
                        )
                    }
                }

                if (state.codeHubLoading && filteredChats.isEmpty()) {
                    item(key = "loading") {
                        Box(Modifier.fillMaxWidth().padding(vertical = 36.dp), contentAlignment = Alignment.Center) {
                            CircularProgressIndicator(Modifier.size(22.dp), color = c.accent, strokeWidth = 2.dp)
                        }
                    }
                } else if (recentChats.isEmpty() && projectGroups.isEmpty()) {
                    item(key = "empty-code") {
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .padding(vertical = 28.dp, horizontal = 8.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Box(
                                Modifier.size(44.dp).clip(CircleShape).background(c.surface).border(0.5.dp, c.line, CircleShape),
                                contentAlignment = Alignment.Center,
                            ) {
                                Icon(Icons.Outlined.Terminal, null, Modifier.size(20.dp), tint = c.text2)
                            }
                            Text(
                                if (query.isNotBlank()) tr("没有匹配的 Code 会话") else tr("还没有 Code 会话"),
                                style = MaterialTheme.typography.titleSmall,
                                color = c.text,
                            )
                            Text(
                                if (selectedDevice != null) tr("在下方输入指令，直接向 {0} 发起远程编码任务", selectedDevice.name)
                                else tr("网页端、桌面端与手机端的全部 Code 会话都会汇总在这里"),
                                style = MaterialTheme.typography.bodySmall,
                                color = c.text3,
                            )
                        }
                    }
                } else {
                    items(recentChats, key = { "rec-${it.id}" }) { item ->
                        val badge = when {
                            !item.deviceId.isNullOrBlank() -> deviceNames[item.deviceId] ?: tr("远程设备")
                            item.code?.environment == "local" -> tr("本机")
                            else -> "Cloud"
                        }
                        CodeChatRow(
                            item = item,
                            indented = false,
                            envBadge = if (envKey == "all") badge else null,
                            menuOpen = menuFor?.id == item.id,
                            onOpen = { onOpenChat(item.id) },
                            onLongClick = { menuFor = item },
                            onDismissMenu = { menuFor = null },
                            onPin = { menuFor = null; vm.togglePin(item) },
                            onRename = { menuFor = null; renaming = item },
                            onDelete = { menuFor = null; deleting = item },
                        )
                    }
                }
            }
        }

        // 底部悬浮 Claude 风格快捷指令栏
        Column(
            Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .background(Brush.verticalGradient(0f to Color.Transparent, 0.35f to c.bg, 1f to c.bg))
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 14.dp, vertical = 10.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            val canSend = composerText.trim().isNotEmpty()
            val sendBg by animateColorAsState(if (canSend) c.ink else c.subtle, tween(150, easing = Motion.easeOut), label = "codeSendBg")
            val sendTint by animateColorAsState(if (canSend) c.onInk else c.text3, tween(150, easing = Motion.easeOut), label = "codeSendTint")
            Column(
                Modifier
                    .fillMaxWidth()
                    .widthIn(max = 720.dp)
                    .card(RoundedCornerShape(26.dp), elevation = 2.dp)
                    .padding(horizontal = 8.dp, vertical = 7.dp),
            ) {
                if (selectedDevice != null) {
                    Row(
                        Modifier.padding(start = 10.dp, end = 10.dp, top = 2.dp, bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(Modifier.size(6.dp).clip(CircleShape).background(if (selectedDevice.online) onlineColor else c.text3))
                        Text(
                            tr("目标环境：{0}", selectedDevice.name),
                            style = MaterialTheme.typography.labelSmall,
                            color = c.accent,
                        )
                    }
                }
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Box(
                        Modifier
                            .size(40.dp)
                            .pressable { onStartSession(null, targetDeviceId, null) }
                            .clip(CircleShape)
                            .semantics { contentDescription = tr("新建 Code 会话") },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(Icons.Outlined.Add, null, Modifier.size(21.dp), tint = c.text2)
                    }
                    Box(
                        Modifier.weight(1f).heightIn(min = 40.dp, max = 120.dp).padding(horizontal = 6.dp, vertical = 8.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        BasicTextField(
                            value = composerText,
                            onValueChange = { composerText = it },
                            textStyle = MaterialTheme.typography.bodyLarge.copy(color = c.text),
                            cursorBrush = SolidColor(c.accent),
                            modifier = Modifier.fillMaxWidth().semantics { contentDescription = tr("输入 Code 指令") },
                            decorationBox = { inner ->
                                Box {
                                    if (composerText.isEmpty()) {
                                        Text(
                                            if (selectedDevice != null) tr("向 {0} 发送编码任务…", selectedDevice.name) else tr("问问 Code…"),
                                            style = MaterialTheme.typography.bodyLarge,
                                            color = c.text3,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                    inner()
                                }
                            },
                        )
                    }
                    Box(
                        Modifier
                            .size(40.dp)
                            .pressable(enabled = canSend) {
                                val text = composerText.trim()
                                composerText = ""
                                onStartSession(null, targetDeviceId, text)
                            }
                            .clip(CircleShape)
                            .background(sendBg)
                            .semantics { contentDescription = tr("发送 Code 任务") },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(Icons.Outlined.ArrowUpward, null, Modifier.size(19.dp), tint = sendTint)
                    }
                }
            }
        }
    }

    renaming?.let { item ->
        var title by rememberSaveable(item.id) { mutableStateOf(item.title) }
        AlertDialog(
            onDismissRequest = { renaming = null },
            title = { Text(tr("重命名")) },
            text = { Field(title, { title = it }, "", Modifier.fillMaxWidth()) },
            confirmButton = {
                TextButton(
                    onClick = { val next = title.trim(); renaming = null; if (next.isNotEmpty()) vm.rename(item, next) },
                    enabled = title.isNotBlank(),
                ) { Text(tr("保存"), color = c.accent) }
            },
            dismissButton = { TextButton({ renaming = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }

    deleting?.let { item ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(tr("删除这个 Code 会话？")) },
            text = { Text(tr("删除后无法恢复。")) },
            confirmButton = { TextButton({ deleting = null; vm.delete(item) }) { Text(tr("删除"), color = c.danger) } },
            dismissButton = { TextButton({ deleting = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

@Composable
private fun EnvFilterPill(
    selected: Boolean,
    label: String,
    leading: (@Composable () -> Unit)? = null,
    onClick: () -> Unit,
) {
    val c = LunarisTheme.colors
    val bg by animateColorAsState(if (selected) c.surface else Color.Transparent, tween(140, easing = Motion.easeOut), label = "envPillBg")
    val border = if (selected) c.line else Color.Transparent
    Row(
        Modifier
            .height(36.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .background(bg)
            .border(0.75.dp, border, CircleShape)
            .padding(horizontal = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (leading != null) leading()
        Text(
            label,
            style = MaterialTheme.typography.labelLarge.copy(
                fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal,
                fontSize = 14.sp,
            ),
            color = if (selected) c.text else c.text2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun DeviceStatusStrip(
    device: Device,
    onlineColor: Color,
    onManage: () -> Unit,
) {
    val c = LunarisTheme.colors
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(c.surface)
            .border(0.5.dp, c.line, RoundedCornerShape(14.dp))
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.size(8.dp).clip(CircleShape).background(if (device.online) onlineColor else c.text3))
        Column(Modifier.weight(1f)) {
            Text(device.name, style = MaterialTheme.typography.titleSmall, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val statusText = when {
                !device.online -> device.reasonText ?: tr("离线")
                !device.remoteEnabled -> tr("在线 · 电脑端尚未开启远程控制")
                device.roots.isEmpty() -> tr("在线 · 尚未选择可访问的工作目录")
                else -> tr("在线 · {0} 个已授权工作目录", device.roots.size)
            }
            Text(statusText, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        TextButton(onClick = onManage) {
            Text(tr("设备设置"), color = c.accent, style = MaterialTheme.typography.labelMedium)
        }
    }
}

@Composable
private fun ProjectGroupHeader(
    group: CodeProjectGroup,
    expanded: Boolean,
    onToggle: () -> Unit,
    onNewChat: () -> Unit,
) {
    val c = LunarisTheme.colors
    val rot by animateFloatAsState(if (expanded) 0f else -90f, tween(160, easing = Motion.easeOut), label = "projChevron")
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .pressable(onClick = onToggle)
            .heightIn(min = 46.dp)
            .padding(start = 6.dp, end = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(Icons.Outlined.Folder, null, Modifier.size(19.dp), tint = c.text2)
        Column(Modifier.weight(1f)) {
            Text(
                group.title,
                style = MaterialTheme.typography.titleSmall.copy(fontSize = 15.sp, fontWeight = FontWeight.Medium),
                color = c.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (!group.subtitle.isNullOrBlank()) {
                Text(group.subtitle, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1)
            }
        }
        Icon(
            Icons.Outlined.ExpandMore,
            if (expanded) tr("收起") else tr("展开"),
            Modifier.size(19.dp).rotate(rot),
            tint = c.text3,
        )
        Box(
            Modifier
                .size(38.dp)
                .pressable(onClick = onNewChat)
                .clip(CircleShape)
                .semantics { contentDescription = tr("在 {0} 中新建 Code 会话", group.title) },
            contentAlignment = Alignment.Center,
        ) {
            Icon(Icons.Outlined.EditNote, null, Modifier.size(19.dp), tint = c.text2)
        }
    }
}

@Composable
private fun CodeChatRow(
    item: ChatItem,
    indented: Boolean,
    envBadge: String?,
    menuOpen: Boolean,
    onOpen: () -> Unit,
    onLongClick: () -> Unit,
    onDismissMenu: () -> Unit,
    onPin: () -> Unit,
    onRename: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LunarisTheme.colors
    Box {
        Row(
            Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(12.dp))
                .pressable(onClick = onOpen, onLongClick = onLongClick, onLongClickLabel = tr("会话操作"))
                .heightIn(min = 44.dp)
                .padding(start = if (indented) 36.dp else 8.dp, end = 10.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(
                item.title.ifBlank { tr("新 Code 会话") },
                Modifier.weight(1f),
                style = MaterialTheme.typography.bodyLarge.copy(fontSize = 15.sp),
                color = c.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (!envBadge.isNullOrBlank()) {
                Text(
                    envBadge,
                    Modifier
                        .clip(CircleShape)
                        .background(c.subtle)
                        .padding(horizontal = 8.dp, vertical = 2.dp),
                    style = MaterialTheme.typography.labelSmall,
                    color = c.text3,
                    maxLines = 1,
                )
            }
        }
        DropdownMenu(menuOpen, onDismissMenu, containerColor = c.surface, shape = RoundedCornerShape(16.dp)) {
            DropdownMenuItem({ Text(if (item.pinned) tr("取消置顶") else tr("置顶")) }, onPin)
            DropdownMenuItem({ Text(tr("重命名")) }, onRename)
            DropdownMenuItem({ Text(tr("删除"), color = c.danger) }, onDelete)
        }
    }
}

private fun repoShortName(repo: String): String =
    repo.trim().removeSuffix(".git").split('/').filter { it.isNotBlank() }.lastOrNull() ?: repo.trim()
