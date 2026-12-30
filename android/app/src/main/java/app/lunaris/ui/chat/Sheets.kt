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
    var pickingModel by remember { mutableStateOf(cur == null || efforts.isEmpty()) }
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
        if (models.none { it.featured }) models.groupBy { it.vendorLabel.ifBlank { tr("其它") } }.values.forEach { g -> g.take(2).forEach { picked.putIfAbsent(it.id, it) } }
        picked.values.take(12).toList()
    }
    val commonImages = remember(imageModels, imageModel, recentImages) {
        val byId = imageModels.associateBy { it.id }
        val picked = LinkedHashMap<String, app.lunaris.net.MediaModel>()
        byId[imageModel]?.let { picked[it.id] = it }
        recentImages.mapNotNull { byId[it] }.forEach { picked.putIfAbsent(it.id, it) }
        imageModels.filter { it.featured }.forEach { picked.putIfAbsent(it.id, it) }
        if (picked.size < 3) imageModels.filter { !it.locked }.forEach { picked.putIfAbsent(it.id, it) }
        picked.values.take(5).toList()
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
            if (m.efforts.isNotEmpty()) pickingModel = false else onDismiss()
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

    LunarisSheet(onDismiss) {
        AnimatedContent(
            targetState = pickingModel || !canEffort,
            transitionSpec = {
                if (reduce) {
                    ContentTransform(
                        fadeIn(tween(100)),
                        fadeOut(tween(80)),
                        sizeTransform = SizeTransform(clip = true) { _, _ -> snap() },
                    )
                } else {
                    val ease = app.lunaris.ui.theme.Motion.easeOut
                    val fwd = targetState
                    val slideIn = slideInHorizontally(tween<IntOffset>(200, easing = ease)) { if (fwd) it / 8 else -it / 8 }
                    val slideOut = slideOutHorizontally(tween<IntOffset>(150, easing = ease)) { if (fwd) -it / 8 else it / 8 }
                    ContentTransform(
                        targetContentEnter = fadeIn(tween(170, easing = ease)) + slideIn,
                        initialContentExit = fadeOut(tween(120, easing = ease)) + slideOut,
                        sizeTransform = SizeTransform(clip = true) { _, _ -> tween(220, easing = ease) },
                    )
                }
            },
            label = "modelSheetView",
        ) { showList ->
            if (!showList && cur != null) {
                val activeEffort = cur.effectiveEffort(effort)
                val activeLabel = if (activeEffort == AUTO_EFFORT) tr("自动") else cur.effortName(activeEffort).let { n -> if (n == activeEffort) effortLabel(activeEffort) else n }
                Column(Modifier.fillMaxWidth()) {
                    Column(
                        Modifier.fillMaxWidth().padding(horizontal = Space.s6, vertical = Space.s2),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Text(activeLabel, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold, color = c.accent)
                        Spacer(Modifier.height(4.dp))
                        Row(
                            Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .clickable { pickingModel = true }
                                .padding(horizontal = 10.dp, vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            Text(cur.displayName, style = MaterialTheme.typography.bodyMedium, color = c.text2)
                            cur.promo?.badge?.takeIf { it.isNotBlank() }?.let { PromoBadge(it, compact = true) }
                            Icon(Icons.Outlined.ChevronRight, tr("切换模型"), Modifier.size(16.dp), tint = c.text3)
                        }
                    }
                    Spacer(Modifier.height(Space.s2))
                    EffortSlider(cur, effort, onEffort)
                    if (activeEffort == AUTO_EFFORT) {
                        Text(
                            tr("按问题难度自动选择思考深度"),
                            style = MaterialTheme.typography.labelSmall,
                            color = c.text3,
                            modifier = Modifier.align(Alignment.CenterHorizontally).padding(top = Space.s1),
                        )
                    }
                    Row(Modifier.fillMaxWidth().padding(horizontal = Space.s6, vertical = Space.s3), horizontalArrangement = Arrangement.End) {
                        Pill(tr("完成"), onDismiss, selected = true)
                    }
                }
            } else {
                Column(Modifier.fillMaxWidth()) {
                    Row(Modifier.fillMaxWidth().padding(horizontal = Space.s4), verticalAlignment = Alignment.CenterVertically) {
                        if (canEffort) {
                            Row(
                                Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .clickable { pickingModel = false }
                                    .padding(horizontal = 6.dp, vertical = 6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Icon(Icons.Outlined.ChevronLeft, tr("返回思考强度"), Modifier.size(18.dp), tint = c.text2)
                                Text(tr("思考强度"), style = MaterialTheme.typography.labelLarge, color = c.text2)
                            }
                            Spacer(Modifier.weight(1f))
                            Text(tr("切换模型"), style = MaterialTheme.typography.labelLarge, color = c.text3, modifier = Modifier.padding(end = Space.s2))
                        } else {
                            SectionLabel(tr("选择模型"), Modifier.weight(1f))
                        }
                    }
                    if (models.isEmpty()) Text(if (locked.isEmpty()) tr("尚未配置模型，请联系管理员") else tr("当前账号还不能使用下面的模型"), color = c.text2, modifier = Modifier.padding(Space.s6))
                    if (models.size + imageModels.size > 8) {
                        Field(query, { query = it; batch = 30 }, tr("搜索模型"), Modifier.fillMaxWidth().padding(horizontal = Space.s4, vertical = Space.s2))
                    }
                    Column(Modifier.heightIn(max = 500.dp).verticalScroll(rememberScrollState())) {
                        if (searching) {
                            val q = query.trim()
                            val hit = models.filter { it.displayName.contains(q, true) || it.id.contains(q, true) || it.vendorLabel.contains(q, true) }
                            val hitImg = imageModels.filter { it.label.contains(q, true) || it.id.contains(q, true) || it.vendorLabel.contains(q, true) }
                            val hitLocked = locked.filter { it.displayName.contains(q, true) || it.id.contains(q, true) }
                            hit.forEach { ChatRow(it) }
                            if (hitImg.isNotEmpty()) { SectionLabel(tr("图像生成"), Modifier.padding(start = Space.s4, top = Space.s3)); hitImg.forEach { ImageRow(it) } }
                            hitLocked.forEach { LockedRow(it) }
                            if (hit.isEmpty() && hitImg.isEmpty() && hitLocked.isEmpty()) Text(tr("没有匹配的模型"), color = c.text3, modifier = Modifier.padding(Space.s6))
                        } else {
                            common.forEach { ChatRow(it) }
                            if (commonImages.isNotEmpty()) {
                                SectionLabel(tr("图像生成（对话里画图时使用）"), Modifier.padding(start = Space.s4, top = Space.s3))
                                commonImages.forEach { ImageRow(it) }
                            }
                            val moreChat = models.filter { m -> common.none { it.id == m.id } }
                            val moreImages = imageModels.filter { m -> commonImages.none { it.id == m.id } }
                            if (moreChat.isNotEmpty() || moreImages.isNotEmpty() || locked.isNotEmpty()) {
                                val rot by animateFloatAsState(if (expanded) 180f else 0f, tween(if (reduce) 0 else app.lunaris.ui.theme.Motion.durFast, easing = app.lunaris.ui.theme.Motion.easeOut), label = "moreChevron")
                                Row(
                                    Modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clickable { expanded = !expanded }.padding(horizontal = Space.s6, vertical = Space.s3),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Text(tr("更多模型"), style = MaterialTheme.typography.titleMedium, color = c.text2, modifier = Modifier.weight(1f))
                                    Icon(Icons.Outlined.ExpandMore, if (expanded) tr("收起") else tr("展开"), Modifier.graphicsLayer { rotationZ = rot }, tint = c.text3)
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
                                            SectionLabel(label, Modifier.padding(start = Space.s4, top = Space.s2))
                                            for (m in list) { if (shown >= batch) break; ChatRow(m); shown++ }
                                        }
                                        if (shown < moreChat.size) TextButton({ batch += 30 }, Modifier.padding(horizontal = Space.s4)) { Text(tr("显示更多（还有 {0} 个）", moreChat.size - shown), color = c.accent) }
                                        if (moreImages.isNotEmpty()) { SectionLabel(tr("更多图像模型"), Modifier.padding(start = Space.s4, top = Space.s2)); moreImages.forEach { ImageRow(it) } }
                                        locked.forEach { LockedRow(it) }
                                    }
                                }
                            }
                        }
                    }
                    Row(Modifier.fillMaxWidth().padding(horizontal = Space.s6, vertical = Space.s3), horizontalArrangement = Arrangement.End) {
                        Pill(tr("完成"), onDismiss, selected = true)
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
        Modifier.fillMaxWidth().clickable(enabled = !locked, onClick = onClick).padding(horizontal = Space.s6, vertical = Space.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    title,
                    style = MaterialTheme.typography.titleMedium,
                    color = if (locked) c.text3 else c.text,
                    maxLines = 1,
                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (!badge.isNullOrBlank()) PromoBadge(badge, compact = true)
            }
            if (!subtitle.isNullOrEmpty()) Text(subtitle, style = MaterialTheme.typography.labelSmall, color = c.text3)
        }
        if (locked) Icon(Icons.Outlined.Lock, tr("未解锁"), Modifier.size(18.dp), tint = c.text3)
        else if (selected) Icon(Icons.Outlined.Check, tr("当前"), tint = c.accent)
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
                @Suppress("DEPRECATION")
                settings.allowFileAccessFromFileURLs = false
                @Suppress("DEPRECATION")
                settings.allowUniversalAccessFromFileURLs = false
                settings.blockNetworkLoads = true
                settings.setGeolocationEnabled(false)
                webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                }
                webChromeClient = object : android.webkit.WebChromeClient() {
                    override fun onPermissionRequest(request: android.webkit.PermissionRequest) { request.deny() }
                    override fun onJsAlert(view: WebView?, url: String?, message: String?, result: android.webkit.JsResult?): Boolean { result?.cancel(); return true }
                    override fun onJsConfirm(view: WebView?, url: String?, message: String?, result: android.webkit.JsResult?): Boolean { result?.cancel(); return true }
                    override fun onJsPrompt(view: WebView?, url: String?, message: String?, defaultValue: String?, result: android.webkit.JsPromptResult?): Boolean { result?.cancel(); return true }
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

/** 胶囊式思考强度滑块：1:1 跟手连续拖拽 + 过档触感反馈 + 松手平滑吸档。 */
@Composable
private fun EffortSlider(model: ModelInfo?, effort: String, onEffort: (String) -> Unit) {
    val c = LunarisTheme.colors
    model ?: return
    val stops = (if (AUTO_EFFORT_SUPPORTED) listOf(AUTO_EFFORT) else emptyList()) + model.efforts
    if (stops.size < 2) return
    val haptic = LocalHapticFeedback.current
    val hapticsOn = app.lunaris.ui.components.LocalHaptics.current
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    fun label(e: String) = if (e == AUTO_EFFORT) tr("自动") else model.effortName(e).let { n -> if (n == e) effortLabel(e) else n }
    val selected = stops.indexOf(model.effectiveEffort(effort)).coerceAtLeast(0)

    // 用 rememberUpdatedState 避免把 selected 放进 pointerInput key 导致拖过一档就中断手势
    val curSelected by rememberUpdatedState(selected)
    val curOnEffort by rememberUpdatedState(onEffort)
    val curHapticsOn by rememberUpdatedState(hapticsOn)
    var dragRatio by remember(stops) { mutableStateOf<Float?>(null) }

    val targetRatio = dragRatio ?: (selected.toFloat() / (stops.size - 1).toFloat())
    val animatedRatio by animateFloatAsState(
        targetValue = targetRatio,
        animationSpec = tween(if (reduce || dragRatio != null) 0 else 150, easing = app.lunaris.ui.theme.Motion.easeOut),
        label = "effortRatio",
    )
    val ratio = dragRatio ?: animatedRatio

    Column(Modifier.padding(horizontal = Space.s6, vertical = Space.s1)) {
        val trackH = 38.dp
        val thumbSize = 30.dp
        val inset = 4.dp
        val density = LocalDensity.current

        BoxWithConstraints(
            Modifier
                .fillMaxWidth()
                .height(trackH)
                .clip(CircleShape)
                .background(c.text.copy(alpha = 0.09f))
                .pointerInput(stops) {
                    val half = with(density) { (trackH / 2).toPx() }
                    fun ratioOf(x: Float): Float {
                        val usable = (size.width - half * 2f).coerceAtLeast(1f)
                        return ((x - half) / usable).coerceIn(0f, 1f)
                    }
                    fun commitRatio(r: Float) {
                        val idx = (r * (stops.size - 1)).roundToInt().coerceIn(0, stops.lastIndex)
                        if (idx != curSelected) {
                            if (curHapticsOn) haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            curOnEffort(stops[idx])
                        }
                    }
                    detectTapGestures { offset ->
                        commitRatio(ratioOf(offset.x))
                    }
                }
                .pointerInput(stops) {
                    val half = with(density) { (trackH / 2).toPx() }
                    fun ratioOf(x: Float): Float {
                        val usable = (size.width - half * 2f).coerceAtLeast(1f)
                        return ((x - half) / usable).coerceIn(0f, 1f)
                    }
                    fun commitRatio(r: Float) {
                        val idx = (r * (stops.size - 1)).roundToInt().coerceIn(0, stops.lastIndex)
                        if (idx != curSelected) {
                            if (curHapticsOn) haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            curOnEffort(stops[idx])
                        }
                    }
                    detectHorizontalDragGestures(
                        onDragStart = { offset ->
                            val r = ratioOf(offset.x)
                            dragRatio = r
                            commitRatio(r)
                        },
                        onDragEnd = { dragRatio = null },
                        onDragCancel = { dragRatio = null },
                        onHorizontalDrag = { change, _ ->
                            change.consume()
                            val r = ratioOf(change.position.x)
                            dragRatio = r
                            commitRatio(r)
                        },
                    )
                },
        ) {
            val usableDp = (maxWidth - trackH).coerceAtLeast(0.dp)
            // 左侧强调色填充条
            Box(
                Modifier
                    .fillMaxHeight()
                    .width(trackH + usableDp * ratio)
                    .clip(CircleShape)
                    .background(c.accent),
            )
            // 轨道圆点刻度
            stops.forEachIndexed { i, _ ->
                if (i != selected) {
                    val st = i.toFloat() / (stops.size - 1).toFloat()
                    val dotX = (trackH / 2) + usableDp * st - 2.5.dp
                    Box(
                        Modifier
                            .offset(x = dotX, y = (trackH - 5.dp) / 2)
                            .size(5.dp)
                            .clip(CircleShape)
                            .background(if (st < ratio) Color.White.copy(alpha = 0.65f) else c.text3.copy(alpha = 0.45f)),
                    )
                }
            }
            // 纯白圆形滑块拇指
            Box(
                Modifier
                    .offset(x = inset + usableDp * ratio, y = inset)
                    .size(thumbSize)
                    .shadow(3.dp, CircleShape)
                    .clip(CircleShape)
                    .background(Color.White),
            )
        }

        Row(Modifier.fillMaxWidth().padding(top = Space.s1), horizontalArrangement = Arrangement.SpaceBetween) {
            stops.forEachIndexed { i, e ->
                Box(
                    Modifier
                        .defaultMinSize(minWidth = 36.dp, minHeight = 36.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .clickable {
                            if (i != selected && hapticsOn) haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onEffort(e)
                        }
                        .padding(horizontal = Space.s1),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        label(e),
                        style = MaterialTheme.typography.labelMedium,
                        fontWeight = if (i == selected) FontWeight.SemiBold else FontWeight.Normal,
                        color = if (i == selected) c.text else c.text3,
                    )
                }
            }
        }
    }
}
