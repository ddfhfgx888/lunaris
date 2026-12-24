package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import android.net.Uri
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CheckBox
import androidx.compose.material.icons.outlined.CheckBoxOutlineBlank
import androidx.compose.material.icons.outlined.FileUpload
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.lunaris.net.ImportFileIn
import app.lunaris.net.ImportPreviewResp
import app.lunaris.net.ImportReq
import app.lunaris.net.LunarisApi
import app.lunaris.net.userMessage
import app.lunaris.ui.components.GroupCard
import app.lunaris.ui.components.GroupRow
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SecondaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.readUri
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.koin.compose.koinInject
import java.io.ByteArrayInputStream
import java.util.zip.ZipInputStream

private val importSources = listOf(
    "" to tr("自动识别"),
    "claude_code" to "Claude Code",
    "antigravity" to "Antigravity / CLI",
    "claude_desktop" to "Claude Desktop",
    "chatgpt" to "ChatGPT",
    "codex_cli" to "Codex CLI",
    "grok_build" to "Grok Build",
    "markdown" to "Markdown / JSON",
)

/** 返回可导入的文件，以及因为超过上限（100 个、共 16 MB）或压缩包损坏而没读进来的个数。 */
internal fun extractImportFiles(entries: List<Triple<String, String, ByteArray>>): Pair<List<ImportFileIn>, Int> {
    val out = mutableListOf<ImportFileIn>()
    var total = 0
    var skipped = 0
    val cap = 16 * 1024 * 1024
    for ((name, _, bytes) in entries) {
        val lower = name.lowercase()
        val isZip = lower.endsWith(".zip") || (bytes.size >= 4 && bytes[0] == 'P'.code.toByte() && bytes[1] == 'K'.code.toByte())
        if (isZip) {
            runCatching {
                ZipInputStream(ByteArrayInputStream(bytes)).use { zis ->
                    var e = zis.nextEntry
                    while (e != null) {
                        val ename = e.name.replace('\\', '/')
                        val elow = ename.lowercase()
                        if (!e.isDirectory && !ename.contains("..") && !ename.startsWith("__MACOSX") &&
                            (elow.endsWith(".json") || elow.endsWith(".jsonl") || elow.endsWith(".md") || elow.endsWith(".txt"))
                        ) {
                            val b = if (out.size < 100) readCapped(zis, cap - total) else null
                            if (b == null) skipped++
                            else if (b.isNotEmpty()) {
                                total += b.size
                                out += ImportFileIn(ename, b.toString(Charsets.UTF_8))
                            }
                        }
                        e = zis.nextEntry
                    }
                }
            }.onFailure { skipped++ }
        } else if (out.size >= 100 || total + bytes.size > cap) {
            skipped++
        } else if (bytes.isNotEmpty()) {
            total += bytes.size
            out += ImportFileIn(name, bytes.toString(Charsets.UTF_8))
        }
    }
    return out to skipped
}

/** 最多读 max 字节，超过返回 null：压缩包里的文件解开后可能非常大。 */
private fun readCapped(input: java.io.InputStream, max: Int): ByteArray? {
    val buf = java.io.ByteArrayOutputStream()
    val chunk = ByteArray(64 * 1024)
    while (true) {
        val n = input.read(chunk)
        if (n < 0) return buf.toByteArray()
        if (buf.size() + n > max) return null
        buf.write(chunk, 0, n)
    }
}

/** 导入对话与项目页面：支持从 Claude Code、Antigravity / CLI、Claude Desktop、ChatGPT、Codex CLI、Grok Build 等导出包导入。 */
@Composable
fun ImportScreen(
    onBack: () -> Unit,
    onImported: (firstChatId: String) -> Unit,
) {
    val api: LunarisApi = koinInject()
    val c = LunarisTheme.colors
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    fun toast(t: String) = Toast.makeText(ctx, t, Toast.LENGTH_SHORT).show()

    var source by remember { mutableStateOf("") }
    var files by remember { mutableStateOf<List<ImportFileIn>>(emptyList()) }
    var preview by remember { mutableStateOf<ImportPreviewResp?>(null) }
    var selConvs by remember { mutableStateOf<Set<String>>(emptySet()) }
    var selProjs by remember { mutableStateOf<Set<String>>(emptySet()) }
    var parsing by remember { mutableStateOf(false) }
    var committing by remember { mutableStateOf(false) }

    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetMultipleContents()) { uris: List<Uri> ->
        if (uris.isEmpty()) return@rememberLauncherForActivityResult
        parsing = true
        scope.launch {
            val (loaded, skipped) = withContext(Dispatchers.IO) {
                val raw = uris.mapNotNull { readUri(ctx, it) }
                val (ok, bad) = extractImportFiles(raw)
                ok to bad + uris.size - raw.size
            }
            if (skipped > 0) toast(tr("有 {0} 个文件太大、太多或无法读取，已跳过", skipped))
            if (loaded.isEmpty()) {
                toast(tr("未找到可解析的 JSON / JSONL / MD / ZIP 文件"))
                parsing = false
                return@launch
            }
            runCatching { api.importPreview(ImportReq(source = source, files = loaded)) }
                .onSuccess { res ->
                    files = loaded
                    preview = res
                    selConvs = res.conversations.map { it.key }.toSet()
                    selProjs = res.projects.map { it.key }.toSet()
                }
                .onFailure { toast(it.userMessage()) }
            parsing = false
        }
    }

    Page(tr("导入对话与项目"), onBack) {
        Text(
            tr("支持从 Claude Code、Antigravity / CLI、Claude Desktop、ChatGPT、Codex CLI、Grok Build 等导出的 .zip / .json / .jsonl / .md 文件一键导入历史对话与项目文档。"),
            style = MaterialTheme.typography.bodyMedium,
            color = c.text2,
        )

        if (preview == null) {
            SectionLabel(tr("来源格式"))
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(Space.s2),
            ) {
                importSources.forEach { (id, label) ->
                    Pill(label, selected = source == id, onClick = { source = id })
                }
            }

            PrimaryButton(
                text = if (parsing) tr("正在解析…") else tr("选择导出文件或压缩包"),
                onClick = { picker.launch("*/*") },
                modifier = Modifier.fillMaxWidth(),
                enabled = !parsing,
                loading = parsing,
            )

            GroupCard {
                GroupRow("Claude Code", icon = Icons.Outlined.FileUpload, subtitle = tr("支持 ~/.claude/projects/*.jsonl 与 CLAUDE.md"))
                GroupRow("Antigravity / CLI", icon = Icons.Outlined.FileUpload, subtitle = tr("支持 transcript.jsonl 与脑图/计划 .md"))
                GroupRow("Claude / ChatGPT", icon = Icons.Outlined.FileUpload, subtitle = tr("支持官方数据导出 .zip 或 conversations.json"))
                GroupRow("Codex CLI / Grok Build", icon = Icons.Outlined.FileUpload, subtitle = tr("支持 rollout-*.jsonl、AGENTS.md 与 Grok 导出包"))
            }
        } else {
            val pv = preview!!
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(c.surface).padding(Space.s4),
                verticalArrangement = Arrangement.spacedBy(Space.s1),
            ) {
                Text(tr("已识别来源：{0}", pv.sourceLabel.ifBlank { tr("通用导入") }), style = MaterialTheme.typography.titleMedium, color = c.text)
                Text(tr("共 {0} 个项目、{1} 条对话", pv.projects.size, pv.conversations.size), style = MaterialTheme.typography.bodySmall, color = c.text2)
            }

            if (pv.projects.isNotEmpty()) {
                SectionLabel(tr("项目（{0}/{1}）", selProjs.size, pv.projects.size))
                GroupCard {
                    pv.projects.forEach { pr ->
                        val checked = pr.key in selProjs
                        GroupRow(
                            label = pr.name,
                            subtitle = tr("{0} 个文档 · {1} 条关联对话", pr.fileCount, pr.chatCount),
                            onClick = { selProjs = if (checked) selProjs - pr.key else selProjs + pr.key },
                            trailing = { Icon(if (checked) Icons.Outlined.CheckBox else Icons.Outlined.CheckBoxOutlineBlank, null, tint = if (checked) c.accent else c.text3) },
                        )
                    }
                }
            }

            if (pv.conversations.isNotEmpty()) {
                SectionLabel(tr("历史对话（{0}/{1}）", selConvs.size, pv.conversations.size))
                GroupCard {
                    pv.conversations.forEach { cv ->
                        val checked = cv.key in selConvs
                        GroupRow(
                            label = cv.title.ifBlank { tr("导入的对话") },
                            subtitle = buildString {
                                append(tr("{0} 条消息", cv.messageCount))
                                if (cv.preview.isNotBlank()) append(" · ${cv.preview}")
                            },
                            onClick = { selConvs = if (checked) selConvs - cv.key else selConvs + cv.key },
                            trailing = { Icon(if (checked) Icons.Outlined.CheckBox else Icons.Outlined.CheckBoxOutlineBlank, null, tint = if (checked) c.accent else c.text3) },
                        )
                    }
                }
            }

            PrimaryButton(
                text = tr("导入所选（{0} 项目 / {1} 对话）", selProjs.size, selConvs.size),
                onClick = {
                    committing = true
                    scope.launch {
                        runCatching {
                            api.importCommit(
                                ImportReq(
                                    source = source,
                                    files = files,
                                    conversationKeys = selConvs.toList(),
                                    projectKeys = selProjs.toList(),
                                ),
                            )
                        }.onSuccess { r ->
                            toast(tr("已导入 {0} 个项目、{1} 条对话", r.projectsCreated, r.chatsCreated))
                            onImported(r.firstChatId)
                        }.onFailure { toast(it.userMessage()) }
                        committing = false
                    }
                },
                modifier = Modifier.fillMaxWidth(),
                enabled = !committing && (selConvs.isNotEmpty() || selProjs.isNotEmpty()),
                loading = committing,
            )
            SecondaryButton(
                text = tr("重新选择文件"),
                onClick = { preview = null; files = emptyList() },
                modifier = Modifier.fillMaxWidth(),
                enabled = !committing,
            )
        }
    }
}
