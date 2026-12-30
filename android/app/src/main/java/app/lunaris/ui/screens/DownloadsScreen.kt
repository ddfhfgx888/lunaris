package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.Smartphone
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import app.lunaris.data.DownloadItem
import app.lunaris.data.Downloads
import app.lunaris.data.DownloadsResp
import app.lunaris.net.ApiClient
import app.lunaris.net.userMessage
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import org.koin.compose.koinInject

private sealed interface DownloadsState {
    data object Loading : DownloadsState
    data class Ready(val items: List<DownloadItem>) : DownloadsState
    data class Failed(val message: String) : DownloadsState
}

/** 下载其它客户端：Windows 桌面版、网页版；本机就是安卓，所以安卓只标“当前设备”。 */
@Composable
fun DownloadsScreen(server: String, onBack: () -> Unit) {
    val c = LunarisTheme.colors
    val client: ApiClient = koinInject()
    val context = LocalContext.current
    var state by remember { mutableStateOf<DownloadsState>(DownloadsState.Loading) }
    var attempt by remember { mutableStateOf(0) }
    LaunchedEffect(attempt) {
        state = DownloadsState.Loading
        state = runCatching { client.get<DownloadsResp>("/downloads", auth = false) }
            .fold({ DownloadsState.Ready(it.clients) }, { DownloadsState.Failed(it.userMessage()) })
    }
    // 交给系统浏览器：文件由浏览器 / 下载管理器接手
    fun open(url: String) {
        runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
            .onFailure { Toast.makeText(context, tr("没有可打开链接的应用"), Toast.LENGTH_SHORT).show() }
    }

    Page(tr("下载其它客户端"), onBack) {
        when (val s = state) {
            DownloadsState.Loading -> Box(Modifier.fillMaxWidth().padding(vertical = Space.s6), Alignment.Center) {
                CircularProgressIndicator(Modifier.size(20.dp), color = c.text2, strokeWidth = 2.dp)
            }
            is DownloadsState.Failed -> {
                Text(tr("加载失败：{0}", s.message), color = c.danger, style = MaterialTheme.typography.bodyMedium)
                SecondaryButton(tr("重试"), { attempt++ })
                // 网页版不依赖列表，加载失败时也能进
                WebCard(server, ::open)
            }
            is DownloadsState.Ready -> {
                SectionLabel(tr("桌面"))
                GroupCard {
                    val win = Downloads.of(s.items, "windows")
                    if (win == null) {
                        GroupRow("Windows", icon = Icons.Outlined.Terminal, subtitle = tr("即将发布"))
                    } else {
                        val size = Downloads.formatSize(win.size)
                        GroupRow(
                            "Windows", icon = Icons.Outlined.Terminal,
                            subtitle = listOf(tr("版本 {0}", win.version), size).filter { it.isNotEmpty() }.joinToString(" · "),
                            trailing = { SecondaryButton(tr("下载"), { open(Downloads.resolveUrl(server, win.url)) }) },
                        )
                    }
                    val mac = Downloads.of(s.items, "macos")
                    if (mac == null) {
                        GroupRow("macOS", icon = Icons.Outlined.Terminal, subtitle = tr("即将发布"))
                    } else {
                        val size = Downloads.formatSize(mac.size)
                        GroupRow(
                            "macOS", icon = Icons.Outlined.Terminal,
                            subtitle = listOf(tr("版本 {0}", mac.version), size).filter { it.isNotEmpty() }.joinToString(" · "),
                            trailing = { SecondaryButton(tr("下载"), { open(Downloads.resolveUrl(server, mac.url)) }) },
                        )
                    }
                }
                SectionLabel(tr("网页"))
                WebCard(server, ::open)
                SectionLabel(tr("移动"))
                GroupCard { GroupRow("Android", icon = Icons.Outlined.Smartphone, value = tr("当前设备")) }
            }
        }
    }
}

@Composable
private fun WebCard(server: String, open: (String) -> Unit) {
    GroupCard {
        GroupRow(
            tr("网页版"), icon = Icons.Outlined.Language, subtitle = tr("无需安装，浏览器里直接使用"),
            trailing = { SecondaryButton(tr("打开"), { open(Downloads.webUrl(server)) }) },
        )
    }
}
