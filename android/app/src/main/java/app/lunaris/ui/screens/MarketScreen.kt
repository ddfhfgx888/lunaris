package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.lunaris.net.CatalogItem
import app.lunaris.net.LunarisApi
import app.lunaris.net.userMessage
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.Pill
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import org.koin.compose.koinInject

private val categoryNames = mapOf(
    "docs" to tr("文档处理"), "dev" to tr("开发"), "data" to tr("数据分析"), "design" to tr("设计"), "writing" to tr("写作"),
    "research" to tr("研究"), "productivity" to tr("效率工具"), "browser" to tr("浏览器与自动化"), "search" to tr("搜索"), "other" to tr("其他"),
)

/**
 * 技能 / 连接器市场：搜索、按分类筛选、分页；技能一键安装并展示安全扫描结果，
 * 连接器按条目声明填参数和请求头（密钥用密码框），命令类和需要授权登录的显示原因、不可安装。
 */
@Composable
fun MarketScreen(kind: String, onBack: () -> Unit, onInstalled: () -> Unit) {
    Page(if (kind == "skills") tr("技能市场") else tr("连接器市场"), onBack) { MarketBody(kind, onInstalled) }
}

/** 市场内容本体：独立页面（MarketScreen）和“个性化市场”的标签页共用。 */
@Composable
fun ColumnScope.MarketBody(kind: String, onInstalled: () -> Unit) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val skills = kind == "skills"
    val items = remember { mutableStateListOf<CatalogItem>() }
    var total by remember { mutableStateOf(0) }
    var page by remember { mutableStateOf(1) }
    var query by remember { mutableStateOf("") }
    var category by remember { mutableStateOf<String?>(null) }
    var categories by remember { mutableStateOf<List<app.lunaris.net.CatalogFacet>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var installing by remember { mutableStateOf<String?>(null) }
    var form by remember { mutableStateOf<CatalogItem?>(null) }
    var unsupported by remember { mutableStateOf<CatalogItem?>(null) }
    var result by remember { mutableStateOf<String?>(null) }

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    suspend fun load(p: Int) {
        loading = true; error = null
        runCatching { api.catalog(kind, query.trim(), category, p) }
            .onSuccess { r ->
                if (p == 1) items.clear()
                items.addAll(r.data); total = r.total; page = r.page; categories = r.facets.categories
            }
            .onFailure { error = it.userMessage() }
        loading = false
    }
    // 搜索词变化稍等一下再请求，分类变化立即请求
    LaunchedEffect(query, category) { if (query.isNotEmpty()) delay(400); load(1) }

    run {
        Field(query, { query = it }, tr("搜索名称、说明、作者"), Modifier.fillMaxWidth())
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            Pill(tr("全部"), { category = null }, selected = category == null)
            categories.forEach { f -> Pill((categoryNames[f.id] ?: f.name.ifBlank { f.id }) + " ${f.count}", { category = if (category == f.id) null else f.id }, selected = category == f.id) }
        }
        error?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodyMedium) }
        if (!loading && items.isEmpty() && error == null) Text(tr("没有找到符合条件的条目。"), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        items.forEach { it0 ->
            val item = it0
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(c.surface).padding(Space.s4), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    Text(item.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (item.installed) Text(tr("已安装"), color = c.success, style = MaterialTheme.typography.labelMedium)
                }
                Text(item.description, color = c.text2, style = MaterialTheme.typography.bodyMedium, maxLines = 3, overflow = TextOverflow.Ellipsis)
                val meta = listOfNotNull(
                    item.author.takeIf { it.isNotBlank() },
                    item.source.repo.takeIf { it.isNotBlank() },
                    categoryNames[item.category],
                ).joinToString(" · ")
                if (meta.isNotEmpty()) Text(meta, color = c.text3, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
                    val unknown = item.license == "unknown" || item.license.isBlank()
                    Text(
                        when { item.license == "LicenseRef-hosted-service" -> tr("托管服务"); unknown -> tr("许可证未知"); else -> item.license },
                        color = if (unknown) c.warning else c.text3, style = MaterialTheme.typography.labelMedium,
                    )
                    when {
                        installing == item.id -> Text(tr("安装中…"), color = c.text2, style = MaterialTheme.typography.labelMedium)
                        !item.installable -> TextButton({ unsupported = item }) { Text(tr("暂不支持"), color = c.text2) }
                        else -> TextButton({
                            if (skills) {
                                installing = item.id
                                scope.launch {
                                    runCatching { api.installSkill(item.id) }
                                        .onSuccess { r ->
                                            val findings = ((r.scan as? JsonObject)?.get("findings") as? JsonArray)?.size ?: 0
                                            val skipped = (r.skipped as? JsonArray)?.size ?: 0
                                            result = tr("已安装“{0}”并为你启用。", r.name.ifBlank { item.name }) +
                                                (if (findings > 0) tr("\n安全扫描提示 {0} 条，请留意技能里的脚本。", findings) else tr("\n安全扫描没有发现问题。")) +
                                                (if (skipped > 0) tr("\n有 {0} 个文件被跳过（符号链接或二进制）。", skipped) else "")
                                            load(1); onInstalled()
                                        }
                                        .onFailure { toast(it.userMessage()) }
                                    installing = null
                                }
                            } else form = item
                        }) { Text(if (item.installed) (if (skills) tr("更新") else tr("再装一个")) else tr("安装"), color = c.accent) }
                    }
                }
            }
        }
        if (loading) Text(tr("加载中…"), color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(Space.s2))
        if (!loading && items.size < total) TextButton({ scope.launch { load(page + 1) } }) { Text(tr("加载更多（{0} / {1}）", items.size, total), color = c.accent) }
    }

    result?.let { t ->
        AlertDialog(
            onDismissRequest = { result = null }, title = { Text(tr("安装完成")) }, text = { Text(t) },
            confirmButton = { TextButton({ result = null }) { Text(tr("好的"), color = c.accent) } }, containerColor = c.surface,
        )
    }
    unsupported?.let { item ->
        val clipboard = LocalClipboardManager.current
        val cmd = (listOf(item.install.command) + item.install.args).filter { it.isNotBlank() }.joinToString(" ")
        AlertDialog(
            onDismissRequest = { unsupported = null },
            title = { Text(item.name) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(item.unsupportedReason.ifBlank { tr("手机上暂时不能从市场安装这一项。") })
                    if (cmd.isNotBlank()) Text(tr("命令：{0}", cmd), style = MaterialTheme.typography.bodySmall, color = c.text2)
                    if (item.install.requires.isNotEmpty()) Text(tr("需要：") + item.install.requires.joinToString(tr("、")), style = MaterialTheme.typography.bodySmall, color = c.text2)
                }
            },
            confirmButton = { TextButton({ unsupported = null }) { Text(tr("关闭"), color = c.text) } },
            dismissButton = if (cmd.isNotBlank()) ({ TextButton({ clipboard.setText(AnnotatedString(cmd)); toast(tr("已复制命令")) }) { Text(tr("复制命令"), color = c.accent) } }) else null,
            containerColor = c.surface,
        )
    }
    form?.let { item ->
        val params = remember(item.id) { mutableStateMapOf<String, String>() }
        val headers = remember(item.id) { mutableStateMapOf<String, String>() }
        var busy by remember(item.id) { mutableStateOf(false) }
        var err by remember(item.id) { mutableStateOf<String?>(null) }
        val missing = item.install.params.any { it.required && params[it.key].isNullOrBlank() } || item.install.headers.any { it.required && headers[it.name].isNullOrBlank() }
        AlertDialog(
            onDismissRequest = { if (!busy) form = null },
            title = { Text(tr("添加“{0}”", item.name)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(item.description, style = MaterialTheme.typography.bodySmall, color = c.text2)
                    if (item.install.params.isEmpty() && item.install.headers.isEmpty()) Text(tr("不需要填写任何内容。"), style = MaterialTheme.typography.bodyMedium)
                    item.install.params.forEach { p ->
                        Field(params[p.key].orEmpty(), { params[p.key] = it }, (p.label.ifBlank { p.key }) + if (p.required) tr("（必填）") else "", Modifier.fillMaxWidth())
                    }
                    item.install.headers.forEach { h ->
                        Field(headers[h.name].orEmpty(), { headers[h.name] = it }, (h.label.ifBlank { h.name }) + if (h.required) tr("（必填）") else "", Modifier.fillMaxWidth(), password = h.secret)
                    }
                    err?.let { Text(it, color = c.danger, style = MaterialTheme.typography.bodySmall) }
                }
            },
            confirmButton = {
                TextButton({
                    busy = true; err = null
                    scope.launch {
                        runCatching { api.installMcp(item.id, params.filterValues { it.isNotBlank() }, headers.filterValues { it.isNotBlank() }) }
                            .onSuccess { r ->
                                form = null
                                result = tr("已添加“{0}”。", r.name.ifBlank { item.name }) + (r.warning?.takeIf { it.isNotBlank() }?.let { "\n$it" } ?: "")
                                load(1); onInstalled()
                            }
                            .onFailure { err = it.userMessage() }
                        busy = false
                    }
                }, enabled = !missing && !busy) { Text(if (busy) tr("添加中…") else tr("添加"), color = c.accent) }
            },
            dismissButton = { TextButton({ form = null }, enabled = !busy) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }
}
