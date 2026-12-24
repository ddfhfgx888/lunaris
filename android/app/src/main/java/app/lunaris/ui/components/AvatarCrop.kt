package app.lunaris.ui.components

import app.lunaris.i18n.tr
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Matrix
import android.graphics.Paint
import androidx.compose.foundation.Canvas as ComposeCanvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.clickable
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import kotlin.math.max

/** 手机照片常把方向写在 EXIF 里，解码时不会自动转正。 */
private fun upright(b: android.graphics.Bitmap, source: ByteArray): android.graphics.Bitmap {
    val o = runCatching {
        android.media.ExifInterface(java.io.ByteArrayInputStream(source)).getAttributeInt(android.media.ExifInterface.TAG_ORIENTATION, 1)
    }.getOrDefault(1)
    val m = android.graphics.Matrix()
    when (o) {
        2 -> m.setScale(-1f, 1f)
        3 -> m.setRotate(180f)
        4 -> m.setScale(1f, -1f)
        5 -> { m.setRotate(90f); m.postScale(-1f, 1f) }
        6 -> m.setRotate(90f)
        7 -> { m.setRotate(-90f); m.postScale(-1f, 1f) }
        8 -> m.setRotate(-90f)
        else -> return b
    }
    return android.graphics.Bitmap.createBitmap(b, 0, 0, b.width, b.height, m, true)
}

/**
 * 头像裁剪：拖动移动、双指缩放，圆形取景框里就是最终头像（输出 512×512 方形 JPEG，显示时再裁成圆）。
 * 图片解析失败时直接把原图交回去，不挡住上传。
 */
@Composable
fun AvatarCropDialog(source: ByteArray, onDone: (ByteArray) -> Unit, onCancel: () -> Unit) {
    val c = LunarisTheme.colors
    val bmp = remember(source) {
        runCatching {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(source, 0, source.size, bounds)
            // 太大的图先降采样，避免内存溢出
            var sample = 1
            while (max(bounds.outWidth, bounds.outHeight) / sample > 2400) sample *= 2
            BitmapFactory.decodeByteArray(source, 0, source.size, BitmapFactory.Options().apply { inSampleSize = sample })?.let { upright(it, source) }
        }.getOrNull()
    }
    if (bmp == null) {
        androidx.compose.runtime.LaunchedEffect(source) { onDone(source) }
        return
    }

    var box by remember { mutableStateOf(IntSize.Zero) }
    var scaleMul by remember { mutableFloatStateOf(1f) }
    var offset by remember { mutableStateOf(Offset.Zero) }
    val density = LocalDensity.current

    // 取景框为居中的正方形；基础缩放让图片刚好盖住取景框，用户只能放大、不能缩到露出空白
    val frame = minOf(box.width, box.height) * 0.86f
    val base = if (frame > 0f) max(frame / bmp.width, frame / bmp.height) else 1f
    fun clamp(o: Offset, s: Float): Offset {
        val halfW = (bmp.width * base * s - frame) / 2f
        val halfH = (bmp.height * base * s - frame) / 2f
        return Offset(o.x.coerceIn(-halfW.coerceAtLeast(0f), halfW.coerceAtLeast(0f)), o.y.coerceIn(-halfH.coerceAtLeast(0f), halfH.coerceAtLeast(0f)))
    }

    Dialog(onDismissRequest = onCancel, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        Column(Modifier.fillMaxSize().background(Color.Black).systemBarsPadding()) {
            Text(tr("调整头像"), Modifier.padding(Space.s6), style = MaterialTheme.typography.titleMedium, color = Color.White)
            Box(
                Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .clipToBounds()
                    .onSizeChanged { box = it }
                    .pointerInput(frame) {
                        detectTransformGestures { centroid, pan, zoom, _ ->
                            val oldScale = scaleMul
                            val s = (oldScale * zoom).coerceIn(1f, 6f)
                            val ratio = s / oldScale
                            val center = Offset(box.width / 2f, box.height / 2f)
                            val focus = centroid - center
                            val nextOffset = (offset - focus) * ratio + focus + pan
                            scaleMul = s
                            offset = clamp(nextOffset, s)
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                Image(
                    bmp.asImageBitmap(), null,
                    Modifier
                        .requiredSize(with(density) { (bmp.width * base).toDp() }, with(density) { (bmp.height * base).toDp() })
                        .graphicsLayer { scaleX = scaleMul; scaleY = scaleMul; translationX = offset.x; translationY = offset.y },
                )
                // 遮罩：取景框外压暗，框内透明，圆形描边
                ComposeCanvas(Modifier.fillMaxSize().graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }) {
                    val center = Offset(size.width / 2f, size.height / 2f)
                    drawRect(Color.Black.copy(alpha = 0.6f))
                    drawCircle(Color.Black, radius = frame / 2f, center = center, blendMode = BlendMode.Clear)
                    drawCircle(Color.White.copy(alpha = 0.9f), radius = frame / 2f, center = center, style = Stroke(1.5.dp.toPx()))
                }
            }
            Text(tr("拖动移动，双指缩放"), Modifier.fillMaxWidth().padding(vertical = Space.s2), color = Color.White.copy(alpha = 0.7f), style = MaterialTheme.typography.bodySmall, textAlign = androidx.compose.ui.text.style.TextAlign.Center)
            // Dialog 窗口里系统栏的间距拿不到，底部直接留出手势条 / 导航栏的高度
            Row(Modifier.fillMaxWidth().padding(start = Space.s4, end = Space.s4, top = Space.s4, bottom = 64.dp), horizontalArrangement = Arrangement.spacedBy(Space.s3)) {
                SecondaryButton(tr("取消"), onCancel, Modifier.weight(1f))
                // 黑底上主按钮用强调色，普通的深色主按钮在这里看不清
                Box(
                    Modifier.weight(1f).height(52.dp).clip(androidx.compose.foundation.shape.CircleShape).background(c.accent)
                        .clickable(enabled = frame > 0f) { onDone(renderCrop(bmp, base, scaleMul, offset, frame)) },
                    contentAlignment = Alignment.Center,
                ) { Text(tr("使用"), color = Color.White, style = MaterialTheme.typography.labelLarge) }
            }
        }
    }
}

/** 按取景框把图片画到 512×512 的方形里，输出 JPEG。 */
private fun renderCrop(bmp: Bitmap, base: Float, scaleMul: Float, offset: Offset, frame: Float): ByteArray {
    val out = 512
    val result = Bitmap.createBitmap(out, out, Bitmap.Config.ARGB_8888)
    val canvas = Canvas(result)
    canvas.drawColor(android.graphics.Color.WHITE)
    val k = out / frame                      // 取景框像素 → 输出像素
    val s = base * scaleMul * k              // 原图像素 → 输出像素
    val m = Matrix()
    m.postScale(s, s)
    // 原图中心先对到输出中心，再按用户的拖动偏移
    m.postTranslate(out / 2f - bmp.width * s / 2f + offset.x * k, out / 2f - bmp.height * s / 2f + offset.y * k)
    canvas.drawBitmap(bmp, m, Paint(Paint.FILTER_BITMAP_FLAG or Paint.ANTI_ALIAS_FLAG))
    val bos = java.io.ByteArrayOutputStream()
    result.compress(Bitmap.CompressFormat.JPEG, 90, bos)
    return bos.toByteArray()
}
