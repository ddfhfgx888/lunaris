package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.Campaign
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.LocalOffer
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.net.Announcement
import app.lunaris.net.ModelPromo
import app.lunaris.ui.components.Pill
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Space
import com.mikepenz.markdown.m3.Markdown
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.net.HttpURLConnection
import java.net.URL

/** 统一的模型特价 / 限时开放角标（暖陶土色胶囊）。 */
@Composable
fun PromoBadge(text: String, modifier: Modifier = Modifier, compact: Boolean = false) {
    val c = LunarisTheme.colors
    if (text.isBlank()) return
    Box(
        modifier
            .clip(RoundedCornerShape(999.dp))
            .background(c.accent.copy(alpha = if (c.isDark) 0.22f else 0.13f))
            .border(0.75.dp, c.accent.copy(alpha = if (c.isDark) 0.45f else 0.30f), RoundedCornerShape(999.dp))
            .padding(horizontal = if (compact) 6.dp else 7.dp, vertical = if (compact) 1.5.dp else 2.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = text,
            color = c.accent,
            fontSize = if (compact) 10.sp else 11.sp,
            lineHeight = if (compact) 13.sp else 14.sp,
            fontWeight = FontWeight.SemiBold,
            maxLines = 1,
            softWrap = false,
        )
    }
}

fun promoHint(promo: ModelPromo?): String? {
    if (promo == null) return null
    val parts = mutableListOf<String>()
    if (promo.efforts.isNotEmpty()) {
        parts += tr("限 ") + promo.efforts.joinToString("/") { effortLabel(it) } + tr(" 档")
    }
    val rem = listOfNotNull(promo.remainingUses, promo.userRemainingUses).minOrNull()
    if (rem != null) {
        parts += tr("余 {0} 次", rem)
    }
    return parts.takeIf { it.isNotEmpty() }?.joinToString(" · ")
}

private fun kindLabel(kind: String): String = when (kind) {
    "promo" -> tr("限时特惠")
    "release" -> tr("版本更新")
    "warning" -> tr("重要通知")
    else -> tr("公告")
}

@Composable
private fun kindColor(kind: String): Color {
    val c = LunarisTheme.colors
    return when (kind) {
        "promo" -> c.accent
        "warning" -> c.warning
        "release" -> c.success
        else -> c.text2
    }
}

private fun kindIcon(kind: String) = when (kind) {
    "promo" -> Icons.Outlined.LocalOffer
    "release" -> Icons.Outlined.AutoAwesome
    "warning" -> Icons.Outlined.WarningAmber
    else -> Icons.Outlined.Campaign
}

/** 顶栏下方的轻薄公告横幅，点击展开富内容详情页。 */
@Composable
fun AnnouncementBanner(
    ann: Announcement,
    onOpen: () -> Unit,
    onDismiss: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val c = LunarisTheme.colors
    val tint = kindColor(ann.kind)
    Row(
        modifier
            .fillMaxWidth()
            .padding(horizontal = Space.s3, vertical = 4.dp)
            .clip(RoundedCornerShape(14.dp))
            .background(
                if (ann.kind == "promo") c.accent.copy(alpha = if (c.isDark) 0.14f else 0.08f)
                else c.card,
            )
            .border(
                0.75.dp,
                if (ann.kind == "promo") c.accent.copy(alpha = if (c.isDark) 0.36f else 0.24f) else c.line,
                RoundedCornerShape(14.dp),
            )
            .clickable(onClick = onOpen)
            .padding(start = 12.dp, end = if (onDismiss != null) 6.dp else 10.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(
            Modifier
                .size(26.dp)
                .clip(CircleShape)
                .background(tint.copy(alpha = 0.14f)),
            contentAlignment = Alignment.Center,
        ) {
            Icon(kindIcon(ann.kind), null, Modifier.size(15.dp), tint = tint)
        }
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    kindLabel(ann.kind),
                    fontSize = 10.sp,
                    lineHeight = 13.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = tint,
                )
                Text(
                    ann.title,
                    style = MaterialTheme.typography.labelLarge,
                    color = c.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
            }
            if (ann.summary.isNotBlank()) {
                Text(
                    ann.summary,
                    style = MaterialTheme.typography.labelSmall,
                    color = c.text2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Icon(Icons.Outlined.ChevronRight, tr("查看详情"), Modifier.size(18.dp), tint = c.text3)
        if (onDismiss != null) {
            Box(
                Modifier
                    .size(30.dp)
                    .clip(CircleShape)
                    .clickable(onClick = onDismiss),
                contentAlignment = Alignment.Center,
            ) {
                Icon(Icons.Outlined.Close, tr("关闭公告"), Modifier.size(16.dp), tint = c.text3)
            }
        }
    }
}

/** 公告富内容详情 BottomSheet：支持 highlights / image / markdown / models 快捷切换 / action 按钮。 */
@Composable
fun AnnouncementDetailSheet(
    ann: Announcement,
    onSelectModel: (String) -> Unit,
    onOpenSettings: (String) -> Unit,
    onOpenUrl: (String) -> Unit,
    onDismissForever: (() -> Unit)?,
    onClose: () -> Unit,
) {
    val c = LunarisTheme.colors
    val tint = kindColor(ann.kind)
    LunarisSheet(onDismiss = onClose) {
        Column(
            Modifier
                .fillMaxWidth()
                .heightIn(max = 580.dp)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Space.s6),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            // 顶部标签与标题
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Box(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(tint.copy(alpha = 0.14f))
                        .padding(horizontal = 9.dp, vertical = 3.dp),
                ) {
                    Text(kindLabel(ann.kind), fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = tint)
                }
                if (ann.endsAt != null) {
                    Text(
                        tr("限时有效"),
                        style = MaterialTheme.typography.labelSmall,
                        color = c.text3,
                    )
                }
            }
            Text(ann.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.SemiBold, color = c.text)
            if (ann.summary.isNotBlank()) {
                Text(ann.summary, style = MaterialTheme.typography.bodyMedium, color = c.text2)
            }

            // 富内容区块
            ann.blocks.forEach { b ->
                when (b.type) {
                    "highlights" -> {
                        val items = b.items.filter { it.label.isNotBlank() || it.value.isNotBlank() }
                        if (items.isNotEmpty()) {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                items.chunked(2).forEach { rowItems ->
                                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        rowItems.forEach { item ->
                                            Column(
                                                Modifier
                                                    .weight(1f)
                                                    .clip(RoundedCornerShape(14.dp))
                                                    .background(c.subtle)
                                                    .border(0.75.dp, c.line, RoundedCornerShape(14.dp))
                                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                                verticalArrangement = Arrangement.spacedBy(2.dp),
                                            ) {
                                                Text(item.label, style = MaterialTheme.typography.labelSmall, color = c.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                                Text(item.value, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold, color = c.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                            }
                                        }
                                        if (rowItems.size == 1) Spacer(Modifier.weight(1f))
                                    }
                                }
                            }
                        }
                    }

                    "image" -> {
                        if (b.url.isNotBlank()) {
                            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                RemoteAnnouncementImage(
                                    url = b.url,
                                    contentDescription = b.caption.ifBlank { ann.title },
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(min = 120.dp, max = 220.dp)
                                        .clip(RoundedCornerShape(16.dp))
                                        .background(c.subtle),
                                )
                                if (b.caption.isNotBlank()) {
                                    Text(b.caption, style = MaterialTheme.typography.labelSmall, color = c.text3)
                                }
                            }
                        }
                    }

                    "markdown" -> {
                        if (b.text.isNotBlank()) {
                            Markdown(
                                content = b.text,
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }

                    "models" -> {
                        val items = b.items.filter { it.slug.isNotBlank() }
                        if (items.isNotEmpty()) {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                items.forEach { m ->
                                    Row(
                                        Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(14.dp))
                                            .background(c.card)
                                            .border(0.75.dp, c.line, RoundedCornerShape(14.dp))
                                            .clickable {
                                                onSelectModel(m.slug)
                                                onClose()
                                            }
                                            .padding(horizontal = 14.dp, vertical = 12.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    ) {
                                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                Text(
                                                    m.label.ifBlank { m.slug },
                                                    style = MaterialTheme.typography.titleSmall,
                                                    fontWeight = FontWeight.SemiBold,
                                                    color = c.text,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    modifier = Modifier.weight(1f, fill = false),
                                                )
                                                if (m.badge.isNotBlank()) PromoBadge(m.badge, compact = true)
                                            }
                                            if (m.note.isNotBlank()) {
                                                Text(m.note, style = MaterialTheme.typography.labelSmall, color = c.text2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                            }
                                        }
                                        Row(verticalAlignment = Alignment.CenterVertically) {
                                            Text(tr("使用"), style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold, color = c.accent)
                                            Icon(Icons.Outlined.ChevronRight, null, Modifier.size(16.dp), tint = c.accent)
                                        }
                                    }
                                }
                            }
                        }
                    }

                    "action" -> {
                        if (b.label.isNotBlank()) {
                            Box(
                                Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(14.dp))
                                    .background(c.ink)
                                    .clickable {
                                        when (b.actionType) {
                                            "select_model" -> if (b.target.isNotBlank()) onSelectModel(b.target)
                                            "open_settings" -> onOpenSettings(b.target)
                                            "open_url" -> if (b.target.isNotBlank()) onOpenUrl(b.target)
                                        }
                                        onClose()
                                    }
                                    .padding(vertical = 13.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(b.label, style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.SemiBold, color = c.onInk)
                            }
                        }
                    }
                }
            }

            // 底部按钮行
            Spacer(Modifier.height(4.dp))
            Row(
                Modifier.fillMaxWidth().padding(bottom = Space.s2),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (onDismissForever != null) {
                    Text(
                        tr("不再提示"),
                        style = MaterialTheme.typography.labelLarge,
                        color = c.text3,
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .clickable {
                                onDismissForever()
                                onClose()
                            }
                            .padding(horizontal = 8.dp, vertical = 8.dp),
                    )
                } else {
                    Spacer(Modifier.width(1.dp))
                }
                Pill(tr("知道了"), onClose, selected = true)
            }
        }
    }
}

@Composable
private fun RemoteAnnouncementImage(url: String, contentDescription: String, modifier: Modifier = Modifier) {
    val bmp by produceState<ImageBitmap?>(null, url) {
        value = withContext(Dispatchers.IO) {
            runCatching {
                val conn = (URL(url).openConnection() as HttpURLConnection).apply {
                    connectTimeout = 8000
                    readTimeout = 10000
                    instanceFollowRedirects = true
                }
                try {
                    if (conn.responseCode in 200..299) {
                        val bytes = conn.inputStream.use { it.readBytes() }
                        if (bytes.size <= 8 * 1024 * 1024) {
                            BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()
                        } else null
                    } else null
                } finally {
                    conn.disconnect()
                }
            }.getOrNull()
        }
    }
    val img = bmp
    if (img != null) {
        Image(
            bitmap = img,
            contentDescription = contentDescription,
            contentScale = ContentScale.Crop,
            modifier = modifier,
        )
    } else {
        Box(modifier.height(140.dp))
    }
}
