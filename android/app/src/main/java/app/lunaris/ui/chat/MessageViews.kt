package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.Psychology
import androidx.compose.material.icons.outlined.Build
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ChevronLeft
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Code
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.automirrored.outlined.VolumeUp
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.lunaris.data.Artifact
import app.lunaris.data.Artifacts
import app.lunaris.data.Segment
import app.lunaris.net.Citation
import app.lunaris.net.FileRef
import app.lunaris.net.Msg
import app.lunaris.net.Step
import app.lunaris.net.userMessage
import kotlinx.coroutines.launch
import app.lunaris.ui.components.ActionIcon
import app.lunaris.ui.components.LocalHaptics
import app.lunaris.ui.components.LocalReduceMotion
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.ThinkingIndicator
import app.lunaris.ui.components.ThinkingLabel
import app.lunaris.ui.components.ThinkingMark
import app.lunaris.ui.components.card
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.theme.Mono
import app.lunaris.ui.theme.Space
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.m3.markdownTypography
import androidx.compose.ui.unit.sp
import androidx.compose.ui.text.font.FontWeight

/** 版本切换 `‹ 2/3 ›`，扩大触控靶点至 44dp。 */
@Composable
fun VersionSwitcher(index: Int, count: Int, enabled: Boolean, onPrev: () -> Unit, onNext: () -> Unit) {
    val c = LunarisTheme.colors
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            Modifier.size(44.dp).pressable(enabled = enabled && index > 0, onClick = onPrev).clip(CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Icon(Icons.Outlined.ChevronLeft, tr("上一个版本"), Modifier.size(20.dp), tint = if (index > 0) c.text2 else c.text3)
        }
        Text("${index + 1}/$count", style = MaterialTheme.typography.labelSmall, color = c.text2)
        Box(
            Modifier.size(44.dp).pressable(enabled = enabled && index < count - 1, onClick = onNext).clip(CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Icon(Icons.Outlined.ChevronRight, tr("下一个版本"), Modifier.size(20.dp), tint = if (index < count - 1) c.text2 else c.text3)
        }
    }
}

@Composable
fun FileChips(files: List<FileRef>, modifier: Modifier = Modifier, onRemove: ((FileRef) -> Unit)? = null) {
    AttachmentPreviewRow(files = files, modifier = modifier, onRemove = onRemove)
}

/** 用户消息：右对齐的浅灰气泡（参照 ChatGPT / Claude）。长按复制、编辑。 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun UserMessage(
    m: Msg,
    versions: Pair<Int, Int>?,
    busy: Boolean,
    onSwitch: (Int) -> Unit,
    author: String? = null,
    canEdit: Boolean = true,
    onEdit: () -> Unit,
) {
    val c = LunarisTheme.colors
    val copy = rememberCopier()
    val haptic = LocalHapticFeedback.current
    val hapticsOn = LocalHaptics.current
    var menu by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(Space.s1)) {
        if (!author.isNullOrBlank()) Text(author, Modifier.padding(horizontal = Space.s1), style = MaterialTheme.typography.labelSmall, color = c.text3)
        m.content.files?.takeIf { it.isNotEmpty() }?.let { FileChips(it) }
        if (m.content.text.isNotEmpty()) {
            Box {
                Text(
                    m.content.text,
                    style = MaterialTheme.typography.bodyLarge,
                    color = c.text,
                    modifier = Modifier
                        .widthIn(max = 540.dp)
                        .clip(RoundedCornerShape(18.dp))
                        .background(c.bubble)
                        .combinedClickable(
                            indication = null,
                            interactionSource = remember { androidx.compose.foundation.interaction.MutableInteractionSource() },
                            onClick = {},
                            onLongClick = {
                                if (hapticsOn) haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                                menu = true
                            },
                            onLongClickLabel = tr("消息操作"),
                        )
                        .padding(horizontal = 14.dp, vertical = 9.dp),
                )
                DropdownMenu(menu, { menu = false }, containerColor = c.surface) {
                    DropdownMenuItem({ Text(tr("复制")) }, { copy(m.content.text); menu = false })
                    if (!busy && canEdit) DropdownMenuItem({ Text(tr("编辑")) }, { menu = false; onEdit() })
                }
            }
        }
        if (versions != null) VersionSwitcher(versions.first, versions.second, !busy, { onSwitch(-1) }, { onSwitch(1) })
    }
}

/** 助手消息：不加气泡，正文铺满，下方一排图标操作（参照 Claude / ChatGPT）。 */
@Composable
fun AssistantMessage(
    m: Msg,
    versions: Pair<Int, Int>?,
    busy: Boolean,
    activeArtifact: String?,
    onSwitch: (Int) -> Unit,
    onRegenerate: (() -> Unit)?,
    onOpenArtifact: (Artifact) -> Unit,
    onApprove: (String, Boolean) -> Unit,
    onSpeak: ((String) -> Unit)? = null,
    onRegenerateImage: ((app.lunaris.net.Generation) -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val copy = rememberCopier()
    val streaming = m.status == "streaming"
    val imageMedia = m.content.media?.filter { it.kind == "image" }.orEmpty()
    val hasMedia = imageMedia.isNotEmpty()
    val hasFiles = !m.content.files.isNullOrEmpty()
    val visibleSteps = m.content.steps?.filterNot { hasMedia && it.name == "generate_image" && it.error == null && !it.confirming }.orEmpty()
    val reasoningText = m.content.reasoning?.trim().orEmpty()
    val hasRunningStep = visibleSteps.any { it.running }
    val hasVisibleText = m.content.text.isNotBlank()
    val thinkingNow = streaming && !hasVisibleText && !hasRunningStep && !hasMedia && !hasFiles
    val rInfo = m.content.reasoningInfo
    Column(
        Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(Space.s2),
    ) {
        when {
            reasoningText.isNotEmpty() -> {
                Reasoning(reasoningText, thinkingNow, rInfo?.takeIf { i -> i.auto }?.effort)
            }
            thinkingNow -> {
                val lbl = if (rInfo?.used == true && rInfo.visibility == "none") {
                    tr("思考中（该模型不展示思考过程）")
                } else {
                    tr("思考中…")
                }
                ThinkingIndicator(label = lbl, size = 18.dp)
            }
            !streaming && rInfo?.used == true && (rInfo.visibility == "none" || rInfo.visibility == "encrypted") -> {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("·", color = c.text3, style = MaterialTheme.typography.bodySmall)
                    Text(
                        if (rInfo.visibility == "encrypted") tr("已进行思考（内容已加密，无法查看）")
                        else tr("已进行思考（该模型不展示思考过程）"),
                        color = c.text3,
                        style = MaterialTheme.typography.labelSmall,
                    )
                }
            }
        }
        visibleSteps.takeIf { it.isNotEmpty() }?.let { Steps(it, onApprove) }
        imageMedia.forEach { ref -> GenerationInline(ref.generationId, onRegenerate = onRegenerateImage) }
        val smooth = rememberSmoothText(m.content.text, streaming, m.status == "stopped" || m.status == "error")
        val segments = remember(smooth) { Artifacts.split(smooth) }
        // 整段正文可以长按选择文字复制（不再只有代码块能复制）
        androidx.compose.foundation.text.selection.SelectionContainer {
          Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
        for (seg in segments) {
            when (seg) {
                is Segment.Text -> if (seg.text.isNotBlank()) {
                    for ((code, part) in splitFences(seg.text)) {
                        if (part.isBlank()) continue
                        if (code) CodeBlock(part) else for (mp in splitMath(part)) when (mp) {
                            is MathPart.Block -> LatexBlock(mp.latex)
                            is MathPart.Text -> if (mp.text.isNotBlank()) for ((isTable, chunk) in splitTables(mp.text)) {
                                if (chunk.isBlank()) continue
                                if (isTable) TableBlock(replaceInlineMathToUnicode(chunk)) else MathMarkdown(content = chunk, typography = chatMarkdownTypography(), modifier = Modifier.fillMaxWidth())
                            }
                        }
                    }
                }
                is Segment.Art -> ArtifactCard(seg.artifact, seg.artifact.identifier == activeArtifact) { onOpenArtifact(seg.artifact) }
            }
        }
          }
        }
        m.content.files?.takeIf { it.isNotEmpty() }?.let { ExportedFilesColumn(it) }
        m.content.citations?.takeIf { it.isNotEmpty() }?.let { Sources(it) }
        if (m.status == "error") {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(Icons.Outlined.ErrorOutline, null, Modifier.size(16.dp), tint = c.danger)
                Text(tr("生成失败：{0}", m.content.error.orEmpty()), color = c.danger, style = MaterialTheme.typography.bodyMedium)
            }
        }
        if (m.status == "stopped") Text(tr("已停止"), color = c.text3, style = MaterialTheme.typography.labelSmall)
        // 只有生成图片的消息（没有文字）不显示复制 / 朗读 / 重新生成：失败重试在结果卡上
        val reduce = LocalReduceMotion.current
        var copied by remember { mutableStateOf(false) }
        LaunchedEffect(copied) { if (copied) { kotlinx.coroutines.delay(1400); copied = false } }
        AnimatedVisibility(
            visible = !streaming && !(m.content.text.isBlank() && !m.content.media.isNullOrEmpty()),
            enter = fadeIn(tween(if (reduce) 80 else 180, easing = Motion.easeOut)),
            exit = fadeOut(tween(if (reduce) 60 else 100)),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (versions != null) VersionSwitcher(versions.first, versions.second, !busy, { onSwitch(-1) }, { onSwitch(1) })
                Box(
                    Modifier
                        .size(44.dp)
                        .pressable { copy(m.content.text); copied = true }
                        .clip(CircleShape)
                        .semantics { contentDescription = if (copied) tr("已复制") else tr("复制") },
                    contentAlignment = Alignment.Center,
                ) {
                    AnimatedContent(
                        targetState = copied,
                        transitionSpec = {
                            if (reduce) fadeIn(tween(80)) togetherWith fadeOut(tween(60))
                            else (fadeIn(tween(140, easing = Motion.easeOut)) + scaleIn(tween(140, easing = Motion.easeOut), initialScale = 0.85f)) togetherWith
                                (fadeOut(tween(90)) + scaleOut(tween(90), targetScale = 0.85f))
                        },
                        label = "copyCheck",
                    ) { isCopied ->
                        Icon(
                            if (isCopied) Icons.Outlined.Check else Icons.Outlined.ContentCopy,
                            null,
                            Modifier.size(19.dp),
                            tint = if (isCopied) c.success else c.text2,
                        )
                    }
                }
                if (onSpeak != null && m.content.text.isNotBlank()) ActionIcon(Icons.AutoMirrored.Outlined.VolumeUp, tr("朗读")) { onSpeak(m.content.text) }
                if (!busy && onRegenerate != null) ActionIcon(Icons.Outlined.Refresh, tr("重新生成"), onRegenerate)
            }
        }
    }
}

@Composable
private fun Reasoning(text: String, thinking: Boolean, autoEffort: String? = null) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    var open by rememberSaveable { mutableStateOf(false) }
    val chevronRot by animateFloatAsState(
        targetValue = if (open) 180f else 0f,
        animationSpec = tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut),
        label = "reasoningChevron",
    )
    Column {
        Row(
            Modifier
                .defaultMinSize(minHeight = 44.dp)
                .pressable { open = !open }
                .clip(RoundedCornerShape(12.dp))
                .padding(horizontal = Space.s1, vertical = Space.s2),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (thinking) {
                ThinkingMark(size = 16.dp)
            } else {
                Icon(Icons.Outlined.Psychology, null, Modifier.size(16.dp), tint = c.text2)
            }
            ThinkingLabel(
                text = (if (thinking) tr("思考中…") else tr("思考过程")) + (autoEffort?.let { tr("（自动：{0}）", effortLabel(it)) } ?: ""),
                active = thinking,
                style = MaterialTheme.typography.labelMedium,
            )
            Icon(
                Icons.Outlined.ExpandMore,
                if (open) tr("收起") else tr("展开"),
                Modifier.size(18.dp).graphicsLayer { rotationZ = chevronRot },
                tint = c.text3,
            )
        }
        AnimatedVisibility(
            visible = open,
            enter = if (reduce) fadeIn(tween(120)) else expandVertically(tween(Motion.durNormal, easing = Motion.easeOut)) + fadeIn(tween(Motion.durFast, easing = Motion.easeOut)),
            exit = if (reduce) fadeOut(tween(100)) else shrinkVertically(tween(Motion.durFast, easing = Motion.easeOut)) + fadeOut(tween(Motion.durFast, easing = Motion.easeOut)),
        ) {
            Text(text, color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(start = 22.dp, top = Space.s1, bottom = Space.s1))
        }
    }
}

private val foundRe = Regex("找到 (\\d+) 条结果")

/** 步骤摘要：固定句式按界面语言显示；结构化数据是给模型看的，不原样显示。 */
internal fun stepSummary(s: String): String {
    foundRe.matchEntire(s)?.let { return tr("找到 {0} 条结果", it.groupValues[1]) }
    if (s == "没有找到结果") return tr("没有找到结果")
    return if (s.trimStart().let { it.startsWith("{") || it.startsWith("[") }) "" else s
}

/** 步骤里的报错是给模型看的中文原文，常见的几种按界面语言显示。 */
private fun stepError(e: String): String = when (e.trim()) {
    "用户拒绝了这次操作" -> tr("用户拒绝了这次操作")
    "用户拒绝了这次调用" -> tr("用户拒绝了这次调用")
    "已停止，没有执行" -> tr("已停止，没有执行")
    "已取消" -> tr("已取消")
    "已停止" -> tr("已停止")
    "请求超时，请稍后重试" -> tr("请求超时，请稍后重试")
    "网络连接失败，请稍后重试" -> tr("网络连接失败，请稍后重试")
    else -> e
}

private fun stepLabel(s: Step): String = when {
    s.name == "web_search" -> {
        val q = ((s.args as? kotlinx.serialization.json.JsonObject)?.get("query") as? kotlinx.serialization.json.JsonPrimitive)?.content.orEmpty()
        (if (s.auto) (if (s.running) tr("自动联网搜索") else tr("已自动联网搜索")) else if (s.running) tr("联网搜索") else tr("已联网搜索")) + (if (q.isNotBlank()) tr("：{0}", q) else "")
    }
    s.name == "web_fetch" -> tr("读取网页") + ((s.args as? kotlinx.serialization.json.JsonObject)?.get("url")?.let { (it as? kotlinx.serialization.json.JsonPrimitive)?.content }
        ?.let { u -> runCatching { java.net.URI(u).host }.getOrNull() }?.let { " · $it" } ?: "")
    s.name == "generate_image" -> tr("生成图片")
    s.name.startsWith("local__") -> (if (s.remote) tr("远程 · ") else tr("电脑 · ")) + when (s.name.removePrefix("local__")) {
        "fs_list" -> tr("列出文件"); "fs_read" -> tr("读取文件"); "fs_stat" -> tr("查看文件信息"); "fs_search" -> tr("搜索文件"); "sys_info" -> tr("系统信息")
        else -> s.name.removePrefix("local__")
    }
    s.name.startsWith("mcp__") -> s.name.removePrefix("mcp__").replace("__", " · ")
    s.name == "load_skill" -> tr("加载技能")
    s.name == "skill_list" -> tr("查看技能列表")
    s.name == "skill_install" -> tr("安装技能")
    s.name == "skill_toggle" -> tr("切换技能状态")
    s.name == "task_list" -> tr("查看定时任务")
    s.name == "task_create" -> tr("创建定时任务")
    s.name == "task_manage" -> tr("管理定时任务")
    s.name == "remote_list_devices" -> tr("查看远程主机")
    s.name == "remote_call" -> tr("调用远程主机")
    s.name == "memory_save" -> tr("保存记忆")
    else -> s.label ?: s.name
}

@Composable
private fun Steps(steps: List<Step>, onApprove: (String, Boolean) -> Unit) {
    val c = LunarisTheme.colors
    Column(
        Modifier
            .fillMaxWidth()
            .card(RoundedCornerShape(16.dp))
            .padding(Space.s3),
        verticalArrangement = Arrangement.spacedBy(Space.s2),
    ) {
        for (s in steps) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                when {
                    s.running && !s.confirming -> ThinkingMark(size = 15.dp)
                    s.error != null -> Icon(Icons.Outlined.ErrorOutline, null, Modifier.size(16.dp), tint = c.danger)
                    s.name == "web_search" || s.name == "web_fetch" -> Icon(Icons.Outlined.Language, null, Modifier.size(16.dp), tint = c.text2)
                    else -> Icon(Icons.Outlined.Build, null, Modifier.size(16.dp), tint = c.text2)
                }
                Column(Modifier.weight(1f)) {
                    Text(stepLabel(s), style = MaterialTheme.typography.labelMedium, color = c.text)
                    val detail = s.error?.let(::stepError) ?: stepSummary(s.summary)
                    if (detail.isNotEmpty()) {
                        Text(detail, style = MaterialTheme.typography.bodySmall, color = if (s.error != null) c.danger else c.text2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
            if (s.confirming) {
                Column(Modifier.fillMaxWidth().padding(start = 22.dp), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    Text(tr("需要你确认这次调用"), style = MaterialTheme.typography.bodySmall, color = c.warning)
                    s.args?.let { ConfirmArgs(argsText(it)) }
                    Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                        Pill(tr("允许"), { onApprove(s.id, true) }, selected = true)
                        Pill(tr("拒绝"), { onApprove(s.id, false) })
                    }
                }
            }
        }
    }
}

/** 等用户确认的内容必须能看全：超出高度时可以滚动，并明确说明下面还有。 */
@Composable
private fun ConfirmArgs(text: String) {
    val c = LunarisTheme.colors
    val scroll = rememberScrollState()
    Column(verticalArrangement = Arrangement.spacedBy(Space.s1)) {
        Text(
            text, fontFamily = Mono, style = MaterialTheme.typography.bodySmall, color = c.text2,
            modifier = Modifier.fillMaxWidth().heightIn(max = 220.dp).clip(RoundedCornerShape(10.dp)).background(c.subtle).verticalScroll(scroll).padding(Space.s2),
        )
        if (scroll.canScrollForward) Text(tr("内容没有显示完，请在上面的框里向下滑动查看"), style = MaterialTheme.typography.labelSmall, color = c.warning)
    }
}

/** 工具参数逐项列出，文字里的换行按原样显示；读不出结构时显示原文。 */
internal fun argsText(args: kotlinx.serialization.json.JsonElement): String {
    val o = args as? kotlinx.serialization.json.JsonObject ?: return (args as? kotlinx.serialization.json.JsonPrimitive)?.content ?: args.toString()
    return o.entries.joinToString("\n") { (k, v) -> "$k: " + ((v as? kotlinx.serialization.json.JsonPrimitive)?.content ?: v.toString()) }
}

@Composable
private fun ArtifactCard(a: Artifact, active: Boolean, onOpen: () -> Unit) {
    val c = LunarisTheme.colors
    Row(
        Modifier
            .fillMaxWidth()
            .card(RoundedCornerShape(16.dp))
            .clickable(onClick = onOpen)
            .padding(Space.s3),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Space.s3),
    ) {
        Box(Modifier.size(40.dp).clip(RoundedCornerShape(10.dp)).background(if (active) c.accent.copy(alpha = 0.16f) else c.subtle), contentAlignment = Alignment.Center) {
            Icon(Icons.Outlined.Code, null, Modifier.size(20.dp), tint = if (active) c.accent else c.text2)
        }
        Column(Modifier.weight(1f)) {
            Text(a.title, style = MaterialTheme.typography.labelLarge, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(if (a.partial) tr("生成中…") else a.type.uppercase(), style = MaterialTheme.typography.labelSmall, color = c.text3)
        }
    }
}

@Composable
private fun Sources(items: List<Citation>) {
    val c = LunarisTheme.colors
    val uri = LocalUriHandler.current
    Column(verticalArrangement = Arrangement.spacedBy(Space.s1)) {
        Text(tr("来源"), style = MaterialTheme.typography.labelSmall, color = c.text3)
        Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            for (s in items) {
                Column(
                    Modifier
                        .width(200.dp)
                        .card(RoundedCornerShape(16.dp))
                        .clickable { runCatching { uri.openUri(s.url) } }
                        .padding(Space.s3),
                ) {
                    Text("[${s.n}] ${s.title}", style = MaterialTheme.typography.labelMedium, color = c.text, maxLines = 2, overflow = TextOverflow.Ellipsis)
                    Text(hostOf(s.url), style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1)
                }
            }
        }
    }
}

private fun hostOf(url: String): String = runCatching { java.net.URI(url).host?.removePrefix("www.") }.getOrNull() ?: url


/** 把 ``` 围栏代码块从正文里拆出来（未闭合的围栏，流式输出中，按代码处理到末尾）。返回 (是否代码, 内容)。 */
internal fun splitFences(text: String): List<Pair<Boolean, String>> {
    val out = mutableListOf<Pair<Boolean, String>>()
    var rest = text
    while (true) {
        val open = Regex("(?m)^[ \t]*```[^\n]*\n").find(rest)
        if (open == null) { out += false to rest; break }
        out += false to rest.substring(0, open.range.first)
        val body = rest.substring(open.range.last + 1)
        val close = Regex("(?m)^[ \t]*```[ \t]*$").find(body)
        if (close == null) { out += true to body.trimEnd('\n'); break }
        out += true to body.substring(0, close.range.first).trimEnd('\n')
        rest = body.substring(close.range.last + 1)
    }
    return out
}

/** 把 Markdown 表格（表头行 + `---` 分隔行 + 数据行）从正文里拆出来，好在上面加一条带“复制”的头部栏。返回 (是否表格, 内容)。 */
internal fun splitTables(text: String): List<Pair<Boolean, String>> = splitTablesImpl(text)

/** 表格：头部栏（“表格”+ 复制）在上，表格本体在下，不压正文。 */
@Composable
private fun TableBlock(table: String) {
    val c = LunarisTheme.colors
    val copy = rememberCopier()
    Column(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().padding(start = Space.s1, end = Space.s1), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
            Text(tr("表格"), style = MaterialTheme.typography.labelSmall, color = c.text3)
            Row(
                Modifier.clip(RoundedCornerShape(10.dp)).clickable { copy(table) }.padding(horizontal = Space.s2, vertical = Space.s2),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(Icons.Outlined.ContentCopy, null, Modifier.size(16.dp), tint = c.text3)
                Text(tr("复制"), style = MaterialTheme.typography.labelMedium, color = c.text3)
            }
        }
        Markdown(content = table, typography = chatMarkdownTypography(), modifier = Modifier.fillMaxWidth())
    }
}

/** 代码块：等宽字体、可横向滚动。复制按钮放在代码上方的标题行里，不压在代码文字上；复制后弹“已复制”。 */
@Composable
private fun CodeBlock(code: String) {
    val c = LunarisTheme.colors
    val copy = rememberCopier()
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(c.subtle)) {
        Row(Modifier.fillMaxWidth().padding(start = Space.s3, end = Space.s1), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
            Text(tr("代码"), style = MaterialTheme.typography.labelSmall, color = c.text3)
            Row(
                Modifier.clip(RoundedCornerShape(10.dp)).clickable { copy(code) }.padding(horizontal = Space.s2, vertical = Space.s2),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Icon(Icons.Outlined.ContentCopy, null, Modifier.size(16.dp), tint = c.text3)
                Text(tr("复制"), style = MaterialTheme.typography.labelMedium, color = c.text3)
            }
        }
        Text(
            code, fontFamily = Mono, style = MaterialTheme.typography.bodySmall, color = c.text,
            modifier = Modifier.horizontalScroll(rememberScrollState()).padding(start = Space.s3, end = Space.s3, bottom = Space.s3),
        )
    }
}

/** 复制到剪贴板并在应用内弹“已复制”（有的手机系统不会自己提示）。 */
@Composable
internal fun rememberCopier(): (String) -> Unit {
    val clipboard = LocalClipboardManager.current
    val context = androidx.compose.ui.platform.LocalContext.current
    return remember(clipboard, context) {
        { text: String ->
            val ok = runCatching { clipboard.setText(AnnotatedString(text)) }.isSuccess
            android.widget.Toast.makeText(context, if (ok) tr("已复制") else tr("复制失败，请重试"), android.widget.Toast.LENGTH_SHORT).show()
        }
    }
}

/** 消息里的小标题：沿用正文字号，只做粗细和少量放大，和网页端一致（库默认的 H1 约 32sp、字重偏细，手机上明显过大）。 */
@Composable
private fun chatMarkdownTypography(): com.mikepenz.markdown.model.MarkdownTypography {
    val body = MaterialTheme.typography.bodyLarge
    fun h(size: Int) = body.copy(fontSize = size.sp, lineHeight = (size + 7).sp, fontWeight = FontWeight.SemiBold)
    return markdownTypography(h1 = h(19), h2 = h(17), h3 = h(16), h4 = h(15), h5 = h(15), h6 = h(15))
}

/** 对话里由画图工具生成的图片：取一次详情，进行中每 2 秒刷新，完成后按真实比例清晰显示，点开提供保存、分享、再生成与删除。 */
@Composable
fun GenerationInline(id: String, onRegenerate: ((app.lunaris.net.Generation) -> Unit)? = null) {
    val api: app.lunaris.net.LunarisApi = org.koin.compose.koinInject()
    val context = androidx.compose.ui.platform.LocalContext.current
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    var g by remember(id) { mutableStateOf<app.lunaris.net.Generation?>(null) }
    var open by remember(id) { mutableStateOf<app.lunaris.net.GenOutput?>(null) }
    var askDel by remember(id) { mutableStateOf(false) }
    var deleted by remember(id) { mutableStateOf(false) }
    LaunchedEffect(id) {
        while (true) {
            runCatching { api.generation(id) }
                .onSuccess { g = it }
                .onFailure { e ->
                    if (e is app.lunaris.net.ApiException && e.status == 404) { deleted = true; return@LaunchedEffect }
                }
            if (g?.running == false) break
            kotlinx.coroutines.delay(2000)
        }
    }
    if (deleted) {
        Text(tr("该生成作品已删除"), style = MaterialTheme.typography.bodySmall, color = LunarisTheme.colors.text3)
        return
    }
    val gen = g
    if (gen == null) {
        app.lunaris.ui.screens.GeneratingImageCanvas(label = tr("绘制中…"), subtitle = null, progress = 0)
    } else {
        app.lunaris.ui.screens.GenerationCard(gen.copy(prompt = ""), onOpen = { o -> open = o })
    }
    if (gen != null) {
        open?.let { o ->
            app.lunaris.ui.screens.ImagePreviewDialog(
                g = gen,
                initialOutput = o,
                onDismiss = { open = null },
                onRegenerate = onRegenerate?.let { fn -> { open = null; fn(gen) } },
                onDelete = { askDel = true },
            )
        }
        if (askDel) {
            val c = LunarisTheme.colors
            androidx.compose.material3.AlertDialog(
                onDismissRequest = { askDel = false },
                title = { Text(tr("删除这张图片？")) },
                text = { Text(if (gen.outputs.size > 1) tr("这次生成的 {0} 张会一起删除，无法恢复。", gen.outputs.size) else tr("删除后无法恢复。")) },
                confirmButton = {
                    androidx.compose.material3.TextButton({
                        askDel = false
                        scope.launch {
                            runCatching { api.deleteGeneration(gen.id) }
                                .onSuccess { open = null; deleted = true; android.widget.Toast.makeText(context, tr("已删除"), android.widget.Toast.LENGTH_SHORT).show() }
                                .onFailure { android.widget.Toast.makeText(context, it.userMessage(), android.widget.Toast.LENGTH_SHORT).show() }
                        }
                    }) { Text(tr("删除"), color = c.danger) }
                },
                dismissButton = { androidx.compose.material3.TextButton({ askDel = false }) { Text(tr("取消"), color = c.text) } },
                containerColor = c.surface,
            )
        }
    }
}
