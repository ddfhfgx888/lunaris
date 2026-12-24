package app.lunaris.ui.chat

import app.lunaris.data.ShareRedact
import app.lunaris.i18n.tr
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Link
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.Shield
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.net.ChatShareItem
import app.lunaris.net.ChatSummaryResp
import app.lunaris.net.CreateShareReq
import app.lunaris.net.LunarisApi
import app.lunaris.net.Msg
import app.lunaris.net.RedactFinding
import app.lunaris.net.RedactReq
import app.lunaris.net.ShareMsgItem
import app.lunaris.net.userMessage
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.ConfirmDelete
import app.lunaris.ui.components.PendingDelete
import app.lunaris.ui.components.LocalReduceMotion
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.launch
import org.koin.compose.koinInject

private fun copyToClipboard(context: Context, label: String, text: String, toast: String) {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
    cm.setPrimaryClip(ClipData.newPlainText(label, text))
    Toast.makeText(context, toast, Toast.LENGTH_SHORT).show()
}

private fun sharePlainText(context: Context, subject: String, text: String) {
    val intent = Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_SUBJECT, subject)
        putExtra(Intent.EXTRA_TEXT, text)
    }
    runCatching {
        context.startActivity(Intent.createChooser(intent, tr("分享对话")))
    }.onFailure {
        Toast.makeText(context, tr("未找到可用的分享应用"), Toast.LENGTH_SHORT).show()
    }
}

private fun buildSummaryMarkdown(title: String, s: ChatSummaryResp): String = buildString {
    append("# ").append(title.ifBlank { tr("对话概要") }).append("\n\n")
    if (s.overview.isNotBlank()) append(s.overview.trim()).append("\n\n")
    if (s.topics.isNotEmpty()) append(tr("**主题**：")).append(s.topics.joinToString(" · ")).append("\n\n")
    if (s.keyPoints.isNotEmpty()) {
        append(tr("## 关键要点\n"))
        s.keyPoints.forEach { append("- ").append(it).append('\n') }
        append('\n')
    }
    if (s.decisions.isNotEmpty()) {
        append(tr("## 结论与决定\n"))
        s.decisions.forEach { append("- ").append(it).append('\n') }
        append('\n')
    }
    if (s.actionItems.isNotEmpty()) {
        append(tr("## 后续行动项\n"))
        s.actionItems.forEach { append("- [ ] ").append(it).append('\n') }
    }
}.trim()

private fun buildShareMarkdown(title: String, items: List<ShareMsgItem>): String = buildString {
    append("# ").append(title.ifBlank { tr("分享的对话") }).append("\n\n")
    items.forEach { item ->
        append("### ").append(if (item.role == "user") tr("我") else tr("助手")).append("\n\n")
        append(item.text.trim()).append("\n\n---\n\n")
    }
}.trim()

/** 对话概要总结面板：克制的编辑部排版，无多余外框，一目了然。 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ChatSummarySheet(
    chatId: String,
    chatTitle: String,
    onDismiss: () -> Unit,
) {
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val api = koinInject<LunarisApi>()

    var summary by remember(chatId) { mutableStateOf<ChatSummaryResp?>(null) }
    var loading by remember(chatId) { mutableStateOf(true) }
    var generating by remember(chatId) { mutableStateOf(false) }
    var error by remember(chatId) { mutableStateOf<String?>(null) }

    fun runGenerate() {
        scope.launch {
            generating = true
            error = null
            runCatching { api.generateChatSummary(chatId) }
                .onSuccess { summary = it }
                .onFailure { error = it.userMessage() }
            generating = false
            loading = false
        }
    }

    LaunchedEffect(chatId) {
        loading = true
        error = null
        runCatching { api.chatSummary(chatId) }
            .onSuccess { res ->
                if (res.exists) {
                    summary = res
                    loading = false
                } else {
                    runGenerate()
                }
            }
            .onFailure {
                error = it.userMessage()
                loading = false
            }
    }

    LunarisSheet(onDismiss) {
        Column(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s4),
            verticalArrangement = Arrangement.spacedBy(Space.s3),
        ) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Text(tr("对话概要"), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text)
                if (summary != null) {
                    Row(
                        Modifier
                            .clip(CircleShape)
                            .pressable(enabled = !generating) { runGenerate() }
                            .padding(horizontal = 10.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (generating) {
                            CircularProgressIndicator(Modifier.size(13.dp), color = c.text2, strokeWidth = 1.8.dp)
                        } else {
                            Icon(Icons.Outlined.Refresh, null, Modifier.size(15.dp), tint = c.text2)
                        }
                        Text(if (generating) tr("更新中") else tr("刷新"), style = MaterialTheme.typography.labelMedium, color = c.text2, maxLines = 1, softWrap = false)
                    }
                }
            }

            if (loading || (generating && summary == null)) {
                Column(
                    Modifier.fillMaxWidth().padding(vertical = 40.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    CircularProgressIndicator(Modifier.size(22.dp), color = c.text2, strokeWidth = 2.dp)
                    Text(tr("正在提炼要点…"), style = MaterialTheme.typography.bodyMedium, color = c.text2)
                }
            } else if (error != null && summary == null) {
                Column(Modifier.fillMaxWidth().padding(vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text(error ?: tr("生成失败"), style = MaterialTheme.typography.bodyMedium, color = c.danger)
                    PrimaryButton(tr("重试"), { runGenerate() }, Modifier.fillMaxWidth())
                }
            } else if (summary != null) {
                val data = summary!!
                Column(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(max = 460.dp)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(16.dp),
                ) {
                    if (error != null) {
                        Text(error!!, style = MaterialTheme.typography.bodySmall, color = c.danger)
                    }
                    if (data.stale && !generating) {
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(c.subtle)
                                .padding(horizontal = 12.dp, vertical = 9.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(tr("对话有新消息，概要可更新"), Modifier.weight(1f), style = MaterialTheme.typography.labelMedium, color = c.text2)
                            Text(
                                tr("立即更新"),
                                style = MaterialTheme.typography.labelLarge,
                                color = c.accent,
                                modifier = Modifier.pressable { runGenerate() },
                            )
                        }
                    }

                    SelectionContainer {
                        Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
                            if (data.overview.isNotBlank()) {
                                Text(
                                    data.overview,
                                    style = MaterialTheme.typography.bodyLarge.copy(fontSize = 15.sp, lineHeight = 24.sp),
                                    color = c.text,
                                )
                            }

                            if (data.topics.isNotEmpty()) {
                                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                    data.topics.forEach { tag ->
                                        Text(
                                            tag,
                                            style = MaterialTheme.typography.labelSmall,
                                            color = c.text2,
                                            modifier = Modifier
                                                .clip(CircleShape)
                                                .background(c.subtle)
                                                .padding(horizontal = 10.dp, vertical = 4.dp),
                                        )
                                    }
                                }
                            }

                            if (data.keyPoints.isNotEmpty()) {
                                SummaryBlock(tr("关键要点")) {
                                    data.keyPoints.forEach { pt ->
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            Text("·", color = c.text3, style = MaterialTheme.typography.bodyMedium)
                                            Text(pt, style = MaterialTheme.typography.bodyMedium.copy(lineHeight = 22.sp), color = c.text)
                                        }
                                    }
                                }
                            }

                            if (data.decisions.isNotEmpty()) {
                                SummaryBlock(tr("结论与决定")) {
                                    data.decisions.forEach { dec ->
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            Text("·", color = c.accent, style = MaterialTheme.typography.bodyMedium)
                                            Text(dec, style = MaterialTheme.typography.bodyMedium.copy(lineHeight = 22.sp), color = c.text)
                                        }
                                    }
                                }
                            }

                            if (data.actionItems.isNotEmpty()) {
                                SummaryBlock(tr("后续行动")) {
                                    data.actionItems.forEach { act ->
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            Text("□", color = c.text3, style = MaterialTheme.typography.bodyMedium)
                                            Text(act, style = MaterialTheme.typography.bodyMedium.copy(lineHeight = 22.sp), color = c.text)
                                        }
                                    }
                                }
                            }
                        }
                    }

                    Text(
                        tr("基于 {0} 条消息", data.messageCount) + if (data.model.isNotBlank()) " · ${data.model}" else "",
                        style = MaterialTheme.typography.labelSmall,
                        color = c.text3,
                    )
                }

                Box(
                    Modifier
                        .fillMaxWidth()
                        .height(46.dp)
                        .clip(CircleShape)
                        .background(c.ink)
                        .pressable { copyToClipboard(context, tr("对话概要"), buildSummaryMarkdown(chatTitle, data), tr("已复制概要")) },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Icon(Icons.Outlined.ContentCopy, null, Modifier.size(16.dp), tint = c.onInk)
                        Text(tr("复制概要"), style = MaterialTheme.typography.labelLarge, color = c.onInk, maxLines = 1, softWrap = false)
                    }
                }
            }
            Spacer(Modifier.height(Space.s1))
        }
    }
}

@Composable
private fun SummaryBlock(title: String, content: @Composable () -> Unit) {
    val c = LunarisTheme.colors
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        HorizontalDivider(thickness = 0.5.dp, color = c.line)
        Text(title, style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = c.text2)
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) { content() }
    }
}

/**
 * 极简克制的对话分享面板：
 * 直接聚焦「选消息 → 可选 AI 脱敏 → 生成链接」主流程；标题/匿名/有效期收进折叠设置行，已分享链接收进顶栏入口。
 */
@Composable
fun ChatShareSheet(
    chatId: String,
    chatTitle: String,
    msgs: List<Msg>,
    onDismiss: () -> Unit,
) {
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val api = koinInject<LunarisApi>()
    val reduceMotion = LocalReduceMotion.current

    val shareable = remember(msgs) {
        msgs.filter { (it.role == "user" || it.role == "assistant") && it.content.text.isNotBlank() }
    }

    var manageView by remember { mutableStateOf(false) }
    var showOptions by remember { mutableStateOf(false) }
    var title by remember(chatId, chatTitle) { mutableStateOf(chatTitle.ifBlank { tr("分享的对话") }) }
    var anonymous by remember { mutableStateOf(true) }
    var expiresDays by remember { mutableStateOf<Int?>(null) }

    val selectedIds = remember(chatId, shareable.size) {
        mutableStateMapOf<String, Boolean>().apply { shareable.forEach { put(it.id, true) } }
    }
    val overrides = remember(chatId) { mutableStateMapOf<String, ShareRedact.Override>() }
    fun textOf(m: Msg) = overrides[m.id]?.text ?: m.content.text

    var redacting by remember { mutableStateOf(false) }
    var redactedApplied by remember { mutableStateOf(false) }
    var redactFindings by remember { mutableStateOf<List<RedactFinding>>(emptyList()) }
    var rulesOnly by remember { mutableStateOf(false) }
    var redactNotice by remember { mutableStateOf<String?>(null) }

    var creating by remember { mutableStateOf(false) }
    var created by remember { mutableStateOf<ChatShareItem?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var editingMsg by remember { mutableStateOf<Msg?>(null) }

    var shares by remember(chatId) { mutableStateOf<List<ChatShareItem>>(emptyList()) }
    var loadingShares by remember(chatId) { mutableStateOf(false) }
    var deletingId by remember { mutableStateOf<String?>(null) }
    var pending by remember { mutableStateOf<PendingDelete?>(null) }
    ConfirmDelete(pending) { pending = null }

    fun loadShares() {
        scope.launch {
            loadingShares = true
            runCatching { api.listChatShares(chatId) }
                .onSuccess { shares = it }
                .onFailure { Toast.makeText(context, it.userMessage(), Toast.LENGTH_SHORT).show() }
            loadingShares = false
        }
    }

    LaunchedEffect(manageView, chatId) {
        if (manageView) loadShares()
    }

    fun currentSelectedItems(): List<ShareMsgItem> =
        shareable.filter { selectedIds[it.id] == true }.map { m ->
            ShareMsgItem(
                id = m.id,
                role = m.role,
                text = textOf(m),
                model = m.model.orEmpty(),
            )
        }

    fun selectedTexts() = shareable.filter { selectedIds[it.id] == true }.associate { it.id to it.content.text }
    /** 选中的每一条都已脱敏；之后再选中别的消息，或又改了文字，就不再算 */
    val fullyRedacted = redactedApplied && ShareRedact.allClean(selectedTexts(), overrides)
    val pendingCount = if (redactedApplied) ShareRedact.untouched(selectedTexts(), overrides).size else 0

    fun runAiRedact(after: String? = null) {
        val todo = ShareRedact.toRedact(selectedTexts(), overrides)
        val items = currentSelectedItems().filter { it.id in todo }
        if (items.isEmpty() || redacting) return
        val partial = redactedApplied && items.size < selectedIds.count { it.value }
        redactNotice = null
        val titleBefore = title // 标题多半取自第一句话，和消息一起脱敏
        val sentItems = items + listOf(ShareMsgItem(id = "share-title", role = "user", text = titleBefore.trim())).filter { it.text.isNotEmpty() }
        scope.launch {
            redacting = true
            error = null
            runCatching { api.redactChatShare(chatId, RedactReq(items = sentItems)) }
                .onSuccess { res ->
                    val sent = items.associate { it.id to it.text }
                    res.items.forEach { r ->
                        val m = shareable.firstOrNull { it.id == r.id }
                        // 等待期间用户又改过的那条不覆盖
                        if (m != null && textOf(m) == sent[m.id]) overrides[m.id] = ShareRedact.Override(r.text, r.text)
                    }
                    res.items.firstOrNull { it.id == "share-title" }?.let { if (title == titleBefore) title = it.text }
                    val done = res.items.count { it.id != "share-title" }
                    redactedApplied = true
                    rulesOnly = res.method == "rules" || (partial && rulesOnly)
                    redactFindings = ((if (partial) redactFindings else emptyList()) + res.findings).groupBy { it.category }.map { (k, v) -> RedactFinding(k, v.sumOf { it.count }) }
                    redactNotice = after
                    if (done < items.size) error = tr("一次最多脱敏 {0} 条，请少选一些", done)
                }
                .onFailure { error = it.userMessage() }
            redacting = false
        }
    }

    fun restoreOriginals() {
        overrides.clear()
        redactedApplied = false
        redactFindings = emptyList()
        rulesOnly = false
        redactNotice = null
    }

    fun runCreateShare() {
        val items = currentSelectedItems()
        if (items.isEmpty() || creating) return
        if (pendingCount > 0) { // 用过脱敏之后又选中了别的消息：先处理，让用户看过结果再发布
            runAiRedact(after = tr("后来选中的 {0} 条刚才还没有脱敏。请检查结果，再点一次生成", pendingCount))
            return
        }
        redactNotice = null
        val redacted = fullyRedacted
        scope.launch {
            creating = true
            error = null
            runCatching {
                api.createChatShare(
                    chatId,
                    CreateShareReq(
                        title = title.trim().ifBlank { chatTitle.ifBlank { tr("分享的对话") } },
                        items = items,
                        redacted = redacted,
                        anonymous = anonymous,
                        expiresInDays = expiresDays,
                    ),
                )
            }.onSuccess { item ->
                created = item
                copyToClipboard(context, tr("分享链接"), api.shareFullUrl(item.path), tr("已生成并复制链接"))
            }.onFailure { error = it.userMessage() }
            creating = false
        }
    }

    val selectedCount = shareable.count { selectedIds[it.id] == true }
    val allSelected = shareable.isNotEmpty() && selectedCount == shareable.size
    val optionsSummary = (if (anonymous) tr("匿名") else tr("实名")) + " · " + when (expiresDays) {
        7 -> tr("7 天")
        30 -> tr("30 天")
        else -> tr("永久")
    }

    LunarisSheet(onDismiss) {
        Column(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s4),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            // 极简单行顶栏：标题 + 右侧轻量入口（已分享 / 返回）
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                if (manageView) {
                    Row(
                        Modifier
                            .clip(CircleShape)
                            .pressable { manageView = false }
                            .padding(end = 8.dp, top = 4.dp, bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Icon(Icons.AutoMirrored.Outlined.ArrowBack, tr("返回"), Modifier.size(18.dp), tint = c.text)
                        Text(tr("已分享链接"), style = MaterialTheme.typography.titleMedium, color = c.text)
                    }
                } else {
                    Text(tr("分享对话"), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, color = c.text)
                    Text(
                        tr("已分享"),
                        style = MaterialTheme.typography.labelLarge,
                        color = c.text2,
                        maxLines = 1,
                        softWrap = false,
                        modifier = Modifier
                            .clip(CircleShape)
                            .pressable { manageView = true }
                            .padding(horizontal = 10.dp, vertical = 6.dp),
                    )
                }
            }

            AnimatedContent(
                targetState = when {
                    manageView -> "manage"
                    created != null -> "done"
                    else -> "create"
                },
                transitionSpec = {
                    val d = if (reduceMotion) 0 else 160
                    fadeIn(tween(d, easing = Motion.easeOut)) togetherWith fadeOut(tween((d * 0.7f).toInt()))
                },
                label = "shareSheetBody",
            ) { mode ->
                when (mode) {
                    "done" -> {
                        val item = created!!
                        val fullUrl = api.shareFullUrl(item.path)
                        Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Box(
                                    Modifier.size(26.dp).clip(CircleShape).background(c.ink),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(Icons.Outlined.Check, null, Modifier.size(15.dp), tint = c.onInk)
                                }
                                Column {
                                    Text(tr("分享链接已就绪"), style = MaterialTheme.typography.titleSmall, color = c.text)
                                    Text(
                                        tr("{0} 条消息", item.messageCount) + (if (item.redacted) tr(" · 已脱敏") else "") + tr(" · 已复制到剪贴板"),
                                        style = MaterialTheme.typography.labelSmall,
                                        color = c.text3,
                                    )
                                }
                            }
                            SelectionContainer {
                                Text(
                                    fullUrl,
                                    style = MaterialTheme.typography.bodySmall,
                                    color = c.text2,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(12.dp))
                                        .background(c.subtle)
                                        .padding(horizontal = 12.dp, vertical = 11.dp),
                                )
                            }
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                Box(
                                    Modifier
                                        .height(46.dp)
                                        .clip(CircleShape)
                                        .background(c.subtle)
                                        .pressable { copyToClipboard(context, tr("分享链接"), fullUrl, tr("已复制链接")) }
                                        .padding(horizontal = 16.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                        Icon(Icons.Outlined.ContentCopy, null, Modifier.size(16.dp), tint = c.text)
                                        Text(tr("复制"), style = MaterialTheme.typography.labelLarge, color = c.text, maxLines = 1, softWrap = false)
                                    }
                                }
                                Box(
                                    Modifier
                                        .height(46.dp)
                                        .clip(CircleShape)
                                        .background(c.subtle)
                                        .pressable { runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(fullUrl))) } }
                                        .padding(horizontal = 16.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Icon(Icons.AutoMirrored.Outlined.OpenInNew, tr("打开预览"), Modifier.size(17.dp), tint = c.text)
                                }
                                Box(
                                    Modifier
                                        .weight(1f)
                                        .height(46.dp)
                                        .clip(CircleShape)
                                        .background(c.ink)
                                        .pressable { sharePlainText(context, item.title, "${item.title}\n$fullUrl") },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                        Icon(Icons.Outlined.Share, null, Modifier.size(17.dp), tint = c.onInk)
                                        Text(tr("发送给好友"), style = MaterialTheme.typography.labelLarge, color = c.onInk, maxLines = 1, softWrap = false)
                                    }
                                }
                            }
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.Center) {
                                Text(
                                    tr("调整内容重新生成"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = c.text3,
                                    modifier = Modifier.clickable { created = null }.padding(vertical = 4.dp),
                                )
                            }
                        }
                    }

                    "manage" -> {
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .heightIn(min = 160.dp, max = 440.dp)
                                .verticalScroll(rememberScrollState()),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            if (loadingShares) {
                                Box(Modifier.fillMaxWidth().padding(vertical = 40.dp), contentAlignment = Alignment.Center) {
                                    CircularProgressIndicator(Modifier.size(22.dp), color = c.text2, strokeWidth = 2.dp)
                                }
                            } else if (shares.isEmpty()) {
                                Box(Modifier.fillMaxWidth().padding(vertical = 40.dp), contentAlignment = Alignment.Center) {
                                    Text(tr("还没有创建过分享链接"), style = MaterialTheme.typography.bodyMedium, color = c.text3)
                                }
                            } else {
                                shares.forEachIndexed { idx, item ->
                                    val fullUrl = api.shareFullUrl(item.path)
                                    if (idx > 0) HorizontalDivider(thickness = 0.5.dp, color = c.line)
                                    Row(
                                        Modifier.fillMaxWidth().padding(vertical = 12.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    ) {
                                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                            Text(item.title.ifBlank { tr("分享的对话") }, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                            Text(
                                                tr("{0} 条 · {1} 次查看", item.messageCount, item.viewCount) +
                                                    (if (item.redacted) tr(" · 已脱敏") else "") +
                                                    (if (item.expired) tr(" · 已过期") else ""),
                                                style = MaterialTheme.typography.labelSmall,
                                                color = c.text3,
                                                maxLines = 1,
                                            )
                                        }
                                        Icon(
                                            Icons.Outlined.ContentCopy, tr("复制链接"),
                                            Modifier.size(34.dp).clip(CircleShape).pressable { copyToClipboard(context, tr("分享链接"), fullUrl, tr("已复制链接")) }.padding(7.dp),
                                            tint = c.text2,
                                        )
                                        Icon(
                                            Icons.Outlined.Share, tr("分享"),
                                            Modifier.size(34.dp).clip(CircleShape).pressable { sharePlainText(context, item.title, "${item.title}\n$fullUrl") }.padding(7.dp),
                                            tint = c.text2,
                                        )
                                        Icon(
                                            Icons.Outlined.DeleteOutline, tr("撤销"),
                                            Modifier.size(34.dp).clip(CircleShape).pressable(enabled = deletingId != item.id) {
                                                pending = PendingDelete(tr("撤销「{0}」的分享链接？已经发出去的链接会立即失效，无法恢复。", item.title), tr("撤销")) {
                                                    scope.launch {
                                                        deletingId = item.id
                                                        runCatching { api.deleteChatShare(item.id) }
                                                            .onSuccess {
                                                                shares = shares.filterNot { it.id == item.id }
                                                                Toast.makeText(context, tr("已撤销链接"), Toast.LENGTH_SHORT).show()
                                                            }
                                                            .onFailure { Toast.makeText(context, it.userMessage(), Toast.LENGTH_SHORT).show() }
                                                        deletingId = null
                                                    }
                                                }
                                            }.padding(7.dp),
                                            tint = c.danger,
                                        )
                                    }
                                }
                            }
                        }
                    }

                    else -> {
                        // 主创建视图：紧凑工具条 → 轻盈消息列表 → 折叠设置行 → 固定底栏
                        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                            // 1. 单行工具条：左侧选数/全选，右侧一键 AI 脱敏
                            Row(
                                Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(
                                    tr("已选 {0}/{1}", selectedCount, shareable.size),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = c.text2,
                                    maxLines = 1,
                                    softWrap = false,
                                )
                                Text(
                                    if (allSelected) tr("清空") else tr("全选"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = c.text3,
                                    maxLines = 1,
                                    softWrap = false,
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .clickable {
                                            val target = !allSelected
                                            shareable.forEach { selectedIds[it.id] = target }
                                        }
                                        .padding(horizontal = 6.dp, vertical = 4.dp),
                                )
                                if (shareable.size > 6) {
                                    Text(
                                        tr("近3轮"),
                                        style = MaterialTheme.typography.labelMedium,
                                        color = c.text3,
                                        maxLines = 1,
                                        softWrap = false,
                                        modifier = Modifier
                                            .clip(CircleShape)
                                            .clickable {
                                                val keep = shareable.takeLast(6).map { it.id }.toSet()
                                                shareable.forEach { selectedIds[it.id] = it.id in keep }
                                            }
                                            .padding(horizontal = 6.dp, vertical = 4.dp),
                                    )
                                }
                                Spacer(Modifier.weight(1f))
                                // 轻量 AI 脱敏按钮（不抢主按钮风头）
                                Row(
                                    Modifier
                                        .clip(CircleShape)
                                        .background(if (fullyRedacted) c.accent.copy(alpha = 0.12f) else c.subtle)
                                        .pressable(enabled = !redacting && selectedCount > 0) { runAiRedact() }
                                        .padding(horizontal = 11.dp, vertical = 6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                                ) {
                                    if (redacting) {
                                        CircularProgressIndicator(Modifier.size(13.dp), color = c.text, strokeWidth = 1.8.dp)
                                        Text(tr("脱敏中…"), style = MaterialTheme.typography.labelMedium, color = c.text, maxLines = 1, softWrap = false)
                                    } else {
                                        Icon(Icons.Outlined.Shield, null, Modifier.size(14.dp), tint = if (fullyRedacted) c.accent else c.text2)
                                        Text(
                                            if (fullyRedacted) tr("已脱敏") else if (pendingCount > 0) tr("还有 {0} 条未脱敏", pendingCount) else tr("AI 脱敏"),
                                            style = MaterialTheme.typography.labelMedium,
                                            color = if (fullyRedacted) c.accent else c.text,
                                            maxLines = 1,
                                            softWrap = false,
                                        )
                                    }
                                }
                            }

                            // 脱敏结果轻提示条（仅在脱敏或编辑后出现）
                            AnimatedVisibility(
                                visible = redactedApplied || overrides.isNotEmpty(),
                                enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(150, easing = Motion.easeOut)) + fadeIn(tween(130)),
                                exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(120)) + fadeOut(tween(90)),
                            ) {
                                Row(
                                    Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(c.subtle)
                                        .padding(horizontal = 12.dp, vertical = 7.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    val summaryText = when {
                                        redactFindings.isNotEmpty() -> tr("已处理 ") + redactFindings.take(3).joinToString(tr("、")) { "${it.category}×${it.count}" }
                                        redactedApplied -> tr("未发现明显敏感信息")
                                        else -> tr("已手动修改分享内容")
                                    }
                                    Text(summaryText, Modifier.weight(1f), style = MaterialTheme.typography.labelSmall, color = c.text2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    Text(
                                        tr("恢复原文"),
                                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                                        color = c.text,
                                        maxLines = 1,
                                        softWrap = false,
                                        modifier = Modifier.clickable { restoreOriginals() },
                                    )
                                }
                            }

                            // 2. 扁平轻盈的消息列表（单一表面 + 细分割线，克制的中性勾选色）
                            Column(
                                Modifier
                                    .fillMaxWidth()
                                    .heightIn(max = 310.dp)
                                    .clip(RoundedCornerShape(16.dp))
                                    .background(c.subtle.copy(alpha = 0.55f))
                                    .verticalScroll(rememberScrollState()),
                            ) {
                                shareable.forEachIndexed { idx, m ->
                                    val checked = selectedIds[m.id] == true
                                    val shownText = textOf(m)
                                    val clean = ShareRedact.state(m.content.text, overrides[m.id]) == ShareRedact.State.Clean
                                    if (idx > 0) HorizontalDivider(Modifier.padding(start = 44.dp), thickness = 0.5.dp, color = c.line)
                                    Row(
                                        Modifier
                                            .fillMaxWidth()
                                            .clickable { selectedIds[m.id] = !checked }
                                            .padding(horizontal = 12.dp, vertical = 11.dp)
                                            .alpha(if (checked) 1f else 0.45f),
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                        verticalAlignment = Alignment.Top,
                                    ) {
                                        Box(
                                            Modifier
                                                .padding(top = 2.dp)
                                                .size(20.dp)
                                                .clip(CircleShape)
                                                .background(if (checked) c.ink else Color.Transparent)
                                                .border(1.25.dp, if (checked) c.ink else c.text3, CircleShape),
                                            contentAlignment = Alignment.Center,
                                        ) {
                                            if (checked) Icon(Icons.Outlined.Check, null, Modifier.size(13.dp), tint = c.onInk)
                                        }
                                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                Text(
                                                    if (m.role == "user") tr("你") else "AI",
                                                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                                    color = c.text,
                                                )
                                                if (shownText.trim() != m.content.text.trim()) {
                                                    Text(if (clean) tr("已脱敏") else tr("已修改"), style = MaterialTheme.typography.labelSmall, color = c.accent)
                                                }
                                                Spacer(Modifier.weight(1f))
                                                if (checked) {
                                                    Icon(
                                                        Icons.Outlined.Edit,
                                                        contentDescription = tr("编辑"),
                                                        modifier = Modifier
                                                            .size(16.dp)
                                                            .clickable { editingMsg = m },
                                                        tint = c.text3,
                                                    )
                                                }
                                            }
                                            Text(
                                                shownText.trim(),
                                                style = MaterialTheme.typography.bodySmall.copy(lineHeight = 19.sp),
                                                color = c.text2,
                                                maxLines = 2,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
                                    }
                                }
                            }

                            // 3. 折叠式「更多设置」单行（默认收起，保持页面呼吸感）
                            Column(Modifier.fillMaxWidth()) {
                                Row(
                                    Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .clickable { showOptions = !showOptions }
                                        .padding(horizontal = 4.dp, vertical = 6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Text(tr("更多设置"), style = MaterialTheme.typography.labelLarge, color = c.text2)
                                    Spacer(Modifier.weight(1f))
                                    Text(optionsSummary, style = MaterialTheme.typography.labelMedium, color = c.text3, maxLines = 1)
                                    Spacer(Modifier.width(4.dp))
                                    Icon(if (showOptions) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore, null, Modifier.size(18.dp), tint = c.text3)
                                }
                                AnimatedVisibility(
                                    visible = showOptions,
                                    enter = if (reduceMotion) fadeIn(tween(80)) else expandVertically(tween(170, easing = Motion.easeOut)) + fadeIn(tween(150)),
                                    exit = if (reduceMotion) fadeOut(tween(60)) else shrinkVertically(tween(130)) + fadeOut(tween(90)),
                                ) {
                                    Column(Modifier.padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                        Field(title, { title = it }, tr("分享标题"), Modifier.fillMaxWidth())
                                        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                                            Text(tr("匿名分享"), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, color = c.text)
                                            Switch(
                                                checked = anonymous,
                                                onCheckedChange = { anonymous = it },
                                                colors = SwitchDefaults.colors(checkedTrackColor = c.ink, checkedThumbColor = c.onInk),
                                            )
                                        }
                                        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            Text(tr("有效期"), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, color = c.text)
                                            listOf(null to tr("永久"), 7 to tr("7 天"), 30 to tr("30 天")).forEach { (days, label) ->
                                                val on = expiresDays == days
                                                Text(
                                                    label,
                                                    style = MaterialTheme.typography.labelMedium,
                                                    color = if (on) c.onInk else c.text2,
                                                    maxLines = 1,
                                                    softWrap = false,
                                                    modifier = Modifier
                                                        .clip(CircleShape)
                                                        .background(if (on) c.ink else c.subtle)
                                                        .clickable { expiresDays = days }
                                                        .padding(horizontal = 12.dp, vertical = 6.dp),
                                                )
                                            }
                                        }
                                    }
                                }
                            }

                            if (rulesOnly) Text(tr("只处理了密钥、邮箱、手机号等固定格式；人名、公司和地址请自己检查"), style = MaterialTheme.typography.bodySmall, color = c.warning)
                            redactNotice?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = c.text) }
                            error?.let {
                                Text(it, style = MaterialTheme.typography.bodySmall, color = c.danger)
                            }

                            // 4. 干净底栏：轻量 Markdown 按钮（永不换行）+ 唯一主按钮「生成分享链接」
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
                                Row(
                                    Modifier
                                        .height(48.dp)
                                        .clip(CircleShape)
                                        .background(c.subtle)
                                        .pressable(enabled = selectedCount > 0) {
                                            val md = buildShareMarkdown(title.trim().ifBlank { chatTitle }, currentSelectedItems())
                                            copyToClipboard(context, "Markdown", md, tr("已复制 Markdown"))
                                        }
                                        .padding(horizontal = 16.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                                ) {
                                    Icon(Icons.Outlined.ContentCopy, null, Modifier.size(16.dp), tint = if (selectedCount > 0) c.text else c.text3)
                                    Text("Markdown", style = MaterialTheme.typography.labelLarge, color = if (selectedCount > 0) c.text else c.text3, maxLines = 1, softWrap = false)
                                }
                                Box(
                                    Modifier
                                        .weight(1f)
                                        .height(48.dp)
                                        .clip(CircleShape)
                                        .background(if (selectedCount > 0) c.ink else c.subtle)
                                        .pressable(enabled = selectedCount > 0 && !creating && !redacting) { runCreateShare() },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    if (creating) {
                                        CircularProgressIndicator(Modifier.size(18.dp), color = c.onInk, strokeWidth = 2.dp)
                                    } else {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            Icon(Icons.Outlined.Link, null, Modifier.size(18.dp), tint = if (selectedCount > 0) c.onInk else c.text3)
                                            Text(tr("生成分享链接"), style = MaterialTheme.typography.labelLarge, color = if (selectedCount > 0) c.onInk else c.text3, maxLines = 1, softWrap = false)
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
            Spacer(Modifier.height(Space.s1))
        }
    }

    editingMsg?.let { m ->
        var draft by remember(m.id) { mutableStateOf(textOf(m)) }
        AlertDialog(
            onDismissRequest = { editingMsg = null },
            title = { Text(tr("编辑此条内容")) },
            text = { Field(draft, { draft = it }, "", Modifier.fillMaxWidth().heightIn(max = 260.dp), singleLine = false) },
            confirmButton = {
                TextButton(
                    onClick = {
                        overrides[m.id] = ShareRedact.Override(draft, overrides[m.id]?.clean)
                        editingMsg = null
                    },
                    enabled = draft.isNotBlank(),
                ) { Text(tr("完成"), color = c.text) }
            },
            dismissButton = { TextButton(onClick = { editingMsg = null }) { Text(tr("取消"), color = c.text2) } },
            containerColor = c.surface,
            shape = RoundedCornerShape(24.dp),
        )
    }
}
