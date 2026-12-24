package app.lunaris.ui

import android.content.Context
import android.content.Intent
import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.unit.Dp
import androidx.core.content.FileProvider
import app.lunaris.net.LunarisApi
import app.lunaris.ui.theme.LunarisTheme
import org.koin.compose.koinInject
import java.io.File

/** 把字节写进缓存目录再用系统分享面板发出去（导出的 zip 等）。 */
fun shareBytes(context: Context, name: String, mime: String, bytes: ByteArray) {
    val dir = File(context.cacheDir, "exports").apply { mkdirs() }
    val f = File(dir, name).apply { writeBytes(bytes) }
    val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", f)
    val send = Intent(Intent.ACTION_SEND).apply {
        type = mime
        putExtra(Intent.EXTRA_STREAM, uri)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    context.startActivity(Intent.createChooser(send, name).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
}

/** 头像：需要带令牌下载，所以走接口客户端；没有头像或加载失败时显示首字母。 */
@Composable
fun Avatar(url: String?, initial: String, size: Dp, tick: Int = 0) {
    val c = LunarisTheme.colors
    val api: LunarisApi = koinInject()
    val bmp by produceState<ImageBitmap?>(null, url, tick) {
        value = if (url.isNullOrBlank()) null else runCatching {
            api.avatarBytes(url).let { b -> BitmapFactory.decodeByteArray(b, 0, b.size)?.asImageBitmap() }
        }.getOrNull()
    }
    Box(Modifier.size(size).clip(CircleShape).background(c.accent), contentAlignment = Alignment.Center) {
        val b = bmp
        if (b != null) Image(b, null, Modifier.size(size), contentScale = ContentScale.Crop)
        else Text(initial, style = MaterialTheme.typography.titleMedium, color = c.onAccent)
    }
}
