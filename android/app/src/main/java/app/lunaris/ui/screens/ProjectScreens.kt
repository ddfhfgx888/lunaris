package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.outlined.Code
import androidx.compose.material.icons.outlined.Lightbulb
import androidx.compose.material.icons.outlined.MenuBook
import androidx.compose.material.icons.outlined.StarOutline
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Interests
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import app.lunaris.data.Artifact
import app.lunaris.net.ChatItem
import app.lunaris.net.LibItem
import app.lunaris.net.LunarisApi
import app.lunaris.net.Project
import app.lunaris.net.ProjectIn
import app.lunaris.net.ProjectThread
import app.lunaris.net.userMessage
import app.lunaris.ui.chat.ArtifactSheet
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.fileLimitMb
import app.lunaris.ui.projectsFull
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class ProjectState(
    val project: Project? = null,
    val chats: List<ChatItem> = emptyList(),
    val threads: List<ProjectThread>? = null,
    val library: List<LibItem>? = null,
    val devices: List<app.lunaris.net.Device> = emptyList(),
    val artifact: Artifact? = null,
    /** 项目文件的文本预览：(文件名, 内容) */
    val preview: Pair<String, String>? = null,
    val busy: Boolean = false,
    val deleted: Boolean = false,
)

/** 单个项目页的数据：项目、项目内对话、子线程（有运行中的时轮询）、文件库。 */
class ProjectViewModel(private val api: LunarisApi) : ViewModel() {
    private val _state = MutableStateFlow(ProjectState())
    val state: StateFlow<ProjectState> = _state.asStateFlow()
    private val _toast = MutableSharedFlow<String>(extraBufferCapacity = 8)
    val toast: SharedFlow<String> = _toast.asSharedFlow()
    private var id: String? = null

    private fun run(busy: Boolean = false, block: suspend () -> Unit) = viewModelScope.launch {
        if (busy) _state.update { it.copy(busy = true) }
        try {
            block()
        } catch (e: Exception) {
            _toast.tryEmit(e.userMessage())
        } finally {
            if (busy) _state.update { it.copy(busy = false) }
        }
    }

    fun load(projectId: String) {
        if (id != projectId) {
            id = projectId
            _state.value = ProjectState()
        }
        run {
            _state.update { s -> s.copy(project = api.projectList().firstOrNull { it.id == projectId }) }
            _state.update { it.copy(chats = api.projectChats(projectId)) }
        }
        loadThreads()
        loadLibrary()
    }

    fun loadThreads() {
        val pid = id ?: return
        run { _state.update { it.copy(threads = api.projectThreads(pid)) } }
    }

    fun loadLibrary() {
        val pid = id ?: return
        run { _state.update { it.copy(library = api.projectLibrary(pid)) } }
        run { _state.update { it.copy(devices = runCatching { api.devices().data }.getOrDefault(emptyList())) } }
    }

    fun resolve(chatId: String, resolved: Boolean) = run {
        api.resolveThread(chatId, resolved)
        loadThreads()
    }

    fun openLibraryItem(item: LibItem) {
        val pid = id ?: return
        val chatId = item.chatId
        val ident = item.identifier
        if (item.kind != "artifact" || chatId == null || ident == null) {
            if (item.size > 200 * 1024) {
                _toast.tryEmit(tr("文件太大，不能在手机上预览"))
                return
            }
            run {
                val text = String(api.projectFile(item.id), Charsets.UTF_8)
                _state.update { it.copy(preview = item.name to text) }
            }
            return
        }
        run {
            val a = api.libraryArtifact(pid, chatId, ident)
            _state.update { it.copy(artifact = Artifact(ident, a.type, a.title, a.content, false)) }
        }
    }

    fun closePreview() = _state.update { it.copy(preview = null) }

    fun upload(files: List<Triple<String, String, ByteArray>>) = run(true) {
        val pid = id ?: return@run
        files.forEach { (n, m, b) -> api.uploadProjectFile(pid, n, m, b) }
        _toast.tryEmit(tr("已上传 {0} 个文件", files.size))
        _state.update { it.copy(library = api.projectLibrary(pid)) }
    }

    fun closeArtifact() = _state.update { it.copy(artifact = null) }

    fun save(name: String, goal: String, instructions: String, icon: String, model: String, code: app.lunaris.net.CodeCfg?, deviceId: String?) = run(true) {
        val pid = id ?: return@run
        api.patchProject(pid, ProjectIn(name.trim(), instructions, goal, icon = icon, defaultModel = model, code = code, deviceId = deviceId ?: ""), clearCode = code == null)
        _toast.tryEmit(tr("已保存"))
        load(pid)
    }

    fun setPinned(on: Boolean) = run {
        val pid = id ?: return@run
        api.patchProject(pid, ProjectIn(pinned = on))
        load(pid)
    }

    fun delete() = run(true) {
        val pid = id ?: return@run
        api.deleteProject(pid)
        _state.update { it.copy(deleted = true) }
    }
}

private fun dateOf(iso: String) = iso.take(10)

// ---------------- 项目列表 ----------------

@Composable
fun ProjectsScreen(vm: LibraryViewModel, onBack: () -> Unit, onCreate: () -> Unit, onOpen: (Project) -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    Toasts(vm)
    val plan = app.lunaris.ui.LocalPlan.current
    val ctx = LocalContext.current
    val create = {
        if (plan.projectsFull()) Toast.makeText(ctx, tr("已达到套餐的项目数上限（{0}），升级套餐或清理后再试", plan.limits.maxProjects), Toast.LENGTH_SHORT).show() else onCreate()
    }
    LaunchedEffect(Unit) { vm.loadProjects() }
    Page(tr("项目"), onBack, action = { IconButton44(Icons.Outlined.Add, tr("新建项目"), create, tint = c.text) }) {
        if (plan.limits.maxProjects > 0) Text(tr("项目 {0} / {1}", plan.usage.projects, plan.limits.maxProjects), style = MaterialTheme.typography.labelMedium, color = c.text3)
        val list = st.projects
        if (list != null && list.isEmpty()) {
            EmptyPane(Icons.Outlined.Folder, tr("还没有项目"), tr("项目把目标、背景和文件放在一起，里面的对话都会遵循它。")) {
                PrimaryButton(tr("新建项目"), create)
            }
        }
        list?.forEach { p ->
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(c.surface).clickable { onOpen(p) }.padding(Space.s4),
                verticalArrangement = Arrangement.spacedBy(Space.s1),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Icon(projectIcon(p.icon), null, Modifier.size(20.dp), tint = c.accent)
                    Text(p.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1)
                    if (p.pinned) Text(tr("置顶"), style = MaterialTheme.typography.labelSmall, color = c.text3)
                }
                val sub = p.goal.ifBlank { p.instructions }
                if (sub.isNotBlank()) Text(sub, style = MaterialTheme.typography.bodyMedium, color = c.text2, maxLines = 2)
                Text(
                    listOfNotNull(tr("{0} 个对话", p.chatCount), if (p.fileCount > 0) tr("{0} 个文件", p.fileCount) else null, dateOf(p.lastActivityAt).ifBlank { null }).joinToString(" · "),
                    style = MaterialTheme.typography.labelSmall, color = c.text3,
                )
            }
        }
    }
}

// ---------------- 新建项目（Goal / Context） ----------------

@Composable
fun NewProjectScreen(vm: LibraryViewModel, onBack: () -> Unit, onCreated: (String) -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    var name by remember { mutableStateOf("") }
    var goal by remember { mutableStateOf("") }
    var context by remember { mutableStateOf("") }
    Toasts(vm)
    Page(tr("新建项目"), onBack) {
        SectionLabel(tr("名称"))
        Field(name, { name = it }, tr("给项目起个名字"), Modifier.fillMaxWidth())
        SectionLabel(tr("目标（Goal）"))
        Field(goal, { goal = it }, tr("这个项目要达成什么？"), Modifier.fillMaxWidth(), singleLine = false)
        SectionLabel(tr("背景（Context）"))
        Field(context, { context = it }, tr("给项目里所有对话的背景和要求，比如语气、约束、常用资料"), Modifier.fillMaxWidth(), singleLine = false)
        Text(tr("创建后可以在项目页上传文件、让总助手派出子线程并行处理。"), style = MaterialTheme.typography.bodySmall, color = c.text3)
        PrimaryButton(
            tr("创建项目"), { vm.createProject(name, goal, context, onCreated) },
            Modifier.fillMaxWidth(), enabled = name.isNotBlank(), loading = st.busy,
        )
    }
}

// ---------------- 项目页 ----------------

private val threadGroups = listOf("waiting" to tr("等你处理"), "running" to tr("运行中"), "idle" to tr("空闲"), "resolved" to tr("已解决"))

@Composable
fun ProjectDetailScreen(
    vm: ProjectViewModel,
    projectId: String,
    onBack: () -> Unit,
    onOpenChat: (String) -> Unit,
    onNewChat: (Project) -> Unit,
    onNewCodeChat: (Project) -> Unit,
    models: List<app.lunaris.net.ModelInfo>,
    onAnswer: (String, String) -> Unit,
    onDeleted: () -> Unit,
) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val plan = app.lunaris.ui.LocalPlan.current
    var tab by remember { mutableStateOf(0) }
    var confirmDelete by remember { mutableStateOf(false) }
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val picker = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.GetMultipleContents()) { uris ->
        scope.launch {
            val read = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { uris.mapNotNull { app.lunaris.ui.readUri(context, it) } }
            val big = read.filter { it.third.size > plan.fileLimitMb() * 1024 * 1024 }
            if (big.isNotEmpty()) Toast.makeText(context, tr("单个文件不能超过 {0}MB", plan.fileLimitMb()), Toast.LENGTH_SHORT).show()
            val files = read - big.toSet()
            if (read.size < uris.size) Toast.makeText(context, tr("有文件无法读取，或超过 20MB"), Toast.LENGTH_SHORT).show()
            if (files.isNotEmpty()) vm.upload(files)
        }
    }
    LaunchedEffect(projectId) { vm.load(projectId) }
    LaunchedEffect(vm) { vm.toast.collect { Toast.makeText(context, it, Toast.LENGTH_SHORT).show() } }
    LaunchedEffect(st.deleted) { if (st.deleted) onDeleted() }
    // 有子线程在运行时，每 2.5 秒刷新一次
    val running = st.threads.orEmpty().any { it.status == "running" }
    LaunchedEffect(running, projectId) {
        while (running) {
            delay(2500)
            vm.loadThreads()
        }
    }
    val p = st.project

    Page(p?.name ?: tr("项目"), onBack) {
        if (p == null) {
            Hint(tr("正在加载…"))
            return@Page
        }
        if (p.goal.isNotBlank()) Text(p.goal, style = MaterialTheme.typography.bodyMedium, color = c.text2)
        val waiting = st.threads.orEmpty().count { it.status == "waiting" }
        UnderlineTabs(listOf(tr("对话"), if (waiting > 0) tr("子线程 ({0})", waiting) else tr("子线程"), tr("文件库"), tr("设置")), tab) { tab = it }
        when (tab) {
            0 -> {
                p.mainChatId?.let { PrimaryButton(tr("与总助手对话"), { onOpenChat(it) }, Modifier.fillMaxWidth()) }
                SecondaryButton(tr("在项目里开始新对话"), { onNewChat(p) }, Modifier.fillMaxWidth())
                if (p.code != null) SecondaryButton(tr("新建 Code 会话"), { onNewCodeChat(p) }, Modifier.fillMaxWidth())
                if (st.chats.isEmpty()) Text(tr("项目里还没有其他对话。"), style = MaterialTheme.typography.bodyMedium, color = c.text3)
                else GroupCard {
                    st.chats.forEach { ch ->
                        GroupRow(ch.title.ifBlank { tr("新对话") }, icon = Icons.Outlined.ChatBubbleOutline, value = dateOf(ch.updatedAt), onClick = { onOpenChat(ch.id) })
                    }
                }
            }
            1 -> {
                val threads = st.threads
                if (threads == null) Hint(tr("正在加载…"))
                else if (threads.isEmpty()) Hint(tr("还没有子线程。让总助手“并行调研几个主题”之类的任务，它会派出子线程分头处理，结果汇总在这里。"))
                threadGroups.forEach { (key, label) ->
                    val items = threads.orEmpty().filter { it.status == key }
                    if (items.isNotEmpty()) {
                        SectionLabel(label)
                        items.forEach { t -> ThreadCard(t, onOpenChat, onAnswer) { vm.resolve(t.id, key != "resolved") } }
                    }
                }
            }
            2 -> {
                val lib = st.library
                SecondaryButton(tr("上传文件"), { picker.launch("*/*") }, Modifier.fillMaxWidth())
                if (lib == null) Hint(tr("正在加载…"))
                else if (lib.isEmpty()) Hint(tr("文件库是空的。项目文件和对话里生成的 Artifacts 会汇总在这里。"))
                else GroupCard {
                    lib.forEach { it ->
                        GroupRow(
                            it.name, icon = if (it.kind == "artifact") Icons.Outlined.Interests else Icons.Outlined.Description,
                            subtitle = listOfNotNull(sizeOf(it.size), dateOf(it.updatedAt).ifBlank { null }).joinToString(" · "),
                            onClick = { vm.openLibraryItem(it) },
                        )
                    }
                }
            }
            else -> ProjectSettings(p, st.busy, models, st.devices, vm::save, vm::setPinned) { confirmDelete = true }
        }
    }

    st.artifact?.let { ArtifactSheet(listOf(it)) { vm.closeArtifact() } }
    st.preview?.let { (name, text) ->
        AlertDialog(
            onDismissRequest = { vm.closePreview() },
            title = { Text(name, maxLines = 1) },
            text = {
                androidx.compose.foundation.text.selection.SelectionContainer {
                    Text(
                        text, fontFamily = app.lunaris.ui.theme.Mono, style = MaterialTheme.typography.bodySmall, color = c.text,
                        modifier = Modifier.heightIn(max = 420.dp).verticalScroll(androidx.compose.foundation.rememberScrollState()),
                    )
                }
            },
            confirmButton = { TextButton({ vm.closePreview() }) { Text(tr("关闭"), color = c.accent) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text(tr("删除这个项目？")) },
            text = { Text(tr("总助手和子线程会一起删除，项目里的普通对话保留。")) },
            confirmButton = { TextButton({ confirmDelete = false; vm.delete() }) { Text(tr("删除"), color = c.danger) } },
            dismissButton = { TextButton({ confirmDelete = false }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

private fun sizeOf(n: Long): String? = when {
    n <= 0 -> null
    n < 1024 -> "$n B"
    n < 1024 * 1024 -> "${n / 1024} KB"
    else -> "%.1f MB".format(n / 1024.0 / 1024.0)
}

@Composable
private fun ThreadCard(t: ProjectThread, onOpen: (String) -> Unit, onAnswer: (String, String) -> Unit, onToggleResolved: () -> Unit) {
    val c = LunarisTheme.colors
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(c.surface).clickable { onOpen(t.id) }.padding(Space.s4),
        verticalArrangement = Arrangement.spacedBy(Space.s2),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            val dot = when (t.status) { "waiting" -> c.accent; "running" -> c.success; else -> c.text3 }
            Column(Modifier.size(8.dp).clip(CircleShape).background(dot)) {}
            Text(t.title.ifBlank { tr("子线程") }, Modifier.weight(1f), style = MaterialTheme.typography.titleSmall, color = c.text, maxLines = 1)
            Text(dateOf(t.updatedAt), style = MaterialTheme.typography.labelSmall, color = c.text3)
        }
        val d = t.decision
        if (t.status == "waiting" && d != null && d.question.isNotBlank()) {
            Text(d.question, style = MaterialTheme.typography.bodyMedium, color = c.text)
            if (d.options.isNotEmpty()) Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                d.options.take(3).forEach { o -> Pill(o, { onAnswer(t.id, o) }) }
            }
        } else if (t.summary.isNotBlank()) {
            Text(t.summary, style = MaterialTheme.typography.bodyMedium, color = c.text2, maxLines = 3)
        }
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            Pill(tr("打开"), { onOpen(t.id) })
            if (t.status != "running") Pill(if (t.status == "resolved") tr("重新打开") else tr("标记已解决"), onToggleResolved)
        }
    }
}

private val iconChoices = listOf("folder" to tr("文件夹"), "code" to tr("代码"), "book" to tr("书"), "star" to tr("星标"), "bulb" to tr("灵感"))

fun projectIcon(name: String) = when (name) {
    "code" -> Icons.Outlined.Code
    "book" -> Icons.Outlined.MenuBook
    "star" -> Icons.Outlined.StarOutline
    "bulb" -> Icons.Outlined.Lightbulb
    else -> Icons.Outlined.Folder
}

@Composable
private fun ProjectSettings(
    p: Project, busy: Boolean, models: List<app.lunaris.net.ModelInfo>,
    devices: List<app.lunaris.net.Device>,
    onSave: (String, String, String, String, String, app.lunaris.net.CodeCfg?, String?) -> Unit,
    onPin: (Boolean) -> Unit, onDelete: () -> Unit,
) {
    val c = LunarisTheme.colors
    var name by remember(p.id, p.name) { mutableStateOf(p.name) }
    var goal by remember(p.id, p.goal) { mutableStateOf(p.goal) }
    var ins by remember(p.id, p.instructions) { mutableStateOf(p.instructions) }
    var icon by remember(p.id, p.icon) { mutableStateOf(p.icon.ifBlank { "folder" }) }
    var model by remember(p.id, p.defaultModel) { mutableStateOf(p.defaultModel.orEmpty()) }
    var pickModel by remember { mutableStateOf(false) }
    var deviceId by remember(p.id, p.deviceId) { mutableStateOf(p.deviceId.orEmpty()) }
    var pickDevice by remember { mutableStateOf(false) }
    var codeOn by remember(p.id, p.code) { mutableStateOf(p.code != null) }
    var repo by remember(p.id, p.code) { mutableStateOf(p.code?.repo.orEmpty()) }
    var branch by remember(p.id, p.code) { mutableStateOf(p.code?.branch.orEmpty()) }
    var perm by remember(p.id, p.code) { mutableStateOf(p.code?.permission ?: "ask") }
    SectionLabel(tr("名称"))
    Field(name, { name = it }, tr("项目名称"), Modifier.fillMaxWidth())
    SectionLabel(tr("图标"))
    Row(Modifier.fillMaxWidth().horizontalScroll(androidx.compose.foundation.rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
        iconChoices.forEach { (k, label) -> Pill(label, { icon = k }, selected = icon == k) }
    }
    SectionLabel(tr("目标（Goal）"))
    Field(goal, { goal = it }, tr("这个项目要达成什么？"), Modifier.fillMaxWidth(), singleLine = false)
    SectionLabel(tr("背景（Context）"))
    Field(ins, { ins = it }, tr("给项目里所有对话的背景和要求"), Modifier.fillMaxWidth(), singleLine = false)
    SectionLabel(tr("默认模型"))
    androidx.compose.foundation.layout.Box {
        Pill(models.firstOrNull { it.id == model }?.displayName ?: tr("自动"), { pickModel = true })
        androidx.compose.material3.DropdownMenu(pickModel, { pickModel = false }, containerColor = c.surface) {
            androidx.compose.material3.DropdownMenuItem({ Text(tr("自动")) }, { model = ""; pickModel = false })
            models.forEach { m -> androidx.compose.material3.DropdownMenuItem({ Text(m.displayName) }, { model = m.id; pickModel = false }) }
        }
    }
    SectionLabel(tr("远程主机（项目总对话与子线程默认继承）"))
    androidx.compose.foundation.layout.Box {
        val curDev = devices.firstOrNull { it.id == deviceId }
        Pill(curDev?.name ?: tr("不绑定远程主机"), { pickDevice = true })
        androidx.compose.material3.DropdownMenu(pickDevice, { pickDevice = false }, containerColor = c.surface) {
            androidx.compose.material3.DropdownMenuItem({ Text(tr("不绑定远程主机")) }, { deviceId = ""; pickDevice = false })
            devices.forEach { d ->
                val tag = if (!d.online) tr("（离线）") else if (!d.selectable) tr("（未开远程）") else tr("（在线）")
                androidx.compose.material3.DropdownMenuItem({ Text("${d.name}$tag") }, { deviceId = d.id; pickDevice = false })
            }
        }
    }
    GroupCard {
        GroupRow(
            tr("关联 Code 环境"), subtitle = tr("在项目里新建 Code 会话时沿用"),
            trailing = { Switch(codeOn, { codeOn = it }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
        )
    }
    if (codeOn) {
        Field(repo, { repo = it }, tr("仓库地址（可选，https 开头）"), Modifier.fillMaxWidth())
        Field(branch, { branch = it }, tr("分支（可选）"), Modifier.fillMaxWidth())
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            listOf("ask" to tr("每次确认"), "auto" to tr("自动执行"), "plan" to tr("只做计划")).forEach { (k, label) -> Pill(label, { perm = k }, selected = perm == k) }
        }
    }
    PrimaryButton(
        tr("保存"),
        {
            val code = if (codeOn) (p.code ?: app.lunaris.net.CodeCfg()).copy(repo = repo.trim().ifBlank { null }, branch = branch.trim().ifBlank { null }, permission = perm) else null
            onSave(name, goal, ins, icon, model, code, deviceId.ifBlank { null })
        },
        Modifier.fillMaxWidth(), enabled = name.isNotBlank(), loading = busy,
    )
    GroupCard {
        GroupRow(
            tr("置顶"), trailing = { Switch(p.pinned, onPin, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
        )
        GroupRow(tr("删除项目"), onClick = onDelete, danger = true)
    }
}
