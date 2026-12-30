package app.lunaris.ui.screens

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import app.lunaris.net.LocalException
import app.lunaris.i18n.tr
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.graphics.BitmapFactory
import android.provider.MediaStore
import android.util.LruCache
import android.widget.Toast
import androidx.core.content.FileProvider
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Share
import java.io.File
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import app.lunaris.net.GenOutput
import app.lunaris.net.GenParams
import app.lunaris.net.GenReq
import app.lunaris.net.Generation
import app.lunaris.net.LunarisApi
import app.lunaris.net.MediaModel
import app.lunaris.net.userMessage
import app.lunaris.ui.LocalCurrencySymbol
import app.lunaris.ui.LocalPlan
import app.lunaris.ui.components.Field
import app.lunaris.ui.components.Pill
import app.lunaris.ui.components.PrimaryButton
import app.lunaris.ui.components.SectionLabel
import app.lunaris.ui.money
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.koin.compose.koinInject

private val mediaBitmapCache = LruCache<String, ImageBitmap>(24)

private fun parseRatioStr(s: String?): Float? {
    if (s.isNullOrBlank()) return null
    val m = Regex("""^\s*(\d+(?:\.\d+)?)\s*[:xX×/]\s*(\d+(?:\.\d+)?)\s*$""").find(s) ?: return null
    val w = m.groupValues[1].toFloatOrNull() ?: return null
    val h = m.groupValues[2].toFloatOrNull() ?: return null
    return if (w > 0f && h > 0f) w / h else null
}

/** 解析图片真实宽高比：优先服务端测得的像素宽高，其次解码后的位图比例，再回退到参数 size / aspectRatio，最后 1:1。 */
internal fun resolveAspectRatio(o: GenOutput? = null, params: GenParams? = null, naturalRatio: Float? = null): Float {
    if (o != null && o.width > 0 && o.height > 0) return o.width.toFloat() / o.height.toFloat()
    if (naturalRatio != null && naturalRatio.isFinite() && naturalRatio > 0f) return naturalRatio
    parseRatioStr(params?.size)?.let { return it }
    parseRatioStr(params?.aspectRatio)?.let { return it }
    return 1f
}

/** 对话内联画布尺寸（dp）：按真实宽高比做等面积 + 边界约束，既不强制 1:1 裁切，也不撑爆屏幕。 */
internal fun inlineFrameDp(
    ratio: Float,
    maxWidthDp: Float = 304f,
    maxHeightDp: Float = 320f,
    targetAreaDp: Float = 240f,
): Pair<Dp, Dp> {
    val r = ratio.takeIf { it.isFinite() && it > 0f }?.coerceIn(0.42f, 2.35f) ?: 1f
    var w = targetAreaDp * kotlin.math.sqrt(r)
    var h = targetAreaDp / kotlin.math.sqrt(r)
    if (w > maxWidthDp) { w = maxWidthDp; h = w / r }
    if (h > maxHeightDp) { h = maxHeightDp; w = h * r }
    return w.dp to h.dp
}

private fun decodeSharpBitmap(bytes: ByteArray, maxEdgePx: Int): ImageBitmap? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    val sw = bounds.outWidth
    val sh = bounds.outHeight
    var sample = 1
    if (sw > 0 && sh > 0 && maxEdgePx > 0) {
        val longEdge = maxOf(sw, sh)
        while (longEdge / (sample * 2) >= maxEdgePx) sample *= 2
    }
    val opts = BitmapFactory.Options().apply {
        inSampleSize = sample
        inPreferredConfig = android.graphics.Bitmap.Config.ARGB_8888
    }
    return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)?.asImageBitmap()
}

/**
 * 图库：只展示自己生成过的图片（生成在对话里进行，参数在“+”面板的“图片生成”里选）。
 * 两列网格；进行中显示进度，失败显示原因并可重试；点开看大图，可保存到相册或删除；长按任意一格可删除。
 */
@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
fun GalleryScreen(onBack: () -> Unit, onRegenerate: (Generation) -> Unit = {}) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val items = remember { mutableStateListOf<Generation>() }
    var viewing by remember { mutableStateOf<Pair<Generation, GenOutput>?>(null) }
    var deleting by remember { mutableStateOf<Generation?>(null) }
    var loaded by remember { mutableStateOf(false) }
    var filter by remember { mutableStateOf("all") }
    var next by remember { mutableStateOf<String?>(null) }
    var loadingMore by remember { mutableStateOf(false) }

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()
    fun upsert(g: Generation) {
        val i = items.indexOfFirst { it.id == g.id }
        if (i >= 0) items[i] = g else items.add(0, g)
    }
    fun delete(g: Generation) = scope.launch {
        runCatching { api.deleteGeneration(g.id) }
            .onSuccess { items.removeAll { it.id == g.id }; if (viewing?.first?.id == g.id) viewing = null; toast(tr("已删除")) }
            .onFailure { toast(it.userMessage()) }
    }

    LaunchedEffect(Unit) {
        runCatching { api.generations() }.onSuccess { items.clear(); items.addAll(it.data.filter { g -> g.kind == "image" }); next = it.nextCursor }.onFailure { toast(it.userMessage()) }
        loaded = true
    }
    val hasRunning = items.any { it.running }
    LaunchedEffect(hasRunning) {
        if (!hasRunning) return@LaunchedEffect
        while (true) {
            delay(2000)
            val running = items.filter { it.running }
            if (running.isEmpty()) break
            running.forEach { g -> runCatching { api.generation(g.id) }.onSuccess(::upsert) }
        }
    }

    // 每张输出一格；没有输出的（进行中 / 失败）占一格
    val shown = items.filter { g -> when (filter) { "done" -> g.status == "succeeded"; "failed" -> g.status == "failed" || g.status == "canceled"; else -> true } }
    val tiles = shown.flatMap { g -> if (g.status == "succeeded" && g.outputs.isNotEmpty()) g.outputs.map { g to it } else listOf(g to null) }
    val natRatios = remember { mutableStateMapOf<String, Float>() }

    Page(tr("图库"), onBack) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
            listOf("all" to tr("全部"), "done" to tr("已完成"), "failed" to tr("失败")).forEach { (k, label) -> Pill(label, { filter = k }, selected = filter == k) }
        }
        if (loaded && tiles.isEmpty()) {
            Text(tr("还没有图片。在对话里让模型画图，生成的图片会出现在这里。"), color = c.text2, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(Space.s2))
        }
        if (tiles.isNotEmpty()) {
            // 双列真实比例瀑布流：每张图按实际宽高比完整呈现，不再裁切成 1:1
            val left = mutableListOf<Pair<Generation, GenOutput?>>()
            val right = mutableListOf<Pair<Generation, GenOutput?>>()
            var lh = 0f
            var rh = 0f
            tiles.forEach { pair ->
                val (g, o) = pair
                val key = "${g.id}:${o?.idx ?: -1}"
                val r = resolveAspectRatio(o, g.params, natRatios[key]).coerceIn(0.48f, 2.15f)
                if (lh <= rh) { left += pair; lh += 1f / r } else { right += pair; rh += 1f / r }
            }
            @Composable
            fun TileCell(g: Generation, o: GenOutput?) {
                val key = "${g.id}:${o?.idx ?: -1}"
                val r = resolveAspectRatio(o, g.params, natRatios[key]).coerceIn(0.48f, 2.15f)
                val shape = RoundedCornerShape(14.dp)
                Box(
                    Modifier
                        .fillMaxWidth()
                        .aspectRatio(r)
                        .clip(shape)
                        .background(c.surface)
                        .border(0.75.dp, c.line, shape)
                        .combinedClickable(onClick = { if (o != null) viewing = g to o }, onLongClick = { deleting = g }),
                ) {
                    when {
                        o != null -> AuthImage(
                            path = o.thumbUrl ?: o.url,
                            modifier = Modifier.fillMaxSize(),
                            scale = ContentScale.Fit,
                            onBitmapSize = { bw, bh ->
                                if (bw > 0 && bh > 0) {
                                    val nr = bw.toFloat() / bh.toFloat()
                                    if (natRatios[key] == null) natRatios[key] = nr
                                }
                            },
                        )
                        g.running -> GeneratingImageCanvas(
                            label = if (g.status == "queued") tr("排队中…") else if (g.progress > 0) tr("绘制中 {0}%", g.progress) else tr("绘制中…"),
                            subtitle = g.modelName.ifBlank { g.model }.takeIf { it.isNotBlank() },
                            progress = g.progress,
                            fillContainer = true,
                        )
                        else -> Column(Modifier.fillMaxWidth().padding(Space.s3).align(Alignment.Center), verticalArrangement = Arrangement.spacedBy(Space.s1)) {
                            Text(if (g.status == "canceled") tr("已取消") else tr("生成失败"), color = if (g.status == "canceled") c.text2 else c.danger, style = MaterialTheme.typography.labelMedium)
                            if (g.prompt.isNotBlank()) Text(g.prompt, color = c.text3, style = MaterialTheme.typography.bodySmall, maxLines = 3, overflow = TextOverflow.Ellipsis)
                            Row {
                                TextButton({ scope.launch { runCatching { api.retryGeneration(g.id) }.onSuccess { r0 -> runCatching { api.generation(r0.id) }.onSuccess(::upsert) }.onFailure { toast(it.userMessage()) } } }) { Text(tr("重试"), color = c.accent) }
                                TextButton({ onRegenerate(g) }) { Text(tr("再生成"), color = c.text2) }
                                TextButton({ deleting = g }) { Text(tr("删除"), color = c.text2) }
                            }
                        }
                    }
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    left.forEach { (g, o) -> TileCell(g, o) }
                }
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
                    right.forEach { (g, o) -> TileCell(g, o) }
                }
            }
        }
        next?.let { cur ->
            TextButton({
                loadingMore = true
                scope.launch {
                    runCatching { api.generations(cur) }
                        .onSuccess { r -> items.addAll(r.data.filter { g -> g.kind == "image" && items.none { it.id == g.id } }); next = r.nextCursor }
                        .onFailure { toast(it.userMessage()) }
                    loadingMore = false
                }
            }, enabled = !loadingMore) { Text(if (loadingMore) tr("加载中…") else tr("加载更多"), color = c.accent) }
        }
        if (tiles.isNotEmpty()) Text(tr("长按图片可删除"), color = c.text3, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = Space.s2))
        Spacer(Modifier.height(Space.s4))
    }

    deleting?.let { g ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(tr("删除这张图片？")) },
            text = { Text(if (g.outputs.size > 1) tr("这次生成的 {0} 张会一起删除，无法恢复。", g.outputs.size) else tr("删除后无法恢复。")) },
            confirmButton = { TextButton({ deleting = null; delete(g) }) { Text(tr("删除"), color = c.danger) } },
            dismissButton = { TextButton({ deleting = null }) { Text(tr("取消"), color = c.text) } },
            containerColor = c.surface,
        )
    }

    viewing?.let { (g, o) ->
        ImagePreviewDialog(
            g = g,
            initialOutput = o,
            onDismiss = { viewing = null },
            onRegenerate = { viewing = null; onRegenerate(g) },
            onDelete = { deleting = g },
        )
    }
}

/** 统一的图片大图预览弹窗（对话内联与图库共用）：支持高清大图查看、多图切换、保存到相册、系统分享、同提示词再生成与删除。 */
@Composable
fun ImagePreviewDialog(
    g: Generation,
    initialOutput: GenOutput,
    onDismiss: () -> Unit,
    onRegenerate: (() -> Unit)? = null,
    onDelete: (() -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val screenH = LocalConfiguration.current.screenHeightDp.dp
    val maxImgH = (screenH * 0.54f).coerceIn(240.dp, 500.dp)
    var current by remember(g.id, initialOutput.idx) { mutableStateOf(initialOutput) }
    var busyAction by remember { mutableStateOf<String?>(null) }

    fun toast(t: String) = Toast.makeText(context, t, Toast.LENGTH_SHORT).show()

    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Column(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s4, vertical = Space.s3)
                .clip(RoundedCornerShape(22.dp))
                .background(c.surface)
                .border(0.75.dp, c.line, RoundedCornerShape(22.dp))
                .padding(Space.s4),
            verticalArrangement = Arrangement.spacedBy(Space.s3),
        ) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
                Column(Modifier.weight(1f)) {
                    Text(
                        g.modelName.ifBlank { g.model }.ifBlank { tr("图片预览") },
                        color = c.text,
                        style = MaterialTheme.typography.titleSmall,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (current.width > 0 && current.height > 0) {
                        Text("${current.width} × ${current.height}", color = c.text3, style = MaterialTheme.typography.labelSmall)
                    }
                }
                Box(
                    Modifier
                        .size(36.dp)
                        .clip(RoundedCornerShape(18.dp))
                        .background(c.subtle)
                        .clickable(onClick = onDismiss),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(Icons.Outlined.Close, tr("关闭"), Modifier.size(18.dp), tint = c.text2)
                }
            }
            Box(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 160.dp, max = maxImgH)
                    .clip(RoundedCornerShape(14.dp))
                    .background(c.card),
                contentAlignment = Alignment.Center,
            ) {
                AuthImage(
                    path = current.url,
                    modifier = Modifier.fillMaxWidth().heightIn(min = 160.dp, max = maxImgH),
                    scale = ContentScale.Fit,
                    maxEdgePx = 2400,
                )
            }
            if (g.outputs.size > 1) {
                Row(
                    Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(Space.s2),
                ) {
                    g.outputs.forEach { item ->
                        val r = resolveAspectRatio(item, g.params).coerceIn(0.55f, 1.9f)
                        val sel = item.idx == current.idx
                        Box(
                            Modifier
                                .height(52.dp)
                                .aspectRatio(r)
                                .clip(RoundedCornerShape(10.dp))
                                .border(if (sel) 2.dp else 0.75.dp, if (sel) c.accent else c.line, RoundedCornerShape(10.dp))
                                .clickable { current = item },
                        ) {
                            AuthImage(item.thumbUrl ?: item.url, Modifier.fillMaxSize(), ContentScale.Fit, maxEdgePx = 600)
                        }
                    }
                }
            }
            if (g.prompt.isNotBlank()) {
                Text(g.prompt, color = c.text2, style = MaterialTheme.typography.bodySmall, maxLines = 4, overflow = TextOverflow.Ellipsis)
            }
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(Space.s2),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                @Composable
                fun ActionChip(icon: androidx.compose.ui.graphics.vector.ImageVector, label: String, tint: androidx.compose.ui.graphics.Color = c.text, enabled: Boolean = true, onClick: () -> Unit) {
                    Row(
                        Modifier
                            .clip(RoundedCornerShape(12.dp))
                            .background(c.subtle)
                            .clickable(enabled = enabled, onClick = onClick)
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Icon(icon, null, Modifier.size(16.dp), tint = tint)
                        Text(label, color = tint, style = MaterialTheme.typography.labelMedium, maxLines = 1)
                    }
                }
                fun save() {
                    busyAction = "save"
                    scope.launch {
                        runCatching {
                            val bytes = withContext(Dispatchers.IO) { api.mediaBytes(current.url) }
                            withContext(Dispatchers.IO) {
                                saveToPictures(context, bytes, current.mime, "lunaris-${g.id.take(8)}-${current.idx}")
                            }
                        }.onSuccess { toast(tr("已保存到相册")) }.onFailure { toast(it.userMessage()) }
                        busyAction = null
                    }
                }
                val askWrite = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
                    if (ok) save() else toast(tr("没有存储权限，无法保存到相册"))
                }
                ActionChip(
                    Icons.Outlined.Download,
                    if (busyAction == "save") tr("保存中…") else tr("保存到相册"),
                    tint = c.accent,
                    enabled = busyAction == null,
                ) {
                    val perm = android.Manifest.permission.WRITE_EXTERNAL_STORAGE
                    if (android.os.Build.VERSION.SDK_INT <= 28 && context.checkSelfPermission(perm) != android.content.pm.PackageManager.PERMISSION_GRANTED) askWrite.launch(perm)
                    else save()
                }
                ActionChip(
                    Icons.Outlined.Share,
                    if (busyAction == "share") tr("准备中…") else tr("分享"),
                    enabled = busyAction == null,
                ) {
                    busyAction = "share"
                    scope.launch {
                        runCatching {
                            val bytes = withContext(Dispatchers.IO) { api.mediaBytes(current.url) }
                            val uri = withContext(Dispatchers.IO) {
                                writeShareImage(context, bytes, current.mime, "lunaris-${g.id.take(8)}-${current.idx}")
                            }
                            val intent = Intent(Intent.ACTION_SEND).apply {
                                type = current.mime.ifBlank { "image/png" }
                                putExtra(Intent.EXTRA_STREAM, uri)
                                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                            }
                            context.startActivity(Intent.createChooser(intent, tr("分享图片")))
                        }.onFailure { toast(it.userMessage()) }
                        busyAction = null
                    }
                }
                if (onRegenerate != null) {
                    ActionChip(Icons.Outlined.Refresh, tr("再生成"), enabled = busyAction == null, onClick = onRegenerate)
                }
                if (onDelete != null) {
                    ActionChip(Icons.Outlined.DeleteOutline, tr("删除"), tint = c.danger, enabled = busyAction == null, onClick = onDelete)
                }
            }
        }
    }
}

/** 生图进行中的月晕柔光画布（与 Web / 桌面端一致：按目标比例排布零跳变、双层柔光漂移 + 中央月相双星轨 + 底部细进度条）。 */
@Composable
fun GeneratingImageCanvas(
    label: String,
    subtitle: String? = null,
    progress: Int = 0,
    aspectRatio: Float = 1f,
    fillContainer: Boolean = false,
    onCancel: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val c = LunarisTheme.colors
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    val inf = androidx.compose.animation.core.rememberInfiniteTransition(label = "genVeil")
    val drift by inf.animateFloat(
        initialValue = 0f,
        targetValue = 1f,
        animationSpec = androidx.compose.animation.core.infiniteRepeatable(
            androidx.compose.animation.core.tween(6200, easing = androidx.compose.animation.core.FastOutSlowInEasing),
            androidx.compose.animation.core.RepeatMode.Reverse,
        ),
        label = "veilDrift",
    )
    val sweep by inf.animateFloat(
        initialValue = -0.5f,
        targetValue = 1.5f,
        animationSpec = androidx.compose.animation.core.infiniteRepeatable(
            androidx.compose.animation.core.tween(1900, easing = androidx.compose.animation.core.FastOutSlowInEasing),
            androidx.compose.animation.core.RepeatMode.Restart,
        ),
        label = "barSweep",
    )
    val shape = RoundedCornerShape(18.dp)
    @Composable
    fun CanvasContent(boxMod: Modifier) {
        Box(
            boxMod
                .clip(shape)
                .background(c.card)
                .then(if (fillContainer) Modifier else Modifier.border(1.dp, c.line, shape)),
        ) {
            androidx.compose.foundation.Canvas(Modifier.fillMaxSize()) {
                val w = size.width
                val h = size.height
                val r = maxOf(w, h)
                val d = if (reduce) 0.5f else drift
                val c1 = androidx.compose.ui.geometry.Offset(w * (0.34f + 0.32f * d), h * (0.36f + 0.28f * d))
                val c2 = androidx.compose.ui.geometry.Offset(w * (0.68f - 0.32f * d), h * (0.66f - 0.28f * d))
                drawCircle(
                    brush = androidx.compose.ui.graphics.Brush.radialGradient(
                        colors = listOf(c.accent.copy(alpha = 0.22f), androidx.compose.ui.graphics.Color.Transparent),
                        center = c1,
                        radius = r * 0.68f,
                    ),
                    radius = r * 0.68f,
                    center = c1,
                )
                drawCircle(
                    brush = androidx.compose.ui.graphics.Brush.radialGradient(
                        colors = listOf(c.text.copy(alpha = 0.08f), androidx.compose.ui.graphics.Color.Transparent),
                        center = c2,
                        radius = r * 0.62f,
                    ),
                    radius = r * 0.62f,
                    center = c2,
                )
            }
            Column(
                Modifier.align(Alignment.Center).padding(horizontal = Space.s4),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                app.lunaris.ui.components.ThinkingMark(size = 26.dp)
                app.lunaris.ui.components.ThinkingLabel(
                    text = label,
                    active = true,
                    style = MaterialTheme.typography.labelLarge.copy(fontSize = 14.sp),
                )
                if (!subtitle.isNullOrBlank()) {
                    Text(subtitle, color = c.text3, style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                if (onCancel != null) {
                    TextButton(onCancel) { Text(tr("取消"), color = c.text2, style = MaterialTheme.typography.labelMedium) }
                }
            }
            // 底部微光进度条
            Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(2.5.dp).background(c.line)) {
                androidx.compose.foundation.Canvas(Modifier.fillMaxSize()) {
                    if (progress > 0) {
                        val frac = progress.coerceIn(4, 100) / 100f
                        drawRect(color = c.accent, size = androidx.compose.ui.geometry.Size(size.width * frac, size.height))
                    } else if (!reduce) {
                        val segW = size.width * 0.48f
                        val startX = size.width * sweep - segW / 2f
                        drawRect(
                            brush = androidx.compose.ui.graphics.Brush.horizontalGradient(
                                colors = listOf(androidx.compose.ui.graphics.Color.Transparent, c.accent.copy(alpha = 0.85f), androidx.compose.ui.graphics.Color.Transparent),
                                startX = startX,
                                endX = startX + segW,
                            ),
                        )
                    }
                }
            }
        }
    }
    if (fillContainer) {
        CanvasContent(modifier.fillMaxSize())
    } else {
        BoxWithConstraints(modifier.fillMaxWidth()) {
            val capW = minOf(maxWidth.value, 304f)
            val (wDp, hDp) = inlineFrameDp(aspectRatio, maxWidthDp = capW, maxHeightDp = 320f, targetAreaDp = 240f)
            CanvasContent(Modifier.size(wDp, hDp))
        }
    }
}

/** 一条生成记录：进行中显示目标比例月晕柔光画布，失败显示原因与重试，成功按真实比例高清呈现原图（绝不强制 1:1 裁切）。 */
@Composable
fun GenerationCard(g: Generation, onOpen: (GenOutput) -> Unit, onRetry: (() -> Unit)? = null, onCancel: (() -> Unit)? = null) {
    val c = LunarisTheme.colors
    val inlineCompact = g.prompt.isBlank() && onCancel == null && onRetry == null
    val pendingRatio = resolveAspectRatio(params = g.params)
    if (inlineCompact && g.running) {
        val lbl = if (g.status == "queued") tr("排队中…") else if (g.progress > 0) tr("绘制中 {0}%", g.progress) else tr("绘制中…")
        GeneratingImageCanvas(
            label = lbl,
            subtitle = g.modelName.ifBlank { g.model }.takeIf { it.isNotBlank() },
            progress = g.progress,
            aspectRatio = pendingRatio,
        )
        return
    }
    if (inlineCompact && g.status == "succeeded" && g.outputs.size == 1) {
        val o = g.outputs.first()
        var natRatio by remember(o.url) { mutableStateOf<Float?>(null) }
        val r = resolveAspectRatio(o, g.params, natRatio)
        val shape = RoundedCornerShape(18.dp)
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            val capW = minOf(maxWidth.value, 316f)
            val (wDp, hDp) = inlineFrameDp(r, maxWidthDp = capW, maxHeightDp = 340f, targetAreaDp = 244f)
            Box(
                Modifier
                    .size(wDp, hDp)
                    .clip(shape)
                    .background(c.card)
                    .border(1.dp, c.line, shape)
                    .clickable { onOpen(o) },
            ) {
                AuthImage(
                    path = o.url,
                    modifier = Modifier.fillMaxSize(),
                    scale = ContentScale.Fit,
                    onBitmapSize = { bw, bh -> if (bw > 0 && bh > 0 && natRatio == null) natRatio = bw.toFloat() / bh.toFloat() },
                )
            }
        }
        return
    }
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(c.surface).padding(Space.s3), verticalArrangement = Arrangement.spacedBy(Space.s2)) {
        if (g.prompt.isNotBlank()) Text(g.prompt, color = c.text, style = MaterialTheme.typography.bodyMedium, maxLines = 2)
        when {
            g.running -> {
                val lbl = if (g.status == "queued") tr("排队中…") else if (g.progress > 0) tr("绘制中 {0}%", g.progress) else tr("绘制中…")
                GeneratingImageCanvas(
                    label = lbl,
                    subtitle = g.modelName.ifBlank { g.model }.takeIf { it.isNotBlank() },
                    progress = g.progress,
                    aspectRatio = pendingRatio,
                    onCancel = onCancel,
                )
            }
            g.status == "failed" || g.status == "canceled" -> Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Text(if (g.status == "canceled") tr("已取消") else friendlyGenError(g.error), Modifier.weight(1f), maxLines = 2, overflow = TextOverflow.Ellipsis, color = if (g.status == "canceled") c.text3 else c.danger, style = MaterialTheme.typography.bodySmall)
                if (onRetry != null) TextButton(onRetry) { Text(tr("重试"), color = c.accent) }
            }
            g.outputs.size == 1 -> {
                val o = g.outputs.first()
                var natRatio by remember(o.url) { mutableStateOf<Float?>(null) }
                val r = resolveAspectRatio(o, g.params, natRatio).coerceIn(0.45f, 2.25f)
                BoxWithConstraints(Modifier.fillMaxWidth()) {
                    val (wDp, hDp) = inlineFrameDp(r, maxWidthDp = maxWidth.value, maxHeightDp = 320f, targetAreaDp = 236f)
                    Box(Modifier.size(wDp, hDp).clip(RoundedCornerShape(12.dp)).background(c.card).clickable { onOpen(o) }) {
                        AuthImage(
                            path = o.url,
                            modifier = Modifier.fillMaxSize(),
                            scale = ContentScale.Fit,
                            onBitmapSize = { bw, bh -> if (bw > 0 && bh > 0 && natRatio == null) natRatio = bw.toFloat() / bh.toFloat() },
                        )
                    }
                }
            }
            else -> g.outputs.chunked(2).forEach { row ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s2)) {
                    row.forEach { o ->
                        var natRatio by remember(o.url) { mutableStateOf<Float?>(null) }
                        val r = resolveAspectRatio(o, g.params, natRatio).coerceIn(0.48f, 2.15f)
                        Box(Modifier.weight(1f).aspectRatio(r).clip(RoundedCornerShape(12.dp)).background(c.card).clickable { onOpen(o) }) {
                            AuthImage(
                                path = o.url,
                                modifier = Modifier.fillMaxSize(),
                                scale = ContentScale.Fit,
                                onBitmapSize = { bw, bh -> if (bw > 0 && bh > 0 && natRatio == null) natRatio = bw.toFloat() / bh.toFloat() },
                            )
                        }
                    }
                    if (row.size == 1 && g.outputs.size > 1) Spacer(Modifier.weight(1f))
                }
            }
        }
        if (!g.running && (g.modelName.isNotBlank() || g.model.isNotBlank())) Text(g.modelName.ifBlank { g.model }, color = c.text3, style = MaterialTheme.typography.labelSmall)
    }
}

/** 需要鉴权的图片：带令牌在 IO 线程下载、内存缓存并按高分辨率无模糊解码显示（输出地址要求 Authorization 头，不能直接交给图片库）。 */
@Composable
fun AuthImage(
    path: String,
    modifier: Modifier,
    scale: ContentScale,
    maxEdgePx: Int = 1800,
    onBitmapSize: ((Int, Int) -> Unit)? = null,
) {
    val api: LunarisApi = koinInject()
    val cacheKey = "$path@$maxEdgePx"
    val cached = remember(cacheKey) { mediaBitmapCache.get(cacheKey) }
    val bmp by produceState<Result<ImageBitmap>?>(cached?.let { Result.success(it) }, cacheKey) {
        if (value != null) return@produceState
        value = withContext(Dispatchers.IO) {
            runCatching {
                mediaBitmapCache.get(cacheKey)
                    ?: api.mediaBytes(path).let { b -> decodeSharpBitmap(b, maxEdgePx) ?: error(tr("无法解码")) }
                        .also { mediaBitmapCache.put(cacheKey, it) }
            }
        }
    }
    val b = bmp?.getOrNull()
    LaunchedEffect(b) {
        if (b != null) onBitmapSize?.invoke(b.width, b.height)
    }
    val reduce = app.lunaris.ui.components.LocalReduceMotion.current
    val alpha by animateFloatAsState(
        targetValue = if (b != null) 1f else 0f,
        animationSpec = tween(if (reduce || cached != null) 0 else 200, easing = app.lunaris.ui.theme.Motion.easeOut),
        label = "authImgFade",
    )
    if (b != null) {
        Image(b, null, modifier.graphicsLayer { this.alpha = alpha }, contentScale = scale)
    } else {
        Box(modifier.background(LunarisTheme.colors.card), contentAlignment = Alignment.Center) {
            if (bmp?.isFailure == true) Text(tr("无法加载"), color = LunarisTheme.colors.text3, style = MaterialTheme.typography.bodySmall)
        }
    }
}

private fun saveToPictures(context: Context, bytes: ByteArray, mime: String, name: String) {
    val values = ContentValues().apply {
        put(MediaStore.Images.Media.DISPLAY_NAME, name)
        put(MediaStore.Images.Media.MIME_TYPE, mime.ifBlank { "image/png" })
        if (android.os.Build.VERSION.SDK_INT >= 29) put(MediaStore.Images.Media.RELATIVE_PATH, "Pictures/Lunaris")
    }
    val cr = context.contentResolver
    val uri = runCatching { cr.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, values) }.getOrNull() ?: throw LocalException(tr("无法写入相册"))
    val ok = runCatching { cr.openOutputStream(uri)!!.use { it.write(bytes) } }.isSuccess
    if (!ok) { runCatching { cr.delete(uri, null, null) }; throw LocalException(tr("无法写入相册")) } // 不在相册里留下空图
}

private fun writeShareImage(context: Context, bytes: ByteArray, mime: String, name: String): android.net.Uri {
    val ext = when {
        mime.contains("jpeg") || mime.contains("jpg") -> "jpg"
        mime.contains("webp") -> "webp"
        mime.contains("gif") -> "gif"
        else -> "png"
    }
    val dir = File(context.cacheDir, "exports").apply { mkdirs() }
    val file = File(dir, "$name.$ext")
    file.writeBytes(bytes)
    return FileProvider.getUriForFile(context, "${context.packageName}.files", file)
}

/** 上游原文（“上游返回 404：{…}”）对用户没有意义，也不该露出，换成一句话；其它后端给的中文原因照常显示。 */
private fun friendlyGenError(e: String?): String = when {
    e.isNullOrBlank() -> tr("生成失败")
    e.startsWith("上游返回") || e.startsWith("Upstream returned") || e.contains("\"error\"") -> tr("生成失败：图片服务暂时不可用，请稍后重试")
    else -> e
}
