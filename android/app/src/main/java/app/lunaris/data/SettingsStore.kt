package app.lunaris.data

import android.content.Context
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import app.lunaris.net.TokenPair
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map

private val Context.store by preferencesDataStore(name = "lunaris")

/** 本地设置：服务器地址、令牌、输入框开关。服务器才是数据的唯一来源，这里只放客户端偏好。 */
class SettingsStore(private val context: Context) {
    private object K {
        val server = stringPreferencesKey("server")
        val access = stringPreferencesKey("access")
        val refresh = stringPreferencesKey("refresh")
        val model = stringPreferencesKey("model")
        val modelUserPicked = booleanPreferencesKey("modelUserPicked")
        val search = booleanPreferencesKey("search")
        val sandbox = booleanPreferencesKey("sandbox")
        val mcp = stringPreferencesKey("mcp")
        val theme = stringPreferencesKey("theme")
        val font = stringPreferencesKey("font")
        val haptics = booleanPreferencesKey("haptics")
        val effort = stringPreferencesKey("effort")
        val textSize = stringPreferencesKey("textSize")
        val reduceMotion = booleanPreferencesKey("reduceMotion")
        val voiceLang = stringPreferencesKey("voiceLang")
        val mode = stringPreferencesKey("mode")
        val codeChats = stringPreferencesKey("codeChats")
        val remoteNotice = booleanPreferencesKey("remoteNotice")
        val recentModels = stringPreferencesKey("recentModels")
        val recentImages = stringPreferencesKey("recentImages")
        val accounts = stringPreferencesKey("accounts")
        val activeEmail = stringPreferencesKey("activeEmail")
    }

    data class Snapshot(
        val server: String?,
        val tokens: TokenPair?,
        val model: String?,
        val modelUserPicked: Boolean = false,
        val search: Boolean,
        val sandbox: Boolean,
        val mcpIds: List<String>,
        /** system / light / dark */
        val themeMode: String,
        /** default / serif */
        val fontStyle: String,
        val haptics: Boolean,
        /** low / medium / high */
        val effort: String,
        /** small / default / large / xlarge */
        val textSize: String,
        val reduceMotion: Boolean,
        /** auto / zh / en：语音听写的语言 */
        val voiceLang: String,
        /** chat / code */
        val mode: String,
        /** 在 Code 模式下创建的对话 id（只在本机记录，用来把对话分成两类） */
        val codeChats: Set<String>,
        /** 是否已经看过“文件内容会经服务器转给模型供应商”的提示 */
        val remoteNoticeSeen: Boolean = false,
        /** 最近用过的聊天模型 / 图片模型（最近的在前，最多 5 个），选择器的“常用”里用 */
        val recentModels: List<String> = emptyList(),
        val recentImages: List<String> = emptyList(),
    )

    val flow: Flow<Snapshot> = context.store.data.map { it.toSnapshot() }

    suspend fun snapshot(): Snapshot = context.store.data.first().toSnapshot()

    private fun Preferences.toSnapshot(): Snapshot {
        val a = this[K.access]
        val r = this[K.refresh]
        return Snapshot(
            server = this[K.server],
            tokens = if (a != null && r != null) TokenPair(a, r) else null,
            model = this[K.model],
            modelUserPicked = this[K.modelUserPicked] ?: false,
            search = this[K.search] ?: false,
            sandbox = this[K.sandbox] ?: false,
            mcpIds = this[K.mcp]?.split(',')?.filter { it.isNotBlank() } ?: emptyList(),
            themeMode = this[K.theme] ?: "system",
            fontStyle = this[K.font] ?: "default",
            haptics = this[K.haptics] ?: true,
            effort = this[K.effort] ?: "auto",
            textSize = this[K.textSize] ?: "default",
            reduceMotion = this[K.reduceMotion] ?: false,
            voiceLang = this[K.voiceLang] ?: "auto",
            mode = this[K.mode] ?: "chat",
            codeChats = this[K.codeChats]?.split(',')?.filter { it.isNotBlank() }?.toSet() ?: emptySet(),
            remoteNoticeSeen = this[K.remoteNotice] ?: false,
            recentModels = this[K.recentModels]?.split(',')?.filter { it.isNotBlank() } ?: emptyList(),
            recentImages = this[K.recentImages]?.split(',')?.filter { it.isNotBlank() } ?: emptyList(),
        )
    }

    suspend fun setServer(url: String) {
        context.store.edit { it[K.server] = url }
    }

    suspend fun setTokens(t: TokenPair?) {
        context.store.edit {
            if (t == null) {
                it.remove(K.access)
                it.remove(K.refresh)
            } else {
                it[K.access] = t.accessToken
                it[K.refresh] = t.refreshToken
            }
        }
    }

    // ---- 多账号：每个账号存一份令牌，active 指向当前正在用的那个 ----
    val accountsFlow: Flow<Pair<List<SavedAccount>, String?>> = context.store.data.map { it.readAccounts() to it[K.activeEmail] }

    private fun Preferences.readAccounts(): List<SavedAccount> =
        this[K.accounts]?.let { s -> runCatching { accountsJson.decodeFromString(kotlinx.serialization.builtins.ListSerializer(SavedAccount.serializer()), s) }.getOrNull() } ?: emptyList()

    private fun androidx.datastore.preferences.core.MutablePreferences.writeAccounts(list: List<SavedAccount>) {
        this[K.accounts] = accountsJson.encodeToString(kotlinx.serialization.builtins.ListSerializer(SavedAccount.serializer()), list)
    }

    /** 登录成功后记下（或更新）这个账号，并设为当前账号。 */
    suspend fun upsertAccount(a: SavedAccount) {
        context.store.edit { p ->
            val list = p.readAccounts().filter { it.email != a.email } + a
            p.writeAccounts(list)
            p[K.activeEmail] = a.email
        }
    }

    suspend fun setActiveAccount(email: String?) {
        context.store.edit { if (email == null) it.remove(K.activeEmail) else it[K.activeEmail] = email }
    }

    /** 令牌刷新后同步到当前账号那一份，避免切回来时用到过期的刷新令牌。 */
    suspend fun updateActiveTokens(t: TokenPair) {
        context.store.edit { p ->
            val active = p[K.activeEmail] ?: return@edit
            p.writeAccounts(p.readAccounts().map { if (it.email == active) it.copy(access = t.accessToken, refresh = t.refreshToken) else it })
        }
    }

    /** 某个账号的令牌刷新后，按旧的刷新令牌找到它更新；与当前正在用哪个账号无关。 */
    suspend fun replaceAccountTokens(old: TokenPair, new: TokenPair) {
        context.store.edit { p ->
            p.writeAccounts(p.readAccounts().map { if (it.refresh == old.refreshToken) it.copy(access = new.accessToken, refresh = new.refreshToken) else it })
        }
    }

    suspend fun removeAccount(email: String) {
        context.store.edit { p ->
            p.writeAccounts(p.readAccounts().filter { it.email != email })
            if (p[K.activeEmail] == email) p.remove(K.activeEmail)
        }
    }

    suspend fun setModel(id: String, userPicked: Boolean = false) {
        context.store.edit {
            it[K.model] = id
            if (userPicked) it[K.modelUserPicked] = true
        }
    }

    suspend fun setRecent(images: Boolean, ids: List<String>) {
        context.store.edit { it[if (images) K.recentImages else K.recentModels] = ids.joinToString(",") }
    }

    suspend fun setRemoteNoticeSeen() {
        context.store.edit { it[K.remoteNotice] = true }
    }

    suspend fun setSearch(v: Boolean) {
        context.store.edit { it[K.search] = v }
    }

    suspend fun setSandbox(v: Boolean) {
        context.store.edit { it[K.sandbox] = v }
    }

    suspend fun setMcpIds(ids: List<String>) {
        context.store.edit { it[K.mcp] = ids.joinToString(",") }
    }

    suspend fun setThemeMode(mode: String) {
        context.store.edit { it[K.theme] = mode }
    }

    suspend fun setFontStyle(v: String) {
        context.store.edit { it[K.font] = v }
    }

    suspend fun setHaptics(v: Boolean) {
        context.store.edit { it[K.haptics] = v }
    }

    suspend fun setEffort(v: String) {
        context.store.edit { it[K.effort] = v }
    }

    suspend fun setTextSize(v: String) {
        context.store.edit { it[K.textSize] = v }
    }

    suspend fun setReduceMotion(v: Boolean) {
        context.store.edit { it[K.reduceMotion] = v }
    }

    suspend fun setVoiceLang(v: String) {
        context.store.edit { it[K.voiceLang] = v }
    }

    suspend fun setMode(v: String) {
        context.store.edit { it[K.mode] = v }
    }

    suspend fun setCodeChats(ids: Set<String>) {
        context.store.edit { it[K.codeChats] = ids.joinToString(",") }
    }
}

private val accountsJson = kotlinx.serialization.json.Json { ignoreUnknownKeys = true }

/** 本机保存的一个已登录账号。 */
@kotlinx.serialization.Serializable
data class SavedAccount(
    val email: String,
    val server: String,
    val access: String,
    val refresh: String,
    val name: String? = null,
)
