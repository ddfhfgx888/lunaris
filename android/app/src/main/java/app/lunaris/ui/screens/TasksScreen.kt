package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.ui.Alignment
import androidx.compose.ui.draw.clip
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.ConfirmDelete
import app.lunaris.ui.components.PendingDelete
import app.lunaris.ui.components.SecondaryButton
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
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
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import app.lunaris.net.LunarisApi
import app.lunaris.net.ModelInfo
import app.lunaris.net.Schedule
import app.lunaris.net.Task
import app.lunaris.net.TaskIn
import app.lunaris.net.TaskRun
import app.lunaris.net.TaskTemplate
import app.lunaris.net.userMessage
import app.lunaris.ui.chat.effortLabel
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.tasksFull
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.TimeZone

data class TasksState(
    val tasks: List<Task>? = null,
    val templates: List<TaskTemplate> = emptyList(),
    val devices: List<app.lunaris.net.Device> = emptyList(),
    val runs: Map<String, List<TaskRun>> = emptyMap(),
    val busy: Boolean = false,
)

class TasksViewModel(private val api: LunarisApi) : ViewModel() {
    private val _state = MutableStateFlow(TasksState())
    val state: StateFlow<TasksState> = _state.asStateFlow()
    private val _toast = MutableSharedFlow<String>(extraBufferCapacity = 8)
    val toast: SharedFlow<String> = _toast.asSharedFlow()
    private var poll: Job? = null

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

    fun load() = run {
        _state.update { it.copy(tasks = api.taskList()) }
        if (_state.value.templates.isEmpty()) _state.update { it.copy(templates = runCatching { api.taskTemplates() }.getOrDefault(emptyList())) }
        _state.update { it.copy(devices = runCatching { api.devices().data }.getOrDefault(emptyList())) }
    }

    fun save(id: String?, body: TaskIn) = run(true) {
        if (id == null) api.createTask(body) else api.patchTask(id, body)
        _state.update { it.copy(tasks = api.taskList()) }
    }

    fun setEnabled(t: Task, on: Boolean) = run {
        _state.update { s -> s.copy(tasks = s.tasks?.map { if (it.id == t.id) it.copy(enabled = on) else it }) }
        api.patchTask(t.id, TaskIn(enabled = on))
        _state.update { it.copy(tasks = api.taskList()) }
    }

    fun delete(id: String) = run {
        api.deleteTask(id)
        _state.update { it.copy(tasks = api.taskList()) }
    }

    fun loadRuns(id: String) = run { _state.update { it.copy(runs = it.runs + (id to api.taskRuns(id))) } }

    /** 立即运行一次，之后每 2.5 秒轮询运行记录，直到不再是 running（最多约 3 分钟）。 */
    fun runNow(id: String) {
        poll?.cancel()
        poll = run {
            api.runTask(id)
            _toast.tryEmit(tr("已开始运行"))
            repeat(72) {
                val runs = api.taskRuns(id)
                _state.update { it.copy(runs = it.runs + (id to runs)) }
                if (runs.firstOrNull()?.status != "running") {
                    _state.update { it.copy(tasks = api.taskList()) }
                    return@run
                }
                delay(2500)
            }
        }
    }

    override fun onCleared() {
        poll?.cancel()
    }
}

private val kinds = listOf("hourly" to tr("每小时"), "daily" to tr("每天"), "weekdays" to tr("工作日"), "weekly" to tr("每周"))
private val weekdays = listOf(1 to tr("一"), 2 to tr("二"), 3 to tr("三"), 4 to tr("四"), 5 to tr("五"), 6 to tr("六"), 0 to tr("日"))

fun describeSchedule(s: Schedule): String {
    val time = s.time ?: "00:00"
    return when (s.kind) {
        "hourly" -> tr("每小时 第 {0} 分", time.substringAfter(':', "0").toIntOrNull() ?: 0)
        "weekdays" -> tr("工作日 {0}", time)
        "weekly" -> tr("每周{0} {1}", weekdays.firstOrNull { it.first == s.dow }?.second ?: "?", time)
        else -> tr("每天 {0}", time)
    }
}

private val localFmt = DateTimeFormatter.ofPattern("MM-dd HH:mm")

private fun local(iso: String?): String? =
    iso?.let { runCatching { OffsetDateTime.parse(it).atZoneSameInstant(ZoneId.systemDefault()).format(localFmt) }.getOrNull() }

private fun statusLabel(r: TaskRun) = when (r.status) {
    "running" -> tr("运行中")
    "ok" -> tr("成功")
    else -> tr("失败") + (r.error?.takeIf { it.isNotBlank() }?.let { tr("：{0}", it) } ?: "")
}

/** 定时任务页：模板、任务列表、新建 / 编辑、立即运行与运行记录。 */
@Composable
fun TasksScreen(vm: TasksViewModel, models: List<ModelInfo>, onBack: () -> Unit, onOpenChat: (String) -> Unit) {
    val st by vm.state.collectAsState()
    val c = LunarisTheme.colors
    val context = LocalContext.current
    var form by remember { mutableStateOf<TaskForm?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }
    val plan = app.lunaris.ui.LocalPlan.current
    fun open(f: TaskForm) {
        when {
            !plan.has("scheduledTasks") -> Toast.makeText(context, app.lunaris.ui.NO_PLAN, Toast.LENGTH_SHORT).show()
            plan.tasksFull() -> Toast.makeText(context, tr("已达到套餐的定时任务数上限（{0}），升级套餐或清理后再试", plan.limits.maxScheduledTasks), Toast.LENGTH_SHORT).show()
            else -> form = f
        }
    }
    var detail by remember { mutableStateOf<Task?>(null) }
    LaunchedEffect(vm) { vm.toast.collect { Toast.makeText(context, it, Toast.LENGTH_SHORT).show() } }
    LaunchedEffect(Unit) { vm.load() }

    var tab by remember { mutableStateOf(0) }
    Page(tr("定时任务"), onBack, action = { IconButton44(Icons.Outlined.Add, tr("新建任务"), { open(TaskForm(null)) }, tint = c.text) }) {
        UnderlineTabs(listOf(tr("我的"), tr("模板")), tab) { tab = it }
        val list = st.tasks
        if (tab == 0) {
            if (list != null && list.isEmpty()) {
                EmptyPane(Icons.Outlined.Schedule, tr("还没有定时任务"), tr("让模型按时间自动运行：每天的简报、每周的整理，到点就生成。")) {
                    PrimaryButton(tr("新建任务"), { open(TaskForm(null)) })
                    SecondaryButton(tr("看看模板"), { tab = 1 })
                }
            }
            if (!list.isNullOrEmpty()) GroupCard {
                list.forEach { t ->
                    val next = if (t.enabled) local(t.nextRunAt)?.let { tr("下次 {0}", it) } else tr("已停用")
                    val hostTag = t.deviceId?.let { id -> tr("主机：") + (st.devices.firstOrNull { it.id == id }?.name ?: tr("已绑定")) }
                    GroupRow(
                        t.name, icon = Icons.Outlined.Schedule, subtitle = listOfNotNull(describeSchedule(t.schedule), next, hostTag).joinToString(" · "), onClick = { detail = t },
                        trailing = { Switch(t.enabled, { vm.setEnabled(t, it) }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent)) },
                    )
                }
            }
        } else {
            st.templates.forEach { tpl ->
                Column(
                    Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(c.surface).clickable { open(TaskForm(null, tpl)) }.padding(Space.s4),
                    verticalArrangement = Arrangement.spacedBy(Space.s1),
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                        Icon(Icons.Outlined.Schedule, null, Modifier.size(20.dp), tint = c.accent)
                        Text(tpl.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text)
                        Text(describeSchedule(tpl.schedule), style = MaterialTheme.typography.labelSmall, color = c.text3)
                    }
                    Text(tpl.description, style = MaterialTheme.typography.bodyMedium, color = c.text2)
                }
            }
            if (st.templates.isEmpty()) Text(tr("暂无模板"), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        }
    }

    form?.let { f ->
        TaskDialog(f, models, st.devices, st.busy, onDismiss = { form = null }) { id, body -> form = null; vm.save(id, body) }
    }
    detail?.let { t ->
        val live = st.tasks?.firstOrNull { it.id == t.id } ?: t
        LaunchedEffect(t.id) { vm.loadRuns(t.id) }
        val runs = st.runs[t.id].orEmpty()
        AlertDialog(
            onDismissRequest = { detail = null },
            title = { Text(live.name) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(describeSchedule(live.schedule) + (local(live.nextRunAt)?.let { tr(" · 下次 {0}", it) } ?: ""), color = c.text2, style = MaterialTheme.typography.bodyMedium)
                    Text(live.prompt, color = c.text, style = MaterialTheme.typography.bodyMedium, maxLines = 6)
                    Text(tr("运行记录"), color = c.text3, style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(top = Space.s2))
                    if (runs.isEmpty()) Text(tr("还没有运行过"), color = c.text3, style = MaterialTheme.typography.bodyMedium)
                    runs.take(8).forEach { r ->
                        Row(
                            Modifier.fillMaxWidth().then(if (r.chatId != null) Modifier.clickable { detail = null; onOpenChat(r.chatId) } else Modifier).padding(vertical = 6.dp),
                            horizontalArrangement = Arrangement.spacedBy(Space.s2),
                        ) {
                            Text(local(r.startedAt) ?: "", color = c.text2, style = MaterialTheme.typography.bodySmall)
                            Text(statusLabel(r), Modifier.weight(1f), color = if (r.status == "error") c.danger else c.text, style = MaterialTheme.typography.bodySmall, maxLines = 2)
                            if (r.chatId != null) Text(tr("查看"), color = c.accent, style = MaterialTheme.typography.bodySmall)
                        }
                    }
                }
            },
            confirmButton = { TextButton({ vm.runNow(t.id) }, enabled = runs.firstOrNull()?.status != "running") { Text(tr("立即运行"), color = c.accent) } },
            dismissButton = {
                Row {
                    TextButton({ detail = null; form = TaskForm(live) }) { Text(tr("编辑"), color = c.text) }
                    TextButton({ pending = PendingDelete(tr("删除定时任务「{0}」？以后不会再运行，运行记录也会删除。", live.name)) { detail = null; vm.delete(t.id) } }) { Text(tr("删除"), color = c.danger) }
                }
            },
            containerColor = c.surface,
            shape = RoundedCornerShape(28.dp),
        )
    }
}

/** 表单的初始内容：编辑某个任务，或者用模板预填。 */
class TaskForm(val task: Task?, val template: TaskTemplate? = null)

@Composable
private fun TaskDialog(form: TaskForm, models: List<ModelInfo>, devices: List<app.lunaris.net.Device>, busy: Boolean, onDismiss: () -> Unit, onSave: (String?, TaskIn) -> Unit) {
    val c = LunarisTheme.colors
    val t = form.task
    val tpl = form.template
    var name by remember { mutableStateOf(t?.name ?: tpl?.name.orEmpty()) }
    var prompt by remember { mutableStateOf(t?.prompt ?: tpl?.prompt.orEmpty()) }
    var model by remember { mutableStateOf(t?.model ?: models.firstOrNull()?.id.orEmpty()) }
    var deviceId by remember { mutableStateOf(t?.deviceId.orEmpty()) }
    val sched = t?.schedule ?: tpl?.schedule ?: Schedule()
    var kind by remember { mutableStateOf(sched.kind) }
    var time by remember { mutableStateOf(if (sched.kind == "hourly") (sched.time?.substringAfter(':', "00") ?: "00") else (sched.time ?: "08:00")) }
    var dow by remember { mutableStateOf(sched.dow ?: 1) }
    var search by remember { mutableStateOf("web_search" in (t?.tools ?: tpl?.tools ?: emptyList())) }
    var pick by remember { mutableStateOf(false) }
    var pickDev by remember { mutableStateOf(false) }

    val timeOk = if (kind == "hourly") (time.toIntOrNull() ?: -1) in 0..59 else Regex("^([01]\\d|2[0-3]):[0-5]\\d$").matches(time)
    val ok = name.isNotBlank() && prompt.isNotBlank() && model.isNotBlank() && timeOk && !busy

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (t == null) tr("新建任务") else tr("编辑任务")) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s3)) {
                Field(name, { name = it }, tr("任务名称"), Modifier.fillMaxWidth())
                Field(prompt, { prompt = it }, tr("提示词：到点后要让模型做什么"), Modifier.fillMaxWidth(), singleLine = false)
                Box {
                    val m = models.firstOrNull { it.id == model }
                    Pill((m?.displayName ?: tr("选择模型")) + (if (m != null && m.efforts.isNotEmpty()) tr(" · 支持思考") else ""), { pick = true })
                    DropdownMenu(pick, { pick = false }, containerColor = c.surface) {
                        models.forEach { mm -> DropdownMenuItem({ Text(mm.displayName) }, { model = mm.id; pick = false }) }
                    }
                }
                Box {
                    val d = devices.firstOrNull { it.id == deviceId }
                    Pill(d?.let { tr("远程主机：{0}", it.name) } ?: tr("不使用远程主机"), { pickDev = true })
                    DropdownMenu(pickDev, { pickDev = false }, containerColor = c.surface) {
                        DropdownMenuItem({ Text(tr("不使用远程主机")) }, { deviceId = ""; pickDev = false })
                        devices.forEach { dd ->
                            val tag = if (!dd.online) tr("（离线）") else if (!dd.selectable) tr("（未开远程）") else tr("（在线）")
                            DropdownMenuItem({ Text("${dd.name}$tag") }, { deviceId = dd.id; pickDev = false })
                        }
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    kinds.forEach { (k, label) -> Pill(label, { kind = k; if (k == "hourly") time = "00" else if (!Regex("^\\d\\d:\\d\\d$").matches(time)) time = "08:00" }, selected = kind == k) }
                }
                if (kind == "weekly") {
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        weekdays.forEach { (d, label) -> Pill(label, { dow = d }, selected = dow == d) }
                    }
                }
                Field(time, { time = it }, if (kind == "hourly") tr("每小时的第几分钟（0-59）") else tr("时间（24 小时制，如 08:30）"), Modifier.fillMaxWidth())
                Row(verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
                    Text(tr("联网搜索"), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, color = c.text)
                    Switch(search, { search = it }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent))
                }
                Text(tr("时区：{0}。后台运行时不能确认工具调用，所以不会使用需要确认的连接器与沙箱。", TimeZone.getDefault().id), color = c.text3, style = MaterialTheme.typography.bodySmall)
            }
        },
        confirmButton = {
            TextButton(
                {
                    val s = Schedule(
                        kind = kind,
                        time = if (kind == "hourly") "00:%02d".format(time.toInt()) else time,
                        dow = if (kind == "weekly") dow else null,
                        tz = TimeZone.getDefault().id,
                    )
                    onSave(t?.id, TaskIn(name.trim(), prompt.trim(), model, s, if (search) listOf("web_search") else emptyList(), t?.enabled ?: true, deviceId))
                },
                enabled = ok,
            ) { Text(tr("保存"), color = c.accent) }
        },
        dismissButton = { TextButton(onDismiss) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}
