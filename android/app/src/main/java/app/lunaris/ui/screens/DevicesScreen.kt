package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Computer
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import app.lunaris.net.Device
import app.lunaris.net.LunarisApi
import app.lunaris.net.RemoteAuditItem
import app.lunaris.net.RemoteInfo
import app.lunaris.net.userMessage
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

/** 我的电脑：设备列表（改名、解绑）、远程操作记录、“远程结果保存到历史”开关。 */
@Composable
fun DevicesScreen(onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val devices = remember { mutableStateListOf<Device>() }
    val audit = remember { mutableStateListOf<RemoteAuditItem>() }
    var remote by remember { mutableStateOf(RemoteInfo()) }
    var saveResults by remember { mutableStateOf(true) }
    var nextBefore by remember { mutableStateOf<Long?>(null) }
    var loaded by remember { mutableStateOf(false) }
    var renaming by remember { mutableStateOf<Device?>(null) }
    var unbinding by remember { mutableStateOf<Device?>(null) }

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    suspend fun load() {
        runCatching { api.devices() }.onSuccess { r -> devices.clear(); devices.addAll(r.data.filter { !it.legacy }); remote = r.remote }.onFailure { toast(it.userMessage()) }
        runCatching { api.remoteAudit() }.onSuccess { r -> audit.clear(); audit.addAll(r.data); nextBefore = r.nextBefore }
        runCatching { api.me() }.onSuccess { me -> saveResults = me.preferences?.remoteSaveResults ?: true }
        loaded = true
    }
    LaunchedEffect(Unit) { load() }

    Page(tr("我的电脑"), onBack) {
        if (remote.level == "off" && loaded) Text(app.lunaris.net.planText(tr("当前套餐不含远程控制。"), tr("管理员未开放远程控制。")), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        if (remote.level == "read") Text(app.lunaris.net.planText(tr("当前套餐只能远程读取文件，不能修改文件或运行命令。"), tr("只能远程读取文件，不能修改文件或运行命令。")), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        if (loaded && devices.isEmpty()) Text(tr("还没有已注册的电脑。在电脑上登录 Lunaris 桌面版并开启“允许从其他设备远程控制”后会出现在这里。"), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        if (devices.isNotEmpty()) {
            SectionLabel(tr("设备"))
            GroupCard {
                devices.forEach { d ->
                    GroupRow(
                        d.name, icon = Icons.Outlined.Computer,
                        subtitle = (if (d.online) tr("在线") else tr("离线")) + (d.reasonText?.takeIf { d.online || it != tr("不在线") }?.let { " · $it" } ?: ""),
                        onClick = { renaming = d },
                    )
                }
            }
            Text(tr("点一台电脑可以改名或解绑。"), color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = Space.s2))
        }
        if (remote.level != "off") {
            SectionLabel(tr("用量"))
            GroupCard {
                GroupRow(tr("已注册电脑"), value = "${devices.size} / ${remote.maxDevices.takeIf { it > 0 } ?: 10}")
                if (remote.remoteCallsPerDay > 0) GroupRow(tr("今天远程操作"), value = "${remote.remoteCallsToday} / ${remote.remoteCallsPerDay}")
            }
            SectionLabel(tr("隐私"))
            GroupCard {
                GroupRow(
                    tr("远程结果保存到历史"), subtitle = tr("关闭后，读取到的文件内容不会写进对话历史，下一轮也不会再给模型看"),
                    trailing = {
                        Switch(saveResults, { on ->
                            val old = saveResults; saveResults = on
                            scope.launch {
                                runCatching { api.putPrefs(kotlinx.serialization.json.buildJsonObject { put("remoteSaveResults", kotlinx.serialization.json.JsonPrimitive(on)) }) }
                                    .onFailure { saveResults = old; toast(it.userMessage()) }
                            }
                        }, colors = SwitchDefaults.colors(checkedTrackColor = c.accent))
                    },
                )
            }
        }
        if (audit.isNotEmpty()) {
            SectionLabel(tr("远程操作记录"))
            GroupCard {
                audit.forEach { a ->
                    GroupRow(
                        a.deviceName.ifBlank { tr("电脑") } + " · " + toolName(a.tool),
                        subtitle = listOf(a.argsSummary, a.createdAt.take(16).replace('T', ' ') + (a.client.takeIf { it.isNotBlank() }?.let { tr(" · 来自 {0}", it) } ?: "")).filter { it.isNotBlank() }.joinToString("\n"),
                        value = when (a.result) { "ok" -> tr("成功"); "error" -> tr("失败"); "timeout" -> tr("超时"); "cancelled" -> tr("已取消"); "unknown" -> tr("未知"); else -> a.result },
                    )
                }
            }
            nextBefore?.let { before ->
                TextButton({
                    scope.launch { runCatching { api.remoteAudit(before) }.onSuccess { r -> audit.addAll(r.data); nextBefore = r.nextBefore }.onFailure { toast(it.userMessage()) } }
                }) { Text(tr("加载更多"), color = c.accent) }
            }
        }
    }

    renaming?.let { d ->
        var name by remember(d.id) { mutableStateOf(d.name) }
        AlertDialog(
            onDismissRequest = { renaming = null },
            title = { Text(tr("电脑名称")) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Field(name, { name = it }, tr("1–60 个字"), Modifier.fillMaxWidth())
                    TextButton({ renaming = null; unbinding = d }) { Text(tr("解绑这台电脑"), color = c.danger) }
                }
            },
            confirmButton = {
                TextButton({
                    val n = name.trim(); renaming = null
                    if (n.isNotEmpty() && n != d.name) scope.launch { runCatching { api.renameDevice(d.id, n) }.onSuccess { load() }.onFailure { toast(it.userMessage()) } }
                }, enabled = name.trim().isNotEmpty() && name.trim().length <= 60) { Text(tr("保存"), color = c.accent) }
            },
            dismissButton = { TextButton({ renaming = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }
    unbinding?.let { d ->
        AlertDialog(
            onDismissRequest = { unbinding = null },
            title = { Text(tr("解绑“{0}”？", d.name)) },
            text = { Text(tr("这台电脑会立即断开远程连接，之后要在电脑上重新登录并手动重新连接才能再用。")) },
            confirmButton = {
                TextButton({
                    unbinding = null
                    scope.launch { runCatching { api.deleteDevice(d.id) }.onSuccess { toast(tr("已解绑")); load() }.onFailure { toast(it.userMessage()) } }
                }) { Text(tr("解绑"), color = c.danger) }
            },
            dismissButton = { TextButton({ unbinding = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }
}

private fun toolName(t: String): String = when (t.removePrefix("local__")) {
    "fs_list" -> tr("列出文件"); "fs_read" -> tr("读取文件"); "fs_stat" -> tr("查看文件信息"); "fs_search" -> tr("搜索文件"); "sys_info" -> tr("系统信息")
    else -> t
}
