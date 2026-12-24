package app.lunaris.ui

import app.lunaris.i18n.tr
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogProperties
import app.lunaris.data.UpdateInfo
import app.lunaris.data.UpdateManager
import app.lunaris.data.UpdateState
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

private fun sizeText(n: Long) = if (n <= 0) "" else "%.1f MB".format(n / 1024.0 / 1024.0)

/** 更新提示：有新版本时弹窗（含更新说明）→ 下载进度 → 安装；强制更新时不能关闭。 */
@Composable
fun UpdateHost() {
    val mgr: UpdateManager = koinInject()
    val state by mgr.state.collectAsState()
    val scope = rememberCoroutineScope()
    val c = LunarisTheme.colors
    val shape = RoundedCornerShape(28.dp)

    @Composable
    fun notes(info: UpdateInfo) {
        Column(Modifier.heightIn(max = 280.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
            Text(
                listOf(sizeText(info.size), if (info.force) tr("此版本需要更新后才能继续使用") else "").filter { it.isNotEmpty() }.joinToString(" · "),
                style = MaterialTheme.typography.labelMedium, color = c.text3,
            )
            Text(info.notes.ifBlank { tr("修复问题并改进体验。") }, style = MaterialTheme.typography.bodyMedium, color = c.text)
        }
    }

    when (val s = state) {
        is UpdateState.Idle -> Unit
        is UpdateState.Available -> AlertDialog(
            onDismissRequest = { mgr.dismiss() },
            properties = DialogProperties(dismissOnBackPress = !s.info.force, dismissOnClickOutside = !s.info.force),
            title = { Text(tr("发现新版本 {0}", s.info.version)) },
            text = { notes(s.info) },
            confirmButton = { TextButton({ scope.launch { mgr.download(s.info) } }) { Text(tr("立即更新"), color = c.accent) } },
            dismissButton = if (s.info.force) null else ({ TextButton({ mgr.dismiss() }) { Text(tr("以后再说"), color = c.text) } }),
            containerColor = c.surface, shape = shape,
        )
        is UpdateState.Downloading -> AlertDialog(
            onDismissRequest = {},
            properties = DialogProperties(dismissOnBackPress = false, dismissOnClickOutside = false),
            title = { Text(tr("正在下载 {0}", s.info.version)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    LinearProgressIndicator(progress = { s.progress }, Modifier.fillMaxWidth(), color = c.accent)
                    Text("${(s.progress * 100).toInt()}%", style = MaterialTheme.typography.bodySmall, color = c.text3)
                }
            },
            confirmButton = {},
            containerColor = c.surface, shape = shape,
        )
        is UpdateState.Ready -> {
            AlertDialog(
                onDismissRequest = { if (!s.info.force) mgr.dismiss() },
                properties = DialogProperties(dismissOnBackPress = !s.info.force, dismissOnClickOutside = !s.info.force),
                title = { Text(tr("下载完成")) },
                text = { Text(tr("安装包已校验通过，点“安装”继续。"), color = c.text) },
                confirmButton = { TextButton({ mgr.install(s.file) }) { Text(tr("安装"), color = c.accent) } },
                containerColor = c.surface, shape = shape,
            )
        }
        is UpdateState.Failed -> AlertDialog(
            onDismissRequest = { mgr.dismiss() },
            properties = DialogProperties(dismissOnBackPress = !s.info.force, dismissOnClickOutside = !s.info.force),
            title = { Text(tr("更新失败")) },
            text = { Text(s.message, color = c.text) },
            confirmButton = { TextButton({ scope.launch { mgr.download(s.info) } }) { Text(tr("重试"), color = c.accent) } },
            dismissButton = if (s.info.force) null else ({ TextButton({ mgr.dismiss() }) { Text(tr("关闭"), color = c.text) } }),
            containerColor = c.surface, shape = shape,
        )
    }
}
