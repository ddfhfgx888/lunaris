package app.lunaris.ui

import app.lunaris.i18n.tr
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import app.lunaris.net.ApiClient
import app.lunaris.net.ApiException
import app.lunaris.net.Bootstrap
import app.lunaris.net.LunarisApi
import app.lunaris.net.Me
import app.lunaris.net.ModelInfo
import app.lunaris.net.OrgInfo
import app.lunaris.net.userMessage
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

sealed interface Phase {
    data object Loading : Phase
    /** 尚未填写服务器地址（私有部署，地址由用户填写） */
    /** [url]：连接失败的地址，留在输入框里方便改 */
    data class NeedServer(val error: String? = null, val url: String? = null) : Phase
    data class SignedOut(val boot: Bootstrap, val notice: String? = null, val adding: Boolean = false) : Phase
    data class SignedIn(
        val boot: Bootstrap,
        val me: Me,
        val models: List<ModelInfo>,
        val orgs: List<OrgInfo>,
    ) : Phase
}

/** 应用级状态：服务器、登录、当前用户与模型。 */
class AppViewModel(private val api: LunarisApi, private val client: ApiClient, private val settings: app.lunaris.data.SettingsStore) : ViewModel() {
    private val _phase = MutableStateFlow<Phase>(Phase.Loading)
    val phase: StateFlow<Phase> = _phase.asStateFlow()

    private val _plan = MutableStateFlow(app.lunaris.net.PlanInfo())
    val plan: StateFlow<app.lunaris.net.PlanInfo> = _plan.asStateFlow()

    /** 登录、切换组织、兑换成功、收到套餐相关错误后刷新套餐。 */
    fun refreshPlan() {
        viewModelScope.launch { runCatching { api.plan() }.onSuccess { _plan.value = it } }
    }

    /** 已保存的账号与当前账号（切换账号面板用）。 */
    val accounts: StateFlow<Pair<List<app.lunaris.data.SavedAccount>, String?>> =
        settings.accountsFlow.stateIn(viewModelScope, kotlinx.coroutines.flow.SharingStarted.Eagerly, emptyList<app.lunaris.data.SavedAccount>() to null)

    private val _teamLocked = MutableStateFlow(false)
    /** 刚有操作因为团队套餐未生效被拒绝：根界面显示统一提示。 */
    val teamLocked: StateFlow<Boolean> = _teamLocked.asStateFlow()
    fun closeTeamLocked() { _teamLocked.value = false }

    private var beforeAdd: Phase.SignedIn? = null

    // 对话、资料库、任务等状态按“服务器 + 账号 + 组织”隔离：换了其中任何一个就整体丢弃，不逐项清理
    private var sessionKey: String? = null
    private var sessionScope: SessionScope? = null

    private class SessionScope : androidx.lifecycle.ViewModelStoreOwner {
        override val viewModelStore = androidx.lifecycle.ViewModelStore()
    }

    fun sessionOwner(key: String): androidx.lifecycle.ViewModelStoreOwner {
        sessionScope?.let { if (sessionKey == key) return it }
        endSession()
        sessionKey = key
        return SessionScope().also { sessionScope = it }
    }

    private fun endSession() {
        sessionScope?.viewModelStore?.clear()
        sessionScope = null
        sessionKey = null
    }

    override fun onCleared() = endSession()

    /** 切换到另一个已保存的账号：换上它的服务器与令牌，重新加载。令牌失效时会回到登录页并提示。 */
    fun switchAccount(a: app.lunaris.data.SavedAccount) = viewModelScope.launch {
        _phase.value = Phase.Loading
        settings.setActiveAccount(a.email)   // 先改当前账号，再换令牌，避免把新令牌写到旧账号上
        if (a.server != client.baseUrl) {
            client.setTokens(null) // 旧账号的令牌不能发给另一台服务器
            client.setServer(a.server)
        }
        client.setTokens(app.lunaris.net.TokenPair(a.access, a.refresh))
        beforeAdd = null
        start()
    }

    /** 添加账号：不退出当前账号，打开登录页；登录成功后新账号成为当前账号。 */
    fun addAccount() {
        val p = _phase.value as? Phase.SignedIn ?: return
        beforeAdd = p
        viewModelScope.launch {
            settings.setActiveAccount(null)   // 新账号登录时拿到的令牌不能写到当前账号头上
            _phase.value = Phase.SignedOut(p.boot, adding = true)
        }
    }

    /** 放弃添加账号，回到原来的账号。 */
    fun cancelAddAccount() {
        val p = beforeAdd ?: return
        beforeAdd = null
        viewModelScope.launch {
            val saved = settings.accountsFlow.first().first.firstOrNull { it.email == p.me.email }
            // 登录到一半失败、或换过服务器时，客户端里已经不是原账号的令牌
            if (saved != null && (client.refreshToken != saved.refresh || client.baseUrl != saved.server)) { switchAccount(saved); return@launch }
            settings.setActiveAccount(p.me.email)
            _phase.value = p
        }
    }

    private val _busy = MutableStateFlow(false)
    val busy: StateFlow<Boolean> = _busy.asStateFlow()

    private val _error = MutableStateFlow<String?>(null)
    val error: StateFlow<String?> = _error.asStateFlow()

    init {
        client.onSignedOut = {
            val p = _phase.value
            if (p is Phase.SignedIn) _phase.value = Phase.SignedOut(p.boot, tr("登录已过期，请重新登录"))
        }
        viewModelScope.launch {
            client.load()
            start()
        }
    }

    private var serverTried = false
    private var pendingVerifier: String? = null

    /** 从邀请链接（/invite/<code> 或 ?ref=<code>）进来的邀请码，预填到注册页，注册完成后清掉。 */
    private val _inviteCode = MutableStateFlow<String?>(null)
    val inviteCode: StateFlow<String?> = _inviteCode
    fun setInviteCode(code: String?) { _inviteCode.value = code?.trim()?.takeIf { it.length in 4..64 } }

    fun clearError() = _error.update { null }

    private suspend fun start() {
        // 构建时给了默认服务器就直接用（设置里仍可更换），否则让用户填写
        if (client.baseUrl.isEmpty() && !serverTried && app.lunaris.BuildConfig.DEFAULT_SERVER.isNotEmpty()) {
            serverTried = true
            client.setServer(app.lunaris.BuildConfig.DEFAULT_SERVER)
        }
        if (client.baseUrl.isEmpty()) {
            _phase.value = Phase.NeedServer()
            return
        }
        val boot = try {
            api.bootstrap()
        } catch (e: Exception) {
            _phase.value = Phase.NeedServer(tr("无法连接 {0}：{1}", client.baseUrl, e.userMessage()), client.baseUrl)
            return
        }
        if (!client.signedIn) {
            _phase.value = Phase.SignedOut(boot, adding = beforeAdd != null)
            return
        }
        loadSignedIn(boot)
    }

    private suspend fun loadSignedIn(boot: Bootstrap) {
        try {
            val me = api.me()
            if ((_phase.value as? Phase.SignedIn)?.me?.id != me.id) _plan.value = app.lunaris.net.PlanInfo()
            val models = runCatching { api.models() }.getOrDefault(emptyList())
            val orgs = runCatching { api.orgs() }.getOrDefault(emptyList())
            _phase.value = Phase.SignedIn(boot, me, models, orgs)
            beforeAdd = null
            client.currentTokens()?.let { t ->
                runCatching { settings.upsertAccount(app.lunaris.data.SavedAccount(me.email, client.baseUrl, t.accessToken, t.refreshToken, me.displayName)) }
            }
            client.onPlanError = { refreshPlan() }
            client.onPasswordRequired = { refreshMe() }
            client.onTeamLocked = { if (!_teamLocked.value) { _teamLocked.value = true; refreshOrgs() } }
            refreshPlan()
        } catch (e: ApiException) {
            if (e.status == 401) {
                client.setTokens(null)
                _phase.value = Phase.SignedOut(boot)
            } else {
                _phase.value = Phase.SignedOut(boot, e.userMessage())
            }
        } catch (e: Exception) {
            _phase.value = Phase.SignedOut(boot, e.userMessage())
        }
    }

    fun connect(url: String) = viewModelScope.launch {
        _busy.value = true
        client.setServer(url)
        _phase.value = Phase.Loading
        start()
        _busy.value = false
    }

    /** 修改密码：成功后令牌已在 api 里换成新的，重新加载当前用户（同时清掉“必须改密”状态）。失败回调错误文案。 */
    fun changePassword(old: String, new: String, onResult: (String?) -> Unit) = viewModelScope.launch {
        try {
            api.changePassword(old, new)
            val boot = (_phase.value as? Phase.SignedIn)?.boot ?: api.bootstrap()
            loadSignedIn(boot)
            onResult(null)
        } catch (e: Exception) {
            onResult(e.userMessage())
        }
    }

    fun changeServer() {
        viewModelScope.launch {
            // 添加账号时换服务器：原账号要保持登录
            if (beforeAdd != null) client.setTokens(null) else if (client.signedIn) api.logout()
            _phase.value = Phase.NeedServer()
        }
    }

    fun login(email: String, password: String, turnstile: String? = null) = auth { api.login(email.trim(), password, turnstile) }

    fun register(email: String, password: String, invite: String?, emailCode: String? = null, turnstile: String? = null) =
        auth { api.register(email.trim(), password, invite, emailCode?.trim(), turnstile) }

    fun loginWithCode(email: String, code: String) = auth { api.loginEmail(email.trim(), code.trim()) }

    /** 发验证码（register / login / reset）；回调返回 null 表示成功，否则是错误文案。 */
    fun sendCode(email: String, purpose: String, turnstile: String?, onResult: (String?) -> Unit) = viewModelScope.launch {
        try {
            if (purpose == "reset") api.forgotPassword(email.trim(), turnstile) else api.sendEmailCode(email.trim(), purpose, turnstile)
            onResult(null)
        } catch (e: Exception) { onResult(e.userMessage()) }
    }

    fun resetPassword(email: String, code: String, newPassword: String, onResult: (String?) -> Unit) = viewModelScope.launch {
        try { api.resetPassword(email.trim(), code.trim(), newPassword); onResult(null) } catch (e: Exception) { onResult(e.userMessage()) }
    }

    /** 系统浏览器完成 Google 授权后，通过 lunaris://oauth/callback?code=… 回到 App，用 PKCE verifier 换令牌。 */
    fun googleCallback(code: String?, error: String?) {
        val verifier = pendingVerifier
        pendingVerifier = null
        if (error != null) { _error.value = oauthError(error); return }
        if (code == null || verifier == null) return
        auth { api.oauthExchange(code, verifier) }
    }

    fun googleStartUrl(): String {
        val bytes = ByteArray(48).also { java.security.SecureRandom().nextBytes(it) }
        val flags = android.util.Base64.URL_SAFE or android.util.Base64.NO_PADDING or android.util.Base64.NO_WRAP
        val verifier = android.util.Base64.encodeToString(bytes, flags)
        val challenge = android.util.Base64.encodeToString(java.security.MessageDigest.getInstance("SHA-256").digest(verifier.toByteArray()), flags)
        pendingVerifier = verifier
        val ret = java.net.URLEncoder.encode("lunaris://oauth/callback", "UTF-8")
        return client.url("/auth/oauth/google/start") + "?platform=android&return=$ret&client_challenge=$challenge"
    }

    val turnstileWidgetUrl: String get() = client.url("/auth/turnstile/widget")

    private fun oauthError(code: String) = when (code) {
        "auth.oauth_cancelled" -> tr("已取消 Google 登录")
        "auth.oauth_email_unverified" -> tr("这个 Google 账号的邮箱未验证")
        "auth.oauth_domain_not_allowed" -> tr("这个邮箱域名不允许登录")
        "auth.oauth_link_required" -> tr("该邮箱已有账号：请先用密码登录，再到设置里绑定 Google")
        "auth.identity_taken" -> tr("这个 Google 账号已绑定到别的用户")
        else -> tr("Google 登录失败（{0}）", code)
    }

    private fun auth(block: suspend () -> app.lunaris.net.TokenPair) = viewModelScope.launch {
        val p = _phase.value as? Phase.SignedOut ?: return@launch
        _busy.value = true
        _error.value = null
        try {
            client.setTokens(block())
            _inviteCode.value = null
            loadSignedIn(api.bootstrap())
        } catch (e: ApiException) {
            if (e.code == "auth.pending_approval") _phase.value = p.copy(notice = e.message) else _error.value = e.userMessage()
        } catch (e: Exception) {
            _error.value = e.userMessage()
        } finally {
            _busy.value = false
        }
    }

    /** 退出当前账号；还有别的已保存账号就直接切过去，没有了才回到登录页。 */
    fun logout() = viewModelScope.launch {
        val p = _phase.value
        val active = settings.accountsFlow.first().second
        api.logout()
        endSession()
        if (active != null) settings.removeAccount(active)
        val rest = settings.accountsFlow.first().first
        if (rest.isNotEmpty()) switchAccount(rest.first())
        else if (p is Phase.SignedIn) _phase.value = Phase.SignedOut(p.boot)
    }

    /** 余额、套餐等变化后刷新（兑换成功、一次对话结束）。 */
    fun refreshMe() = viewModelScope.launch {
        val p = _phase.value as? Phase.SignedIn ?: return@launch
        runCatching { api.me() }.onSuccess { me -> _phase.update { (it as? Phase.SignedIn)?.copy(me = me) ?: it } }
    }

    fun setBalance(balance: Long) {
        _phase.update { p -> if (p is Phase.SignedIn) p.copy(me = p.me.copy(balance = balance)) else p }
        refreshPlan()
    }

    fun refreshOrgs() = viewModelScope.launch {
        runCatching { api.orgs() }.onSuccess { orgs ->
            _phase.update { (it as? Phase.SignedIn)?.copy(orgs = orgs) ?: it }
        }
    }

    fun switchOrg(orgId: String) = viewModelScope.launch {
        val p = _phase.value as? Phase.SignedIn ?: return@launch
        try {
            api.switchOrg(orgId)
            loadSignedIn(p.boot)
        } catch (e: Exception) {
            _error.value = e.userMessage()
        }
    }
}
