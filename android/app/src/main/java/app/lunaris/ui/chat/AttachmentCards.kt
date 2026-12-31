package app.lunaris.ui.chat

import android.graphics.BitmapFactory
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.AudioFile
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Code
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.FolderZip
import androidx.compose.material.icons.outlined.Inventory2
import androidx.compose.material.icons.outlined.VideoFile
import androidx.compose.material3.Icon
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.i18n.tr
import app.lunaris.net.FileRef
import app.lunaris.net.LunarisApi
import app.lunaris.ui.components.pressable
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Mono
import app.lunaris.ui.theme.Space
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.koin.compose.koinInject

enum class AttachmentKind {
    IMAGE, WORD, EXCEL, PPT, PDF, TEXT, CODE, ARCHIVE, AUDIO, VIDEO, APP, GENERIC
}

data class FileTypeVisual(
    val kind: AttachmentKind,
    val color: Color,
    val tint: Color,
    val badge: String,
    val letter: String? = null,
)

private val WORD_EXT = setOf("doc", "docx", "rtf", "odt", "wps")
private val EXCEL_EXT = setOf("xls", "xlsx", "csv", "tsv", "ods", "et")
private val PPT_EXT = setOf("ppt", "pptx", "key", "odp", "dps")
private val TEXT_EXT = setOf("txt", "md", "markdown", "log", "ini", "cfg", "env")
private val CODE_EXT = setOf(
    "js", "mjs", "cjs", "ts", "tsx", "jsx", "py", "go", "java", "kt", "kts",
    "rs", "c", "h", "cc", "cpp", "hpp", "cs", "php", "rb", "swift", "scala",
    "sh", "bash", "zsh", "ps1", "bat", "sql", "html", "htm", "css", "scss",
    "xml", "json", "yaml", "yml", "toml", "vue", "svelte", "dart",
)
private val ARCHIVE_EXT = setOf("zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst")
private val AUDIO_EXT = setOf("mp3", "wav", "m4a", "aac", "flac", "ogg", "opus", "wma")
private val VIDEO_EXT = setOf("mp4", "mov", "webm", "mkv", "avi", "wmv", "m4v", "flv")
private val APP_EXT = setOf("exe", "msi", "dmg", "pkg", "apk", "aab", "deb", "rpm", "appimage", "iso")
private val IMAGE_EXT = setOf("png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "heic", "heif", "ico")

fun fileExtensionOf(name: String): String {
    val clean = name.trim()
    val dot = clean.lastIndexOf('.')
    if (dot <= 0 || dot >= clean.length - 1) return ""
    return clean.substring(dot + 1).lowercase()
}

fun classifyAttachment(name: String, mime: String): FileTypeVisual {
    val ext = fileExtensionOf(name)
    val m = mime.lowercase()
    return when {
        (m.startsWith("image/") && m != "image/svg+xml") || ext in IMAGE_EXT ->
            FileTypeVisual(AttachmentKind.IMAGE, Color(0xFF0EA5E9), Color(0x180EA5E9), ext.uppercase().ifEmpty { "IMG" })
        ext in WORD_EXT || "wordprocessingml" in m || "msword" in m ->
            FileTypeVisual(AttachmentKind.WORD, Color(0xFF2B579A), Color(0x1A2B579A), ext.uppercase().ifEmpty { "DOCX" }, "W")
        ext in EXCEL_EXT || "spreadsheetml" in m || "ms-excel" in m || m == "text/csv" ->
            FileTypeVisual(AttachmentKind.EXCEL, Color(0xFF217346), Color(0x1A217346), ext.uppercase().ifEmpty { "XLSX" }, "X")
        ext in PPT_EXT || "presentationml" in m || "ms-powerpoint" in m ->
            FileTypeVisual(AttachmentKind.PPT, Color(0xFFD24726), Color(0x1AD24726), ext.uppercase().ifEmpty { "PPTX" }, "P")
        ext == "pdf" || m == "application/pdf" ->
            FileTypeVisual(AttachmentKind.PDF, Color(0xFFDC2626), Color(0x1ADC2626), "PDF", "PDF")
        ext in ARCHIVE_EXT || "zip" in m || "gzip" in m || "tar" in m || "7z" in m || "rar" in m ->
            FileTypeVisual(AttachmentKind.ARCHIVE, Color(0xFF7C3AED), Color(0x1A7C3AED), ext.uppercase().ifEmpty { "ZIP" })
        ext in AUDIO_EXT || m.startsWith("audio/") ->
            FileTypeVisual(AttachmentKind.AUDIO, Color(0xFF0D9488), Color(0x1A0D9488), ext.uppercase().ifEmpty { "AUDIO" })
        ext in VIDEO_EXT || m.startsWith("video/") ->
            FileTypeVisual(AttachmentKind.VIDEO, Color(0xFFE11D48), Color(0x1AE11D48), ext.uppercase().ifEmpty { "VIDEO" })
        ext in APP_EXT || "msdownload" in m || "android.package-archive" in m ->
            FileTypeVisual(AttachmentKind.APP, Color(0xFF475569), Color(0x1C475569), ext.uppercase().ifEmpty { "APP" })
        ext in CODE_EXT || "json" in m || "javascript" in m || "typescript" in m || "xml" in m || "yaml" in m ->
            FileTypeVisual(AttachmentKind.CODE, Color(0xFF4F46E5), Color(0x1A4F46E5), ext.uppercase().ifEmpty { "CODE" })
        ext in TEXT_EXT || m.startsWith("text/") ->
            FileTypeVisual(AttachmentKind.TEXT, Color(0xFF0284C7), Color(0x1A0284C7), ext.uppercase().ifEmpty { "TXT" })
        else ->
            FileTypeVisual(AttachmentKind.GENERIC, Color(0xFF64748B), Color(0x1864748B), ext.take(5).uppercase().ifEmpty { "FILE" })
    }
}

/** 附件本地缩略图 & 文本摘要缓存：上传时立即写入，实现 0 延迟预览；历史消息图片则按需鉴权下载缓存。 */
object AttachmentPreviewCache {
    private val thumbs = LruCache<String, ImageBitmap>(48)
    private val texts = LruCache<String, String>(48)

    fun putBytes(id: String, name: String, mime: String, bytes: ByteArray) {
        if (id.isBlank() || bytes.isEmpty()) return
        val v = classifyAttachment(name, mime)
        if (v.kind == AttachmentKind.IMAGE) {
            decodeThumb(bytes, 360)?.let { thumbs.put(id, it) }
        } else if ((v.kind == AttachmentKind.TEXT || v.kind == AttachmentKind.CODE) && bytes.size <= 512 * 1024) {
            runCatching {
                val s = bytes.decodeToString().trim().take(160)
                if (s.isNotBlank()) texts.put(id, s)
            }
        }
    }

    fun getThumb(id: String): ImageBitmap? = thumbs.get(id)
    fun putThumb(id: String, bmp: ImageBitmap) { thumbs.put(id, bmp) }
    fun getText(id: String): String? = texts.get(id)

    fun decodeThumb(bytes: ByteArray, maxEdgePx: Int): ImageBitmap? = runCatching {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        val longEdge = maxOf(bounds.outWidth, bounds.outHeight)
        var sample = 1
        while (longEdge > 0 && longEdge / sample > maxEdgePx) sample *= 2
        val opts = BitmapFactory.Options().apply { inSampleSize = sample }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)?.asImageBitmap()
    }.getOrNull()
}

@Composable
fun FileTypeBadgeGlyph(visual: FileTypeVisual, size: Dp) {
    val shape = RoundedCornerShape((size.value * 0.24f).dp)
    if (visual.letter != null) {
        val fs = if (visual.letter.length > 1) (size.value * 0.34f).sp else (size.value * 0.54f).sp
        Box(
            Modifier.size(size).clip(shape).background(visual.color),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = visual.letter,
                color = Color.White,
                style = TextStyle(
                    fontSize = fs,
                    lineHeight = fs,
                    fontWeight = FontWeight.Bold,
                    platformStyle = PlatformTextStyle(includeFontPadding = false),
                ),
                maxLines = 1,
                softWrap = false,
            )
        }
    } else {
        val icon = when (visual.kind) {
            AttachmentKind.TEXT -> Icons.Outlined.Description
            AttachmentKind.CODE -> Icons.Outlined.Code
            AttachmentKind.ARCHIVE -> Icons.Outlined.FolderZip
            AttachmentKind.AUDIO -> Icons.Outlined.AudioFile
            AttachmentKind.VIDEO -> Icons.Outlined.VideoFile
            AttachmentKind.APP -> Icons.Outlined.Inventory2
            else -> Icons.AutoMirrored.Outlined.InsertDriveFile
        }
        Box(
            Modifier.size(size).clip(shape).background(visual.color),
            contentAlignment = Alignment.Center,
        ) {
            Icon(icon, null, Modifier.size(size * 0.64f), tint = Color.White)
        }
    }
}

@Composable
fun AttachmentPreviewRow(
    files: List<FileRef>,
    modifier: Modifier = Modifier,
    onRemove: ((FileRef) -> Unit)? = null,
) {
    Row(
        modifier.horizontalScroll(rememberScrollState()),
        horizontalArrangement = Arrangement.spacedBy(Space.s2),
    ) {
        for (f in files) {
            AttachmentPreviewCard(f = f, onRemove = onRemove?.let { fn -> { fn(f) } })
        }
    }
}

private fun kindSubtitle(v: FileTypeVisual): String = when (v.kind) {
    AttachmentKind.WORD -> "Word · ${v.badge}"
    AttachmentKind.EXCEL -> "Excel · ${v.badge}"
    AttachmentKind.PPT -> "PowerPoint · ${v.badge}"
    AttachmentKind.PDF -> "PDF"
    else -> v.badge.ifBlank { "FILE" }
}

@Composable
fun AttachmentPreviewCard(
    f: FileRef,
    onRemove: (() -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val v = remember(f.name, f.mime) { classifyAttachment(f.name, f.mime) }
    val isImg = v.kind == AttachmentKind.IMAGE
    val cardH = 72.dp
    val cardW = if (isImg) 72.dp else 196.dp
    val shape = RoundedCornerShape(14.dp)

    var thumb by remember(f.id) { mutableStateOf(if (isImg) AttachmentPreviewCache.getThumb(f.id) else null) }
    val snippet = remember(f.id) { AttachmentPreviewCache.getText(f.id) }
    val subtitle = remember(snippet, v) {
        snippet?.replace(Regex("\\s+"), " ")?.trim()?.take(36)?.takeIf { it.isNotEmpty() } ?: kindSubtitle(v)
    }

    LaunchedEffect(f.id, isImg) {
        if (isImg && thumb == null && f.id.isNotBlank() && !f.id.startsWith("tmp")) {
            val loaded = withContext(Dispatchers.IO) {
                runCatching { api.projectFile(f.id) }.getOrNull()?.let { bytes ->
                    AttachmentPreviewCache.decodeThumb(bytes, 360)?.also { AttachmentPreviewCache.putThumb(f.id, it) }
                }
            }
            if (loaded != null) thumb = loaded
        }
    }

    Box(
        Modifier
            .width(cardW)
            .height(cardH)
            .clip(shape)
            .background(c.surface)
            .border(1.dp, c.line, shape)
    ) {
        if (isImg) {
            val bmp = thumb
            if (bmp != null) {
                Image(
                    bitmap = bmp,
                    contentDescription = f.name,
                    contentScale = ContentScale.Crop,
                    modifier = Modifier.fillMaxSize(),
                )
            } else {
                Box(Modifier.fillMaxSize().background(v.tint), contentAlignment = Alignment.Center) {
                    FileTypeBadgeGlyph(v, 26.dp)
                }
            }
        } else {
            Row(
                Modifier
                    .fillMaxSize()
                    .padding(start = 10.dp, end = if (onRemove != null) 28.dp else 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                // 单一精致圆角底纹徽标（避免双图标重复与厚重色块）
                Box(
                    Modifier
                        .size(42.dp)
                        .clip(RoundedCornerShape(11.dp))
                        .background(v.tint),
                    contentAlignment = Alignment.Center,
                ) {
                    FileTypeBadgeGlyph(v, 24.dp)
                }
                Column(
                    Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = f.name,
                        style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp, fontWeight = FontWeight.Medium),
                        color = c.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = subtitle,
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp),
                        color = c.text3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        if (onRemove != null) {
            Box(
                Modifier
                    .align(Alignment.TopEnd)
                    .padding(4.dp)
                    .size(20.dp)
                    .clip(CircleShape)
                    .background(if (isImg) Color.Black.copy(alpha = 0.65f) else c.subtle)
                    .pressable(onClick = onRemove)
                    .semantics { contentDescription = tr("移除 {0}", f.name) },
                contentAlignment = Alignment.Center,
            ) {
                Icon(Icons.Outlined.Close, null, Modifier.size(12.dp), tint = if (isImg) Color.White else c.text2)
            }
        }
    }
}
