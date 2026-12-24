package app.lunaris.ui

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns

const val MAX_UPLOAD = 20L * 1024 * 1024

/** 读取用户选择的文件：返回 (文件名, MIME, 内容)；读取失败或超过 20MB 返回 null。 */
fun readUri(context: Context, uri: Uri): Triple<String, String, ByteArray>? = runCatching {
    val cr = context.contentResolver
    var name = "file"
    var size = -1L
    cr.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { cur ->
        if (cur.moveToFirst()) {
            name = cur.getString(0) ?: name
            if (!cur.isNull(1)) size = cur.getLong(1)
        }
    }
    if (size > MAX_UPLOAD) return null
    val bytes = cr.openInputStream(uri)?.use { input ->
        val buf = java.io.ByteArrayOutputStream()
        val chunk = ByteArray(64 * 1024)
        var total = 0L
        while (true) {
            val n = input.read(chunk)
            if (n < 0) break
            total += n
            if (total > MAX_UPLOAD) return null
            buf.write(chunk, 0, n)
        }
        buf.toByteArray()
    } ?: return null
    Triple(name, cr.getType(uri) ?: "application/octet-stream", bytes)
}.getOrNull()
