package app.lunaris.data

import kotlinx.serialization.Serializable

/** 后端 `GET /downloads` 里的一项（公开接口，无需登录）。 */
@Serializable
data class DownloadItem(
    val platform: String = "",
    val version: String = "",
    val notes: String = "",
    val url: String = "",
    val size: Long = 0,
    val sha256: String = "",
    val publishedAt: String = "",
)

@Serializable
data class DownloadsResp(val clients: List<DownloadItem> = emptyList())

object Downloads {
    /** 下载地址可能是相对路径（以服务器为根），也可能是绝对地址。 */
    fun resolveUrl(server: String, url: String): String {
        val u = url.trim()
        if (u.startsWith("http://") || u.startsWith("https://")) return u
        return server.trimEnd('/') + "/" + u.trimStart('/')
    }

    /** 网页版入口：`{server}/app/`。 */
    fun webUrl(server: String) = server.trimEnd('/') + "/app/"

    fun of(list: List<DownloadItem>, platform: String) = list.firstOrNull { it.platform == platform && it.url.isNotBlank() }

    fun formatSize(bytes: Long): String = when {
        bytes <= 0 -> ""
        bytes < 1024 * 1024 -> "${(bytes + 1023) / 1024} KB"
        bytes < 1024L * 1024 * 1024 -> "%.1f MB".format(bytes / 1048576.0)
        else -> "%.2f GB".format(bytes / 1073741824.0)
    }
}
