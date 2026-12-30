package app.lunaris.net

import io.ktor.client.plugins.DefaultRequest
import app.lunaris.i18n.tr
import app.lunaris.data.SettingsStore
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import io.ktor.client.plugins.contentnegotiation.ContentNegotiation
import io.ktor.client.request.HttpRequestBuilder
import io.ktor.client.request.forms.MultiPartFormDataContent
import io.ktor.client.request.forms.formData
import io.ktor.client.request.header
import io.ktor.client.request.preparePost
import io.ktor.client.request.request
import io.ktor.client.request.setBody
import io.ktor.client.statement.HttpResponse
import io.ktor.client.statement.bodyAsChannel
import io.ktor.client.statement.readRawBytes
import io.ktor.client.statement.bodyAsText
import io.ktor.http.ContentType
import io.ktor.http.Headers
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.contentType
import io.ktor.http.isSuccess
import io.ktor.serialization.kotlinx.json.json
import io.ktor.utils.io.readUTF8Line
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import java.util.concurrent.TimeUnit

/**
 * 访问 Lunaris 后端（/api/v1）。access token 过期（401）时用 refresh token 换新并重试一次；
 * 刷新失败则清空令牌，由 [onSignedOut] 通知界面回到登录页。
 */
class ApiClient(private val settings: SettingsStore) {
    val json = Json {
        ignoreUnknownKeys = true
        explicitNulls = false
        encodeDefaults = true
        coerceInputValues = true
    }

    val http = HttpClient(OkHttp) {
        expectSuccess = false
        // 服务端按这个头返回对应语言的错误提示
        install(DefaultRequest) { header(HttpHeaders.AcceptLanguage, app.lunaris.i18n.I18n.acceptLanguage) }
        install(ContentNegotiation) { json(json) }
        engine {
            config {
                connectTimeout(15, TimeUnit.SECONDS)
                readTimeout(0, TimeUnit.SECONDS) // 流式回复与工具确认可能长时间无数据
                retryOnConnectionFailure(true)
            }
        }
    }

    private val refreshLock = Mutex()

    @Volatile
    var baseUrl: String = ""
        private set

    @Volatile
    private var tokens: TokenPair? = null

    var onSignedOut: (() -> Unit)? = null

    suspend fun load() {
        val s = settings.snapshot()
        baseUrl = s.server.orEmpty()
        tokens = s.tokens
    }

    val signedIn: Boolean get() = tokens != null
    fun currentTokens(): TokenPair? = tokens
    val refreshToken: String? get() = tokens?.refreshToken
    fun accessToken(): String? = tokens?.accessToken

    /** 登录、退出、切换账号时加一：换账号之前发出的请求不能用新账号的令牌重试。 */
    @Volatile
    private var session = 0

    /** [sameUser]：同一个登录换了新令牌（改密码、切换组织），不算换账号。 */
    suspend fun setTokens(t: TokenPair?, sameUser: Boolean = false) {
        if (!sameUser) session++
        tokens = t
        settings.setTokens(t)
        if (t != null) settings.updateActiveTokens(t)
    }

    /** 刷新令牌失效：清空并通知界面。 */
    private suspend fun expire() {
        setTokens(null)
        onSignedOut?.invoke()
    }

    suspend fun setServer(url: String) {
        val next = normalizeServer(url)
        if (next != baseUrl && tokens != null) setTokens(null) // 令牌只属于原来的服务器，不能发到新地址
        baseUrl = next
        settings.setServer(baseUrl)
    }

    fun url(path: String) = "$baseUrl/api/v1$path"

    private fun HttpRequestBuilder.common(auth: Boolean) {
        header("X-Lunaris-Platform", "android")
        header("X-Lunaris-Client", "Lunaris-Android/" + ClientInfo.version)
        if (ClientInfo.deviceId.isNotEmpty()) header("X-Lunaris-Device-Id", ClientInfo.deviceId)
        header("X-Lunaris-Client-Name", android.os.Build.MODEL.orEmpty().filter { !it.isISOControl() }.take(60))
        if (auth) tokens?.let { header(HttpHeaders.Authorization, "Bearer ${it.accessToken}") }
    }

    private suspend fun refresh(stale: String, from: Int): Boolean = refreshLock.withLock {
        if (session != from) return@withLock false
        val cur = tokens ?: return@withLock false
        if (cur.accessToken != stale) return@withLock true // 其他请求已经刷新过
        val r = http.request(url("/auth/refresh")) {
            method = HttpMethod.Post
            common(false)
            contentType(ContentType.Application.Json)
            setBody(RefreshReq(cur.refreshToken))
        }
        if (!r.status.isSuccess()) {
            // 只有服务端明确说令牌无效才退出登录；服务器临时出错（5xx、限流）时保留登录状态
            if (r.status.value !in setOf(400, 401, 403)) throw error(r)
            if (session == from) expire()
            return@withLock false
        }
        val next = runCatching { json.decodeFromString(TokenPair.serializer(), r.bodyAsText()) }.getOrNull()
            ?: return@withLock false
        settings.replaceAccountTokens(cur, next) // 等待期间可能已经切换账号：按旧令牌找到它所属的那一份
        if (session != from) return@withLock false
        tokens = next
        settings.setTokens(next)
        true
    }

    /**
     * 发送请求；401 时刷新一次。返回原始响应，由调用方解析。
     * 参数不能叫 build：HttpRequestBuilder 自带 build() 成员，会被优先调用，导致请求体丢失。
     */
    suspend fun send(
        path: String,
        method: HttpMethod,
        auth: Boolean = true,
        configure: HttpRequestBuilder.() -> Unit = {},
    ): HttpResponse {
        val used = tokens?.accessToken
        val from = session
        val r = http.request(url(path)) { this.method = method; common(auth); configure() }
        // /me/password 输错旧密码也会返回 401 auth.invalid_password，不能误当作访问令牌过期去轮换刷新令牌并重发
        if (r.status.value == 401 && auth && used != null && path != "/me/password" && refresh(used, from)) {
            return http.request(url(path)) { this.method = method; common(true); configure() }
        }
        return r
    }

    /** 服务端返回 plan.* 错误时回调，用来刷新套餐信息（管理员随时可能改套餐）。 */
    var onPlanError: (() -> Unit)? = null

    /** 团队没有生效的团队套餐（403 team.plan_required）时回调，全应用只在一处提示。 */
    var onTeamLocked: (() -> Unit)? = null

    /** 服务端要求先改密码（403 auth.password_change_required）时回调，界面据此切到强制改密页。 */
    var onPasswordRequired: (() -> Unit)? = null

    suspend fun error(r: HttpResponse): ApiException {
        val body = runCatching { json.decodeFromString(ApiErrorBody.serializer(), r.bodyAsText()) }.getOrNull()
        if (body?.code == "auth.password_change_required") onPasswordRequired?.invoke()
        if (body?.code == "team.plan_required") onTeamLocked?.invoke()
        if (body?.code?.startsWith("plan.") == true || body?.code == "model.not_in_plan") onPlanError?.invoke()
        return ApiException(r.status.value, body?.code ?: "error", body?.message ?: tr("请求失败（{0}）", r.status.value))
    }

    suspend inline fun <reified T> get(path: String, auth: Boolean = true): T =
        call<T, Unit>(path, HttpMethod.Get, null, auth)

    suspend inline fun <reified T, reified B> call(path: String, method: HttpMethod, body: B?, auth: Boolean = true): T {
        val r = send(path, method, auth) {
            if (body != null) {
                contentType(ContentType.Application.Json)
                setBody(body)
            }
        }
        if (!r.status.isSuccess()) throw error(r)
        if (T::class == Unit::class) return Unit as T
        return json.decodeFromString(r.bodyAsText())
    }

    /** POST 并逐条回调 SSE 事件；取消协程即“停止生成”（后端会把消息标为 stopped）。 */
    suspend fun stream(path: String, body: SendReq, onEvent: suspend (SseEvent) -> Unit) {
        var retried = false
        while (true) {
            val used = tokens?.accessToken
            val from = session
            var again = false
            http.preparePost(url(path)) {
                common(true)
                contentType(ContentType.Application.Json)
                header(HttpHeaders.Accept, "text/event-stream")
                setBody(body)
            }.execute { r ->
                if (r.status.value == 401 && !retried && used != null && refresh(used, from)) {
                    again = true
                    return@execute
                }
                if (!r.status.isSuccess()) throw error(r)
                val ch = r.bodyAsChannel()
                val parser = SseParser()
                while (true) {
                    val line = ch.readUTF8Line() ?: break
                    for ((ev, data) in parser.feed(line + "\n")) {
                        val obj = runCatching { json.parseToJsonElement(data).jsonObject }
                            .getOrElse { JsonObject(emptyMap()) }
                        onEvent(SseEvent(ev, obj))
                    }
                }
                for ((ev, data) in parser.flush()) {
                    val obj = runCatching { json.parseToJsonElement(data).jsonObject }
                        .getOrElse { JsonObject(emptyMap()) }
                    onEvent(SseEvent(ev, obj))
                }
            }
            if (!again) return
            retried = true
        }
    }

    /** 下载二进制内容（导出 zip、朗读音频、头像、项目文件）。 */
    suspend fun download(path: String, method: HttpMethod = HttpMethod.Get, body: Any? = null): ByteArray {
        val r = send(path, method) {
            if (body != null) {
                contentType(ContentType.Application.Json)
                setBody(body)
            }
        }
        if (!r.status.isSuccess()) throw error(r)
        return r.readRawBytes()
    }

    suspend fun upload(name: String, mime: String, bytes: ByteArray): UploadedFile =
        json.decodeFromString(UploadedFile.serializer(), uploadRaw("/files", name, mime, bytes))

    /** multipart 上传，字段名 file；返回响应正文。 */
    suspend fun uploadRaw(path: String, name: String, mime: String, bytes: ByteArray, fields: Map<String, String> = emptyMap()): String {
        val safe = name.replace("\"", "").ifBlank { "file" }
        val r = send(path, HttpMethod.Post) {
            setBody(MultiPartFormDataContent(formData {
                fields.forEach { (k, v) -> append(k, v) }
                append("file", bytes, Headers.build {
                    append(HttpHeaders.ContentType, mime)
                    append(HttpHeaders.ContentDisposition, "filename=\"$safe\"")
                })
            }))
        }
        if (!r.status.isSuccess()) throw error(r)
        return r.bodyAsText()
    }

    companion object {
        /** 用户可只填域名；默认 https，去掉结尾斜杠和误填的 /api/v1。 */
        fun normalizeServer(input: String): String {
            var s = input.trim().trimEnd('/')
            if (!s.startsWith("http://") && !s.startsWith("https://")) s = "https://$s"
            return s.removeSuffix("/api/v1").trimEnd('/')
        }
    }
}

/** 运营统计用的客户端信息：版本号与安装级随机 ID（不用硬件标识）。在 Application 启动时填好。 */
object ClientInfo {
    @Volatile var version: String = "0"
    @Volatile var deviceId: String = ""
}
