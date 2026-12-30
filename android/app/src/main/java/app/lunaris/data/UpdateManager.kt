package app.lunaris.data

import app.lunaris.i18n.tr
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.core.content.FileProvider
import app.lunaris.net.ApiClient
import app.lunaris.net.userMessage
import io.ktor.http.HttpMethod
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

/** 后端 `GET /updates/android/latest` 的返回。 */
@Serializable
data class UpdateInfo(
    val updateAvailable: Boolean = false,
    val force: Boolean = false,
    val version: String = "",
    val notes: String = "",
    val url: String = "",
    val size: Long = 0,
    val sha256: String = "",
    val minSupported: String = "",
)

sealed interface UpdateState {
    data object Idle : UpdateState
    data class Available(val info: UpdateInfo) : UpdateState
    data class Downloading(val info: UpdateInfo, val progress: Float) : UpdateState
    data class Ready(val info: UpdateInfo, val file: File) : UpdateState
    data class Failed(val info: UpdateInfo, val message: String) : UpdateState
}

/**
 * 应用内更新：向服务器查询新版本 → 下载 APK（边下边算 SHA-256，不一致就删掉）→ 调起系统安装器。
 * 服务端标记强制更新（或当前版本低于最低支持版本）时界面不允许跳过。
 */
class UpdateManager(private val context: Context, private val client: ApiClient) {
    private val _state = MutableStateFlow<UpdateState>(UpdateState.Idle)
    val state: StateFlow<UpdateState> = _state.asStateFlow()
    private val _messages = MutableSharedFlow<String>(extraBufferCapacity = 4)
    val messages: SharedFlow<String> = _messages.asSharedFlow()

    val currentVersion: String
        get() = runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull() ?: "0.0.0"

    /** manual=true 时（设置里点“检查更新”）没有新版本也会提示。 */
    suspend fun check(manual: Boolean = false) {
        if (_state.value is UpdateState.Downloading) return
        try {
            val info = client.get<UpdateInfo>("/updates/android/latest?current=$currentVersion", auth = false)
            if (info.updateAvailable && info.version.isNotBlank()) _state.value = UpdateState.Available(info)
            else if (manual) _messages.tryEmit(tr("已是最新版本"))
        } catch (e: Exception) {
            if (manual) _messages.tryEmit(tr("检查更新失败：{0}", e.userMessage()))
        }
    }

    fun dismiss() {
        val s = _state.value
        if (s is UpdateState.Available && !s.info.force) _state.value = UpdateState.Idle
        if (s is UpdateState.Ready && !s.info.force) _state.value = UpdateState.Idle
        if (s is UpdateState.Failed && !s.info.force) _state.value = UpdateState.Idle
    }

    suspend fun download(info: UpdateInfo) {
        _state.value = UpdateState.Downloading(info, 0f)
        try {
            val file = withContext(Dispatchers.IO) { fetch(info) }
            _state.value = UpdateState.Ready(info, file)
        } catch (e: Exception) {
            _state.value = UpdateState.Failed(info, e.message ?: tr("下载失败"))
        }
    }

    private fun fetch(info: UpdateInfo): File {
        if (info.sha256.isBlank()) error(tr("服务端未提供安装包 SHA-256 校验值，出于安全策略已中止下载"))
        if (!Regex("^[0-9A-Za-z._-]{1,64}$").matches(info.version)) error(tr("版本号格式异常，已拒绝下载"))
        val full = if (info.url.startsWith("/")) client.baseUrl.trimEnd('/') + info.url else info.url
        val targetUri = Uri.parse(full)
        val baseUri = Uri.parse(client.baseUrl)
        val sameBase = targetUri.scheme.equals(baseUri.scheme, true) && targetUri.host.equals(baseUri.host, true)
        if (!targetUri.scheme.equals("https", true) && !sameBase) {
            error(tr("安装包下载地址不安全，仅允许 HTTPS 链接"))
        }
        val dir = File(context.cacheDir, "updates").apply { mkdirs(); listFiles()?.forEach { it.delete() } }
        val out = File(dir, "lunaris-${info.version}.apk")
        val conn = (URL(full).openConnection() as HttpURLConnection).apply { connectTimeout = 15000; readTimeout = 30000 }
        try {
            if (conn.responseCode !in 200..299) error(tr("下载失败（{0}）", conn.responseCode))
            val total = conn.contentLengthLong.takeIf { it > 0 } ?: info.size
            val md = MessageDigest.getInstance("SHA-256")
            var done = 0L
            conn.inputStream.use { input ->
                out.outputStream().use { o ->
                    val buf = ByteArray(64 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        o.write(buf, 0, n)
                        md.update(buf, 0, n)
                        done += n
                        if (total > 0) _state.value = UpdateState.Downloading(info, (done.toFloat() / total).coerceIn(0f, 1f))
                    }
                }
            }
            val hex = md.digest().joinToString("") { "%02x".format(it) }
            if (!hex.equals(info.sha256.trim(), ignoreCase = true)) {
                out.delete()
                error(tr("安装包校验失败，已丢弃，请重试"))
            }
            return out
        } catch (e: Exception) {
            out.delete()
            throw e
        } finally {
            conn.disconnect()
        }
    }

    /** 调起系统安装器；没有“安装未知应用”权限时先带用户去授权页。 */
    fun install(file: File) {
        if (!context.packageManager.canRequestPackageInstalls()) {
            _messages.tryEmit(tr("请先允许本应用安装应用，然后再点一次“安装”"))
            context.startActivity(
                Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${context.packageName}")).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            )
            return
        }
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", file)
        context.startActivity(
            Intent(Intent.ACTION_VIEW).setDataAndType(uri, "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK),
        )
    }
}
