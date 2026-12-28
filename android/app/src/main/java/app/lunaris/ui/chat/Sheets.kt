package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import android.annotation.SuppressLint
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.ContentTransform
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AttachFile
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ChevronLeft
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Extension
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import app.lunaris.ui.components.Field
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import kotlin.math.roundToInt
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import app.lunaris.data.Artifact
import app.lunaris.data.Artifacts
import app.lunaris.net.Connector
import app.lunaris.net.ModelInfo
import app.lunaris.net.AUTO_EFFORT
import app.lunaris.net.AUTO_EFFORT_SUPPORTED
import app.lunaris.ui.components.IconButton44
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.components.card
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Mono
import app.lunaris.ui.theme.Space
import com.mikepenz.markdown.m3.Markdown
import kotlinx.serialization.json.JsonArray

/** 底部 Sheet 的统一外观：白底、顶部大圆角。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LunarisSheet(onDismiss: () -> Unit, containerColor: Color? = null, content: @Composable () -> Unit) {
    val c = LunarisTheme.colors
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = containerColor ?: c.surface,
        contentColor = c.text,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp),
        scrimColor = Color.Black.copy(alpha = 0.35f),
    ) {
        Column(Modifier.navigationBarsPadding().imePadding().padding(bottom = Space.s4)) { content() }
    }
}

private val capabilityNames = mapOf("vision" to tr("识图"), "tools" to tr("工具"), "reasoning" to tr("推理"), "search" to tr("联网"))

/** 思考强度的中文名（与 Web 端一致）。 */
fun effortLabel(e: String): String = when (e) { "auto" -> tr("自动"); "none" -> tr("关闭"); "low" -> tr("低"); "medium" -> tr("中等"); "high" -> tr("高"); "max" -> tr("最大"); else -> e }

private val vendorOrder = listOf("Anthropic", "OpenAI", "Google", "DeepSeek", "Kimi / Moonshot", "MiniMax", tr("通义千问"), tr("智谱"), "xAI", tr("其它厂商"), tr("其它"))

/**
 * 模型选择器：默认只显示“常用”（当前 + 最近用过的 + 推荐；没有推荐时每个厂商取前 1~2 个，最多 12 个），
 * 然后是思考强度、图像生成（同样只显示常用的几个），最下面“更多模型”折叠入口，展开后按厂商分组、分批显示，锁定的放最底。
 * 模型多于 8 个时顶部有搜索框，输入后直接列出全部匹配项。
 */
@Composable
fun ModelSheet(
    models: List<ModelInfo>, current: String, effort: String, onPick: (String) -> Unit, onEffort: (String) -> Unit,
    locked: List<ModelInfo> = emptyList(), imageModels: List<app.lunaris.net.MediaModel> = emptyList(), imageModel: String = "",
    onImageModel: (String) -> Unit = {}, recent: List<String> = emptyList(), recentImages: List<String> = emptyList(), onDismiss: () -> Unit,
) {
    val c = LunarisTheme.colors
    val cur = models.firstOrNull { it.id == current }
    val efforts = cur?.efforts.orEmpty()
    var query by remember { mutableStateOf("") }
    var expanded by remember { mutableStateOf(false) }
    var batch by remember { mutableIntStateOf(30) }
    val searching = query.isNotBlank()

    val common = remember(models, current, recent) {
        val byId = models.associateBy { it.id }
        val picked = LinkedHashMap<String, ModelInfo>()
        byId[current]?.let { picked[it.id] = it }
        recent.mapNotNull { byId[it] }.forEach { picked.putIfAbsent(it.id, it) }
        models.filter { it.featured }.forEach { picked.putIfAbsent(it.id, it) }
        if (models.none { it.featured }) models.groupBy { it.vendorLabel.ifBlank { tr("其它") } }.values.forEach { g -> g.take(1).forEach { picked.putIfAbsent(it.id, it) } }
        picked.values.take(6).toList()
    }
    val commonImages = remember(imageModels, imageModel, recentImages) {
        val byId = imageModels.associateBy { it.id }
        val picked = LinkedHashMap<String, app.lunaris.net.MediaModel>()
        byId[imageModel]?.let { picked[it.id] = it }
        recentImages.mapNotNull { byId[it] }.forEach { picked.putIfAbsent(it.id, it) }
        imageModels.filter { it.featured }.forEach { picked.putIfAbsent(it.id, it) }
        if (picked.size < 2) imageModels.filter { !it.locked }.forEach { picked.putIfAbsent(it.id, it) }
        picked.values.take(3).toList()
    }

    @Composable
    fun ChatRow(m: ModelInfo) {
        val tags = m.capabilities.orEmpty().map { capabilityNames[it] ?: it }
        val ctx = if (m.contextWindow > 0) tr("{0}K 上下文", m.contextWindow / 1000) else null
        val hint = promoHint(m.promo)
        val line = (tags + listOfNotNull(ctx, hint)).joinToString(" · ")
        PickRow(
            title = m.displayName,
            subtitle = line.ifEmpty { null },
            selected = m.id == current,
            locked = false,
            badge = m.promo?.badge?.takeIf { it.isNotBlank() },
        ) {
            onPick(m.id)
            onDismiss()
        }
    }
    @Composable
    fun ImageRow(m: app.lunaris.net.MediaModel) =
        PickRow(m.label, if (m.locked) m.lockHint else tr("图片"), selected = m.id == imageModel, locked = m.locked) { onImageModel(m.id); onDismiss() }
    @Composable
    fun LockedRow(m: ModelInfo) = PickRow(
        m.displayName.ifBlank { m.id },
        m.lockReason?.takeIf { it.isNotBlank() } ?: app.lunaris.net.lockHintOf(m.needTier, m.needPlan),
        selected = false,
        locked = true,
    ) {}

    val canEffort = cur != null && efforts.isNotEmpty()
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current

    // 单层紧凑模型选择器（仿 Claude 移动端）：顶部内联紧凑思考档位分段条 + 精选常用模型列表，避免整屏占满或两级来回跳转
    LunarisSheet(onDismiss) {
        Column(Modifier.fillMaxWidth()) {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(tr("选择模型"), style = MaterialTheme.typography.titleMedium, color = c.text)
                if (cur != null) {
                    Text(
                        cur.displayName,
                        style = MaterialTheme.typography.labelSmall,
                        color = c.text3,
                        maxLines = 1,
                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                        modifier = Modifier.padding(start = 12.dp),
                    )
                }
            }
            if (canEffort && cur != null) {
                Spacer(Modifier.height(8.dp))
                EffortSlider(cur, effort, onEffort)
            }
            if (models.isEmpty()) Text(if (locked.isEmpty()) tr("尚未配置模型，请联系管理员") else tr("当前账号还不能使用下面的模型"), color = c.text2, modifier = Modifier.padding(horizontal = 18.dp, vertical = 14.dp))
            if (models.size + imageModels.size > 10) {
                Field(query, { query = it; batch = 30 }, tr("搜索模型"), Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp))
            } else {
                Spacer(Modifier.height(6.dp))
            }
            Column(Modifier.heightIn(max = 360.dp).verticalScroll(rememberScrollState())) {
                if (searching) {
                    val q = query.trim()
                    val hit = models.filter { it.displayName.contains(q, true) || it.id.contains(q, true) || it.vendorLabel.contains(q, true) }
                    val hitImg = imageModels.filter { it.label.contains(q, true) || it.id.contains(q, true) || it.vendorLabel.contains(q, true) }
                    val hitLocked = locked.filter { it.displayName.contains(q, true) || it.id.contains(q, true) }
                    hit.forEach { ChatRow(it) }
                    if (hitImg.isNotEmpty()) { SectionLabel(tr("图像生成"), Modifier.padding(start = 16.dp, top = 8.dp)); hitImg.forEach { ImageRow(it) } }
                    hitLocked.forEach { LockedRow(it) }
                    if (hit.isEmpty() && hitImg.isEmpty() && hitLocked.isEmpty()) Text(tr("没有匹配的模型"), color = c.text3, modifier = Modifier.padding(18.dp))
                } else {
                    common.forEach { ChatRow(it) }
                    val moreChat = models.filter { m -> common.none { it.id == m.id } }
                    val moreImages = imageModels.filter { m -> commonImages.none { it.id == m.id } }
                    if (moreChat.isNotEmpty() || commonImages.isNotEmpty() || moreImages.isNotEmpty() || locked.isNotEmpty()) {
                        val rot by animateFloatAsState(if (expanded) 180f else 0f, tween(if (reduce) 0 else app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut), label = "moreChevron")
                        Row(
                            Modifier.fillMaxWidth().defaultMinSize(minHeight = 42.dp).clickable { expanded = !expanded }.padding(horizontal = 18.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(tr("更多模型"), style = MaterialTheme.typography.labelLarge, color = c.text2, modifier = Modifier.weight(1f))
                            Icon(Icons.Outlined.ExpandMore, if (expanded) tr("收起") else tr("展开"), Modifier.size(18.dp).graphicsLayer { rotationZ = rot }, tint = c.text3)
                        }
                        AnimatedVisibility(
                            visible = expanded,
                            enter = if (reduce) fadeIn(tween(120)) else expandVertically(tween(app.lunaris.ui.theme.Motion.durNormal, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeIn(tween(app.lunaris.ui.theme.Motion.durFast)),
                            exit = if (reduce) fadeOut(tween(100)) else shrinkVertically(tween(app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut)) + fadeOut(tween(app.lunaris.ui.theme.Motion.durFast)),
                        ) {
                            Column {
                                val groups = moreChat.groupBy { tr(it.vendorLabel.ifBlank { "其它" }) }
                                    .toList().sortedBy { (k, _) -> vendorOrder.indexOf(k).let { if (it < 0) vendorOrder.size else it } }
                                var shown = 0
                                for ((label, list) in groups) {
                                    if (shown >= batch) break
                                    SectionLabel(label, Modifier.padding(start = 16.dp, top = 6.dp))
                                    for (m in list) { if (shown >= batch) break; ChatRow(m); shown++ }
                                }
                                if (shown < moreChat.size) TextButton({ batch += 30 }, Modifier.padding(horizontal = 14.dp)) { Text(tr("显示更多（还有 {0} 个）", moreChat.size - shown), color = c.accent) }
                                if (commonImages.isNotEmpty() || moreImages.isNotEmpty()) {
                                    SectionLabel(tr("图像生成（对话里画图时使用）"), Modifier.padding(start = 16.dp, top = 8.dp))
                                    (commonImages + moreImages).forEach { ImageRow(it) }
                                }
                                locked.forEach { LockedRow(it) }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun PickRow(
    title: String,
    subtitle: String?,
    selected: Boolean,
    locked: Boolean,
    badge: String? = null,
    onClick: () -> Unit,
) {
    val c = LunarisTheme.colors
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(enabled = !locked, onClick = onClick)
            .background(if (selected) c.accent.copy(alpha = 0.06f) else Color.Transparent)
            .padding(horizontal = 18.dp, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    title,
                    style = MaterialTheme.typography.bodyLarge,
                    fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal,
                    color = if (locked) c.text3 else c.text,
                    maxLines = 1,
                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (!badge.isNullOrBlank()) PromoBadge(badge, compact = true)
            }
            if (!subtitle.isNullOrEmpty()) Text(subtitle, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis)
        }
        if (locked) Icon(Icons.Outlined.Lock, tr("未解锁"), Modifier.size(16.dp), tint = c.text3)
        else if (selected) Icon(Icons.Outlined.Check, tr("当前"), Modifier.size(18.dp), tint = c.accent)
    }
}

/** Artifacts 底部 Sheet：预览 / 代码切换，带版本。HTML 与 SVG 在隔离的 WebView 中渲染。 */
@Composable
fun ArtifactSheet(versions: List<Artifact>, onShare: ((String, String) -> Unit)? = null, onDismiss: () -> Unit) {
    val c = LunarisTheme.colors
    var index by remember(versions.size) { mutableIntStateOf(versions.lastIndex) }
    val a = versions.getOrNull(index) ?: return
    val preview = Artifacts.previewDoc(a)
    var showCode by remember(a.identifier) { mutableStateOf(preview == null && a.type != "markdown") }
    val copy = rememberCopier()
    val sheetH = (LocalConfiguration.current.screenHeightDp * 0.65f).dp.coerceIn(320.dp, 560.dp)
    var sharing by remember { mutableStateOf(false) }
    var email by remember { mutableStateOf("") }

    LunarisSheet(onDismiss) {
        Row(Modifier.fillMaxWidth().padding(horizontal = Space.s4), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(a.title, style = MaterialTheme.typography.titleMedium, color = c.text, maxLines = 1)
                Text(a.type.uppercase() + if (a.partial) tr(" · 生成中") else "", style = MaterialTheme.typography.labelSmall, color = c.text3)
            }
            if (onShare != null) IconButton44(Icons.Outlined.Share, tr("分享给同事"), { sharing = true })
            IconButton44(Icons.Outlined.ContentCopy, tr("复制内容"), { copy(a.content) })
        }
        Row(
            Modifier.fillMaxWidth().padding(horizontal = Space.s4, vertical = Space.s2),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Space.s2),
        ) {
            if (preview != null || a.type == "markdown") {
                Pill(tr("预览"), { showCode = false }, selected = !showCode)
                Pill(tr("代码"), { showCode = true }, selected = showCode)
            }
            Box(Modifier.weight(1f))
            if (versions.size > 1) {
                VersionSwitcher(index, versions.size, true, { if (index > 0) index-- }, { if (index < versions.lastIndex) index++ })
            }
        }
        Box(
            Modifier
                .fillMaxWidth()
                .height(sheetH)
                .padding(horizontal = Space.s4)
                .clip(RoundedCornerShape(16.dp))
                .background(if (showCode) c.subtle else Color.Transparent),
        ) {
            when {
                showCode -> SelectionContainer {
                    Text(
                        a.content, fontFamily = Mono, style = MaterialTheme.typography.bodySmall, color = c.text,
                        modifier = Modifier.verticalScroll(rememberScrollState()).horizontalScroll(rememberScrollState()).padding(Space.s3),
                    )
                }
                preview != null -> SandboxedWebView(preview, sheetH)
                else -> Column(Modifier.verticalScroll(rememberScrollState()).padding(Space.s3)) { Markdown(a.content) }
            }
        }
    }
    if (sharing && onShare != null) ShareDialog(email, { email = it }, { sharing = false }) { sharing = false; onShare(a.identifier, email); email = "" }
}

@Composable
private fun ShareDialog(email: String, onEmail: (String) -> Unit, onDismiss: () -> Unit, onSend: () -> Unit) {
    val c = LunarisTheme.colors
    androidx.compose.material3.AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(tr("分享给同事")) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                Text(tr("对方需要是同一组织的成员，收到的是当前内容的只读快照。"), style = MaterialTheme.typography.bodySmall, color = c.text2)
                app.lunaris.ui.components.Field(email, onEmail, tr("对方的邮箱"), Modifier.fillMaxWidth())
            }
        },
        confirmButton = { androidx.compose.material3.TextButton(onSend, enabled = email.contains("@")) { Text(tr("分享"), color = c.accent) } },
        dismissButton = { androidx.compose.material3.TextButton(onDismiss) { Text(tr("取消"), color = c.text) } },
        containerColor = c.surface,
        shape = RoundedCornerShape(28.dp),
    )
}

/**
 * 预览 HTML：不允许访问文件与内容提供者，源为空（不与任何站点同源），阻止页面跳转。
 * 这是原生端唯一使用 WebView 的地方（见设计文档 3.2）。
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun SandboxedWebView(html: String, height: androidx.compose.ui.unit.Dp = 480.dp) {
    AndroidView(
        factory = { ctx ->
            WebView(ctx).apply {
                settings.javaScriptEnabled = true
                settings.domStorageEnabled = false
                settings.allowFileAccess = false
                settings.allowContentAccess = false
                settings.setGeolocationEnabled(false)
                webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                }
                setBackgroundColor(android.graphics.Color.WHITE)
            }
        },
        update = {
            if (it.tag != html) {
                it.tag = html
                it.loadDataWithBaseURL(null, html, "text/html", "utf-8", null)
            }
        },
        onRelease = { it.destroy() },
        modifier = Modifier.fillMaxWidth().height(height),
    )
}

/** 紧凑分段式思考强度选择器（替代原先 38dp 过粗滑块）。 */
@Composable
private fun EffortSlider(model: ModelInfo?, effort: String, onEffort: (String) -> Unit) {
    val c = LunarisTheme.colors
    model ?: return
    val stops = (if (AUTO_EFFORT_SUPPORTED) listOf(AUTO_EFFORT) else emptyList()) + model.efforts
    if (stops.size < 2) return
    val haptic = LocalHapticFeedback.current
    val hapticsOn = app.lunaris.ui.components.LocalHaptics.current
    fun label(e: String) = if (e == AUTO_EFFORT) tr("自动") else model.effortName(e).let { n -> if (n == e) effortLabel(e) else n }
    val selected = stops.indexOf(model.effectiveEffort(effort)).coerceAtLeast(0)

    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp)
            .clip(CircleShape)
            .background(c.subtle)
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        stops.forEachIndexed { i, e ->
            val on = i == selected
            Box(
                Modifier
                    .weight(1f)
                    .height(30.dp)
                    .clip(CircleShape)
                    .background(if (on) c.surface else Color.Transparent)
                    .clickable {
                        if (!on && hapticsOn) haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onEffort(e)
                    },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    label(e),
                    style = MaterialTheme.typography.labelSmall,
                    fontWeight = if (on) FontWeight.Medium else FontWeight.Normal,
                    color = if (on) c.accent else c.text2,
                    maxLines = 1,
                )
            }
        }
    }
}
