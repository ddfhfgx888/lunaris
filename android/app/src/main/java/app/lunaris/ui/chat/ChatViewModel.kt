package app.lunaris.ui.chat

import app.lunaris.i18n.tr
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import app.lunaris.data.ChatSync
import app.lunaris.data.MessageTree
import app.lunaris.data.SettingsStore
import app.lunaris.net.ChatItem
import app.lunaris.net.Citation
import app.lunaris.net.ReasoningInfo
import kotlinx.serialization.json.booleanOrNull
import app.lunaris.net.Connector
import app.lunaris.net.CreateChatReq
import app.lunaris.net.FileRef
import app.lunaris.net.LunarisApi
import app.lunaris.net.ModelInfo
import app.lunaris.net.Msg
import app.lunaris.net.MsgContent
import app.lunaris.net.NamedItem
import app.lunaris.net.PatchChatReq
import app.lunaris.net.SendReq
import app.lunaris.net.Skill
import app.lunaris.net.SseEvent
import app.lunaris.net.Step
import app.lunaris.net.setChatShared
import app.lunaris.net.userMessage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull

data class ChatUiState(
    val chats: List<ChatItem> = emptyList(),
    /** 所有端（网页 / 桌面 / 手机）的 Code 与远程控制会话，独立归类在 Code 专页中 */
    val codeChatsList: List<ChatItem> = emptyList(),
    val codeHubLoading: Boolean = false,
    val chatId: String? = null,
    val msgs: List<Msg> = emptyList(),
    val leaf: String? = null,
    val busy: Boolean = false,
    val error: String? = null,
    val models: List<ModelInfo> = emptyList(),
    val model: String = "",
    val search: Boolean = false,
    /** 联网搜索偏好（auto / on / off，来自 /me）；会话里点“联网搜索”只临时覆盖，不改偏好。 */
    val searchMode: String = "auto",
    val searchOverride: String? = null,
    /** 对话中自动生图（偏好 autoImageGen，默认开）：模型听出要画图时自己调用生图工具。 */
    val autoImageGen: Boolean = true,
    /** 当前对话要操作的电脑（远程控制）；null = 不用电脑。 */
    val deviceId: String? = null,
    /** 本会话的人格：inherit 跟随账号、off 本会话关闭、preset 临时用某个人格。 */
    val personaMode: String = "inherit",
    val personaPreset: String? = null,
    val personaName: String = "",
    val accountPersonaName: String = "",
    val persNickname: String = "",
    val persGreetingName: String = "",
    val persShowGreetingName: Boolean = true,
    val devices: List<app.lunaris.net.Device> = emptyList(),
    val remoteLevel: String = "off",
    val remoteNoticeSeen: Boolean = false,
    /** 首次选电脑时等用户确认的那台。 */
    val pendingDevice: String? = null,
    val sandbox: Boolean = false,
    val sandboxAvailable: Boolean = false,
    val temporary: Boolean = false,
    val files: List<FileRef> = emptyList(),
    val uploading: Boolean = false,
    val connectors: List<Connector> = emptyList(),
    val mcpIds: List<String> = emptyList(),
    val projects: List<NamedItem> = emptyList(),
    val assistants: List<NamedItem> = emptyList(),
    val projectId: String? = null,
    val assistantId: String? = null,
    val memoryOn: Boolean = true,
    val skills: List<Skill> = emptyList(),
    /** 从 Artifacts 总览点进来时，对话加载完成后要打开的 artifact */
    val openArtifact: String? = null,
    /** 思考强度（low / medium / high），只对支持的模型发送 */
    val effort: String = "auto",
    /** 最近用过的聊天模型 / 图片模型（最近的在前，最多 5 个）。 */
    val recentModels: List<String> = emptyList(),
    val recentImages: List<String> = emptyList(),
    val lockedModels: List<ModelInfo> = emptyList(),
    val imageModels: List<app.lunaris.net.MediaModel> = emptyList(),
    val img: app.lunaris.net.ImageGenOpts = app.lunaris.net.ImageGenOpts(),
    val localGens: List<app.lunaris.net.LocalGen> = emptyList(),
    val research: Boolean = false,
    val researchAvailable: Boolean = false,
    /** 工具调用确认：ask（每次询问）/ auto（自动放行） */
    val toolApproval: String = "ask",
    val transcribing: Boolean = false,
    /** chat / code：Code 模式下强制启用云端沙箱，对话单独归类 */
    val mode: String = "chat",
    /** 在 Code 模式下创建的对话 id（本机记录） */
    val codeChats: Set<String> = emptySet(),
    /** 从“创建新内容”等入口带入输入框的文字，输入框取走后清空 */
    val prefill: String? = null,
    /** 当前激活的特殊模式 / 模板胶囊（产物创建、Code 快捷模板、远程目录等） */
    val preset: ComposerPreset? = null,
    /** 没能发出、退回给用户的内容；输入框（或编辑框）取走后清空 */
    val returned: Returned? = null,
    val voiceLang: String = "auto",
    val notice: String? = null,
    /** 当前打开的对话的模式与 Code 配置 */
    val chatCode: app.lunaris.net.CodeCfg? = null,
    val codeRepo: String = "",
    val codeBranch: String = "",
    /** 已上传的压缩包（与 Git 仓库二选一）。 */
    val codeArchive: FileRef? = null,
    /** ask / auto / plan */
    val codePermission: String = "ask",
    val gitCfg: app.lunaris.net.GitCfg? = null,
    val gitOutput: String? = null,
    val gitBusy: Boolean = false,
    val memSearchHistory: Boolean = true,
    val memGenerate: Boolean = true,
    val memSensitive: Boolean = false,
    /** 各用途的默认模型（对话、标题、摘要、研究）：model 为空表示自动 */
    val defaults: Map<String, app.lunaris.net.DefaultModelItem> = emptyMap(),
    /** 当前打开对话的标题（子线程与项目主对话不在普通 chats 列表中，靠这里显示标题） */
    val chatTitle: String = "",
    /** 当前对话是否本人的；是否已共享给团队；是否能共享（团队空间里的普通对话）。 */
    val chatMine: Boolean = true,
    val chatShared: Boolean = false,
    val chatInTeam: Boolean = false,
    /** 子线程状态（running / idle / waiting / resolved），用于运行中自动轮询刷新 */
    val threadStatus: String? = null,
    /** 三端富内容公告列表（仅未关闭的生效公告） */
    val announcements: List<app.lunaris.net.Announcement> = emptyList(),
) {
    val currentModel: ModelInfo? get() = models.firstOrNull { it.id == model }
    val path: List<Msg> get() = MessageTree.pathTo(msgs, leaf)
    val empty: Boolean get() = leaf == null && msgs.isEmpty()
    val searchEffective: String get() = searchOverride ?: searchMode
    val currentTitle: String get() = (chats + codeChatsList).firstOrNull { it.id == chatId }?.title?.takeIf { it.isNotBlank() } ?: chatTitle
}

/** 输入框上方的特殊模式 / 模板胶囊：发送时在后台自动拼接 promptPrefix，输入框保持干净 */
data class ComposerPreset(
    val kind: String,         // "artifact" | "code" | "dir"
    val badge: String,
    val promptPrefix: String,
    val placeholder: String? = null,
)

/** [editId] 不为空：这是对那条消息的编辑，退回编辑框而不是输入框。 */
data class Returned(val text: String, val editId: String? = null, val preset: ComposerPreset? = null)

class ChatViewModel(private val api: LunarisApi, private val settings: SettingsStore) : ViewModel() {
    private val _state = MutableStateFlow(ChatUiState())
    val state: StateFlow<ChatUiState> = _state.asStateFlow()

    /** 每次生成结束后后端返回的最新余额。 */
    private val _balance = MutableSharedFlow<Long>(extraBufferCapacity = 4)
    val balance: SharedFlow<Long> = _balance.asSharedFlow()

    private var job: Job? = null
    private var pollJob: Job? = null
    /** 是否为用户主动点选过的模型；未主动点选时始终跟随服务端默认聊天模型，避免启动竞态永久锁定列表首位高价模型。 */
    private var userPickedModel: Boolean = false

    private fun pickSensibleDefault(models: List<ModelInfo>, defaults: Map<String, app.lunaris.net.DefaultModelItem>): String {
        val srv = defaults["chat"]?.model?.takeIf { it.isNotBlank() }
        if (srv != null && models.any { it.id == srv }) return srv
        val isLuxury = { id: String -> id.contains("fable", ignoreCase = true) || id.contains("astra", ignoreCase = true) }
        return (
            models.firstOrNull { it.minTier == "plus" && !isLuxury(it.id) }
                ?: models.firstOrNull { it.minTier == "free" }
                ?: models.firstOrNull { !isLuxury(it.id) }
                ?: models.firstOrNull()
            )?.id.orEmpty()
    }

    init {
        viewModelScope.launch {
            val s = settings.snapshot()
            // 旧版本启动竞态曾把列表首位（如 claude-fable-5.2）写入 K.model 但未写入 recentModels；仅认用户真正点选过的记录
            val explicitlyPicked = s.modelUserPicked || (s.model != null && s.model in s.recentModels)
            userPickedModel = explicitlyPicked
            // 清理旧版本误持久化的云端沙箱开关：沙箱应为单次对话开关（与网页端 / 桌面端一致）
            if (s.sandbox) settings.setSandbox(false)
            _state.update { st ->
                val saved = if (explicitlyPicked) s.model?.takeIf { id -> st.models.isEmpty() || st.models.any { it.id == id } } else null
                val nextModel = saved ?: if (st.models.isNotEmpty()) pickSensibleDefault(st.models, st.defaults) else st.model
                st.copy(recentModels = s.recentModels, recentImages = s.recentImages, remoteNoticeSeen = s.remoteNoticeSeen, sandbox = false, mcpIds = s.mcpIds, model = nextModel, effort = s.effort, mode = s.mode, codeChats = s.codeChats, voiceLang = s.voiceLang)
            }
        }
        refreshAll()
    }

    fun refreshAll() {
        viewModelScope.launch { loadChats() }
        viewModelScope.launch { runCatching { api.connectors() }.onSuccess { c -> _state.update { it.copy(connectors = c) } } }
        viewModelScope.launch { runCatching { api.projects() }.onSuccess { p -> _state.update { it.copy(projects = p) } } }
        viewModelScope.launch { runCatching { api.assistants() }.onSuccess { a -> _state.update { it.copy(assistants = a) } } }
        loadDevices()
        viewModelScope.launch { runCatching { api.me() }.onSuccess { me ->
            val p = me.preferences
            val pers = p?.personalization
            _state.update {
                it.copy(
                    autoImageGen = p?.autoImageGen ?: true,
                    searchMode = p?.searchMode?.takeIf { m -> m in setOf("auto", "on", "off") } ?: "auto",
                    toolApproval = p?.toolApproval ?: "ask",
                    memSearchHistory = p?.searchHistory ?: true,
                    memGenerate = p?.generateFromChats ?: true,
                    memSensitive = p?.includeSensitive ?: false,
                    accountPersonaName = pers?.personaName ?: it.accountPersonaName,
                    persNickname = pers?.nickname ?: it.persNickname,
                    persGreetingName = pers?.greetingName ?: it.persGreetingName,
                    persShowGreetingName = pers?.showGreetingName ?: it.persShowGreetingName,
                )
            }
        } }
        loadAccountPersona()
        viewModelScope.launch {
            runCatching { api.defaultModels() }.onSuccess { d ->
                _state.update { st ->
                    val nextModel = if (!userPickedModel && st.models.isNotEmpty()) {
                        pickSensibleDefault(st.models, d)
                    } else if (st.models.isNotEmpty() && st.models.none { it.id == st.model }) {
                        pickSensibleDefault(st.models, d)
                    } else st.model
                    st.copy(defaults = d, model = nextModel)
                }
            }
        }
        viewModelScope.launch { runCatching { api.memoryList() }.onSuccess { m -> _state.update { it.copy(memoryOn = m.enabled) } } }
        loadAnnouncements()
    }

    fun loadAnnouncements() {
        viewModelScope.launch {
            runCatching { api.announcements("android") }
                .onSuccess { list -> _state.update { it.copy(announcements = list.filterNot { a -> a.dismissed }) } }
        }
    }

    fun dismissAnnouncement(id: String) {
        _state.update { s -> s.copy(announcements = s.announcements.filterNot { it.id == id }) }
        viewModelScope.launch { runCatching { api.dismissAnnouncement(id) } }
    }

    /** 重新向服务器要一遍模型列表（后台改了模型、切换组织或回到前台后保持一致）。 */
    fun refreshModels() {
        viewModelScope.launch {
            // 默认模型也一起刷新：未主动选模型或当前模型被停用时，切到服务端默认聊天模型
            runCatching { api.defaultModels() }.onSuccess { d ->
                _state.update { st ->
                    val nextModel = if (!userPickedModel && st.models.isNotEmpty()) pickSensibleDefault(st.models, d) else st.model
                    st.copy(defaults = d, model = nextModel)
                }
            }
            runCatching { api.modelsWithLocked() }
                .onSuccess { all -> _state.update { it.copy(lockedModels = all.filter { m -> m.locked }) }; setModels(all.filterNot { m -> m.locked }) }
                .onFailure { runCatching { api.models() }.onSuccess { setModels(it) } }
            runCatching { api.imageModels() }.onSuccess { im -> _state.update { it.copy(imageModels = im) } }
            runCatching { api.announcements("android") }
                .onSuccess { list -> _state.update { it.copy(announcements = list.filterNot { a -> a.dismissed }) } }
        }
    }

    fun setModels(models: List<ModelInfo>) {
        _state.update { s ->
            val keep = userPickedModel && models.any { it.id == s.model }
            val next = if (keep) s.model else pickSensibleDefault(models, s.defaults)
            s.copy(models = models, model = next)
        }
    }

    fun selectModel(id: String) {
        userPickedModel = true
        val recents = (listOf(id) + _state.value.recentModels).distinct().take(5)
        _state.update { it.copy(model = id, recentModels = recents) }
        viewModelScope.launch { settings.setModel(id, userPicked = true); settings.setRecent(false, recents) }
    }

    /** 选了图片生成模型：同样记进“最近使用”。 */
    fun rememberImageModel(id: String) {
        val recents = (listOf(id) + _state.value.recentImages).distinct().take(5)
        _state.update { it.copy(recentImages = recents) }
        viewModelScope.launch { settings.setRecent(true, recents) }
    }

    fun setMode(m: String) {
        if (_state.value.mode == m) return
        _state.update { it.copy(mode = m) }
        viewModelScope.launch { settings.setMode(m); loadChats() }
        newChat(keepTemporary = _state.value.chatId == null)
    }

    fun setVoiceLang(v: String) = _state.update { it.copy(voiceLang = v) }

    fun setPrefill(text: String?) = _state.update { it.copy(prefill = text) }

    fun setPreset(preset: ComposerPreset?) = _state.update { it.copy(preset = preset) }

    fun clearPreset() = _state.update { it.copy(preset = null) }

    /** 登录已过期时界面正在离开：先不取，重新登录后再放回输入框。 */
    fun takeReturned(): Returned? {
        val r = _state.value.returned ?: return null
        if (!api.client.signedIn) return null
        _state.update { it.copy(returned = null) }
        return r
    }

    /** “+”面板里点“联网搜索”：自动 → 开启 → 关闭 循环，只对当前会话生效；等于偏好时视为没有覆盖。 */
    fun cycleSearch() = _state.update { s ->
        val next = when (s.searchOverride ?: s.searchMode) { "auto" -> "on"; "on" -> "off"; else -> "auto" }
        s.copy(searchOverride = next.takeIf { it != s.searchMode })
    }

    fun loadAccountPersona() {
        viewModelScope.launch {
            runCatching { api.personalization() }.onSuccess { p ->
                _state.update {
                    it.copy(
                        accountPersonaName = p.persona?.name.orEmpty(),
                        persNickname = p.nickname,
                        persGreetingName = p.greetingName,
                        persShowGreetingName = p.showGreetingName,
                    )
                }
            }
        }
    }

    /** 会话内换人格；已有对话马上保存，新对话等创建后再保存。 */
    fun setPersona(mode: String, presetId: String? = null, name: String = "") {
        _state.update { it.copy(personaMode = mode, personaPreset = presetId, personaName = name) }
        val chatId = _state.value.chatId ?: return
        viewModelScope.launch {
            runCatching { api.patchChat(chatId, app.lunaris.net.PatchChatReq(persona = app.lunaris.net.PersonaPatch(mode, presetId))) }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun loadDevices() {
        viewModelScope.launch {
            runCatching { api.devices() }.onSuccess { r -> _state.update { it.copy(devices = r.data, remoteLevel = r.remote.level) } }
        }
    }

    /** 选 / 取消电脑。第一次选要先让用户看到“文件内容会经服务器转给模型供应商”的提示。 */
    fun selectDevice(id: String?) {
        val s = _state.value
        if (id != null && !s.remoteNoticeSeen) { _state.update { it.copy(pendingDevice = id) }; return }
        applyDevice(id)
    }

    fun confirmPendingDevice() {
        val id = _state.value.pendingDevice ?: return
        _state.update { it.copy(pendingDevice = null, remoteNoticeSeen = true) }
        viewModelScope.launch { settings.setRemoteNoticeSeen() }
        applyDevice(id)
    }

    fun cancelPendingDevice() = _state.update { it.copy(pendingDevice = null) }

    private fun applyDevice(id: String?) {
        val chatId = _state.value.chatId
        _state.update { it.copy(deviceId = id) }
        // 已有对话：马上绑定 / 解绑，下次打开还在
        if (chatId != null) viewModelScope.launch {
            runCatching { api.patchChat(chatId, app.lunaris.net.PatchChatReq(deviceId = id ?: "")) }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun setAutoImageGen(on: Boolean) {
        val old = _state.value.autoImageGen
        _state.update { it.copy(autoImageGen = on) }
        viewModelScope.launch {
            runCatching { api.putPrefs(kotlinx.serialization.json.buildJsonObject { put("autoImageGen", kotlinx.serialization.json.JsonPrimitive(on)) }) }
                .onFailure { e -> _state.update { it.copy(autoImageGen = old, error = e.userMessage()) } }
        }
    }

    /** 设置里改偏好（PUT /me/preferences { searchMode }），失败时回滚。 */
    fun setSearchMode(mode: String) {
        val old = _state.value.searchMode
        _state.update { it.copy(searchMode = mode, searchOverride = null) }
        viewModelScope.launch {
            runCatching { api.putPrefs(kotlinx.serialization.json.buildJsonObject { put("searchMode", kotlinx.serialization.json.JsonPrimitive(mode)) }) }
                .onFailure { e -> _state.update { it.copy(searchMode = old, error = e.userMessage()) } }
        }
    }

    /** 云端沙箱仅作用于当前对话，不跨会话持久化（与网页端 / 桌面端一致）。 */
    fun toggleSandbox() {
        _state.update { it.copy(sandbox = !it.sandbox) }
    }

    fun clearSandbox() = _state.update { it.copy(sandbox = false) }
    fun clearResearch() = _state.update { it.copy(research = false) }
    fun resetSearchToAuto() = _state.update { s -> s.copy(searchOverride = if (s.searchMode == "auto") null else "auto") }

    fun toggleConnector(id: String) {
        val cur = _state.value.mcpIds
        val next = if (id in cur) cur - id else cur + id
        _state.update { it.copy(mcpIds = next) }
        viewModelScope.launch { settings.setMcpIds(next) }
    }

    fun toggleMemory() {
        val v = !_state.value.memoryOn
        _state.update { it.copy(memoryOn = v) }
        viewModelScope.launch { runCatching { api.setMemory(v) }.onFailure { e -> _state.update { it.copy(error = e.userMessage(), memoryOn = !v) } } }
    }

    fun loadSkills() {
        viewModelScope.launch { runCatching { api.skillList() }.onSuccess { k -> _state.update { it.copy(skills = k) } } }
    }

    fun toggleSkill(id: String, on: Boolean) {
        _state.update { s -> s.copy(skills = s.skills.map { if (it.id == id) it.copy(enabled = on) else it }) }
        viewModelScope.launch { runCatching { api.setSkillEnabled(id, on) }.onFailure { e -> _state.update { it.copy(error = e.userMessage()) } } }
    }

    fun requestArtifact(identifier: String) = _state.update { it.copy(openArtifact = identifier) }

    fun consumeArtifact() = _state.update { it.copy(openArtifact = null) }

    fun setFeatures(research: Boolean, sandbox: Boolean = false) = _state.update {
        it.copy(
            researchAvailable = research,
            research = it.research && research,
            sandboxAvailable = sandbox,
            sandbox = it.sandbox && sandbox,
        )
    }

    fun setEffort(v: String) {
        _state.update { it.copy(effort = v) }
        viewModelScope.launch { settings.setEffort(v) }
    }

    fun toggleResearch() = _state.update { it.copy(research = !it.research) }

    fun setToolApproval(mode: String) {
        val old = _state.value.toolApproval
        _state.update { it.copy(toolApproval = mode) }
        viewModelScope.launch {
            runCatching { api.setToolApproval(mode) }.onFailure { e -> _state.update { it.copy(toolApproval = old, error = e.userMessage()) } }
        }
    }

    /** 服务端根地址（用于 Live2D 舞台等安全内嵌视图）。 */
    val serverBaseUrl: String get() = api.client.baseUrl

    /** 把录音交给服务端识别，成功后回调识别出的文字；传入 onError 时把错误直接交回调用方（如 Live 语音）。 */
    fun dictate(name: String, mime: String, bytes: ByteArray, onError: ((String) -> Unit)? = null, onText: (String) -> Unit) {
        viewModelScope.launch {
            _state.update { it.copy(transcribing = true) }
            try {
                val v = _state.value.voiceLang
                // 服务端只收“zh”或“zh-CN”这种形式。鸿蒙等系统的默认语言标签带文字，如 zh-Hans-CN，会被拒绝，
                // 所以只取主语言（zh / en）；取不到、或服务端仍说语言不对时，就不带语言让服务端自动识别。
                val lang = voiceLanguageCode(v)
                val text = try {
                    api.transcribe(name, mime, bytes, lang)
                } catch (e: app.lunaris.net.ApiException) {
                    if (lang.isNotEmpty() && e.status == 400 && e.message?.contains("language") == true) api.transcribe(name, mime, bytes, "") else throw e
                }
                onText(text)
            } catch (e: Exception) {
                val msg = e.userMessage()
                if (onError != null) onError(msg) else _state.update { it.copy(error = msg) }
            } finally {
                _state.update { it.copy(transcribing = false) }
            }
        }
    }

    fun toggleTemporary() = _state.update { it.copy(temporary = !it.temporary) }

    fun pickProject(id: String?) = _state.update { s ->
        val m = s.projects.firstOrNull { it.id == id }?.defaultModel
        s.copy(projectId = id, model = if (m != null && s.models.any { it.id == m }) m else s.model)
    }

    fun pickAssistant(id: String?) = _state.update { s ->
        val m = s.assistants.firstOrNull { it.id == id }?.defaultModel
        s.copy(assistantId = id, model = if (m != null && s.models.any { it.id == m }) m else s.model)
    }

    /** 记忆相关的布尔偏好：searchHistory / generateFromChats / includeSensitive。 */
    fun setMemPref(key: String, on: Boolean) {
        fun show(v: Boolean) = _state.update { when (key) { "searchHistory" -> it.copy(memSearchHistory = v); "generateFromChats" -> it.copy(memGenerate = v); else -> it.copy(memSensitive = v) } }
        show(on)
        viewModelScope.launch {
            runCatching { api.putPrefs(kotlinx.serialization.json.buildJsonObject { put(key, kotlinx.serialization.json.JsonPrimitive(on)) }) }
                .onFailure { e -> show(!on); _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    /** 设置某个用途的默认模型；slug 为空表示恢复自动选择。 */
    fun setDefaultModel(kind: String, slug: String) {
        viewModelScope.launch {
            runCatching {
                api.putPrefs(kotlinx.serialization.json.buildJsonObject {
                    put("defaultModels", kotlinx.serialization.json.buildJsonObject { put(kind, kotlinx.serialization.json.JsonPrimitive(slug)) })
                })
                api.defaultModels()
            }.onSuccess { d ->
                _state.update { it.copy(defaults = d) }
                if (kind == "chat" && slug.isNotEmpty()) selectModel(slug)
            }.onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun importMemories(text: String) {
        viewModelScope.launch {
            runCatching { api.importMemories(text) }
                .onSuccess { r -> _state.update { it.copy(notice = tr("导入 {0} 条，跳过 {1} 条", r.imported, r.skipped)) }; refreshAll() }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun setCodeRepo(v: String) = _state.update { it.copy(codeRepo = v, codeArchive = if (v.isNotBlank()) null else it.codeArchive) }

    /** 压缩包作为 Code 工作目录：先上传，会话创建时带 code.archiveFileId。选了压缩包就清掉 Git 仓库。 */
    fun pickArchive(name: String, mime: String, bytes: ByteArray) {
        if (bytes.size > 20 * 1024 * 1024) { _state.update { it.copy(error = tr("压缩包不能超过 20MB，请精简后再传（删掉 node_modules、构建产物），或改用 Git 仓库")) }; return }
        viewModelScope.launch {
            _state.update { it.copy(uploading = true, error = null) }
            try {
                val f = api.upload(name, mime, bytes)
                _state.update { it.copy(codeArchive = FileRef(f.id, f.name, f.mime), codeRepo = "", codeBranch = "") }
            } catch (e: Exception) {
                _state.update { it.copy(error = e.userMessage()) }
            } finally {
                _state.update { it.copy(uploading = false) }
            }
        }
    }

    fun clearArchive() = _state.update { it.copy(codeArchive = null) }
    fun setCodeBranch(v: String) = _state.update { it.copy(codeBranch = v) }
    fun setCodePermission(v: String) = _state.update { it.copy(codePermission = v) }

    fun loadGit() {
        viewModelScope.launch { runCatching { api.gitCfg() }.onSuccess { g -> _state.update { it.copy(gitCfg = g) } } }
    }

    fun saveGit(username: String, token: String?, name: String, email: String) {
        viewModelScope.launch {
            runCatching { api.putGit(app.lunaris.net.GitIn(username, token, name, email)); api.gitCfg() }
                .onSuccess { g -> _state.update { it.copy(gitCfg = g, notice = tr("已保存 Git 凭据")) } }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    /** 在 Code 会话的沙箱里执行 git 操作，输出原样显示（命令失败也是 200，ok=false）。 */
    fun runGit(action: String, message: String? = null, branch: String? = null) {
        val cid = _state.value.chatId ?: return
        viewModelScope.launch {
            _state.update { it.copy(gitBusy = true) }
            runCatching { api.git(cid, app.lunaris.net.GitReq(action, message, branch)) }
                .onSuccess { r -> _state.update { it.copy(gitOutput = (if (r.ok) "" else tr("失败\n")) + r.output + (if (r.truncated) tr("\n…（输出已截断）") else "")) } }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
            _state.update { it.copy(gitBusy = false) }
        }
    }

    fun clearNotice() = _state.update { it.copy(notice = null) }

    fun shareArtifact(identifier: String, email: String) {
        val cid = _state.value.chatId ?: return
        viewModelScope.launch {
            runCatching { api.shareArtifact(cid, identifier, email.trim()) }
                .onSuccess { _state.update { it.copy(notice = tr("已分享给 {0}", email.trim())) } }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    /** 朗读一段回复：向服务端合成 MP3，成功后交给播放器。 */
    fun speak(text: String, onAudio: (ByteArray) -> Unit, onFallback: ((String) -> Unit)? = null) {
        viewModelScope.launch {
            runCatching { api.speech(text.trim().take(4000)) }
                .onSuccess { b -> runCatching { onAudio(b) }.onFailure { if (onFallback != null) onFallback(text) else _state.update { it.copy(error = tr("这段语音无法播放")) } } }
                .onFailure { e -> if (onFallback != null) onFallback(text) else _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun clearError() = _state.update { it.copy(error = null) }

    fun refreshCodeHub() {
        viewModelScope.launch {
            _state.update { it.copy(codeHubLoading = true) }
            try {
                runCatching { api.chatsByMode("code") }.onSuccess { list -> _state.update { it.copy(codeChatsList = list) } }
                runCatching { api.projects() }.onSuccess { p -> _state.update { it.copy(projects = p) } }
                runCatching { api.devices() }.onSuccess { r -> _state.update { it.copy(devices = r.data, remoteLevel = r.remote.level) } }
            } finally {
                _state.update { it.copy(codeHubLoading = false) }
            }
        }
    }

    /** 从独立的 Code / 远程控制专页新建会话：支持指定项目、远程电脑，以及直接发送首条任务指令。 */
    fun startCodeSession(projectId: String? = null, deviceId: String? = null, prompt: String? = null) {
        newChat(keepTemporary = false)
        _state.update { st ->
            st.copy(
                mode = "code",
                projectId = projectId,
                deviceId = deviceId,
                remoteNoticeSeen = if (deviceId != null) true else st.remoteNoticeSeen,
                pendingDevice = null,
                error = null,
            )
        }
        viewModelScope.launch {
            settings.setMode("code")
            if (deviceId != null) settings.setRemoteNoticeSeen()
        }
        val text = prompt?.trim().orEmpty()
        if (text.isNotEmpty()) {
            send(text)
        }
    }

    private suspend fun loadChats() {
        runCatching { api.chatsByMode("chat") }.onSuccess { c -> _state.update { it.copy(chats = c) } }
        runCatching { api.chatsByMode("code") }.onSuccess { c -> _state.update { it.copy(codeChatsList = c) } }
    }

    /** 正在加载中的历史对话；点“新对话”或打开别的对话时要取消，否则晚到的结果会把界面切回旧对话。 */
    private var openJob: Job? = null
    private var settleJob: Job? = null

    fun open(id: String) {
        stop()
        pollJob?.cancel()
        pollJob = null
        openJob?.cancel()
        openJob = viewModelScope.launch {
            try {
                val c = api.chat(id)
                val resolvedLeaf = c.currentLeafId ?: c.messages.lastOrNull()?.id
                _state.update {
                    it.copy(
                        chatId = id, chatTitle = c.title, threadStatus = c.threadStatus,
                        chatMine = c.mine, chatShared = c.teamShared, chatInTeam = c.team && c.mode == "chat" && c.kind == "chat",
                        deviceId = c.deviceId, personaMode = c.persona?.mode ?: "inherit",
                        personaPreset = c.persona?.presetId?.takeIf { p -> p.isNotBlank() },
                        personaName = c.persona?.name.orEmpty(), msgs = c.messages, leaf = resolvedLeaf,
                        error = null, files = emptyList(), temporary = false, sandbox = false, research = false, searchOverride = null, mode = c.mode,
                        chatCode = c.code, projectId = c.projectId ?: it.projectId, gitOutput = null,
                    )
                }
                if (c.threadStatus == "running") startThreadPoll(id)
                else if (ChatSync.generating(c.messages)) settle(id) // 还在别处生成，或服务器重启后尚未收尾
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { it.copy(error = e.userMessage()) }
            }
        }
    }

    private fun startThreadPoll(id: String) {
        pollJob?.cancel()
        pollJob = viewModelScope.launch {
            while (true) {
                kotlinx.coroutines.delay(2000)
                if (_state.value.chatId != id || _state.value.busy) break
                val c = runCatching { api.chat(id) }.getOrNull() ?: continue
                if (_state.value.chatId != id) break
                val resolvedLeaf = c.currentLeafId ?: c.messages.lastOrNull()?.id
                _state.update {
                    if (it.chatId == id) it.copy(chatTitle = c.title, threadStatus = c.threadStatus, msgs = c.messages, leaf = resolvedLeaf) else it
                }
                if (c.threadStatus != "running") break
            }
        }
    }

    private suspend fun reload(id: String) {
        runCatching { api.chat(id) }.onSuccess { c ->
            val resolvedLeaf = c.currentLeafId ?: c.messages.lastOrNull()?.id
            _state.update { if (it.chatId == id) it.copy(chatTitle = c.title, threadStatus = c.threadStatus, msgs = c.messages, leaf = resolvedLeaf) else it }
        }
    }

    /** 发送结束后与服务端对齐：连不上就隔一会儿再试，直到这条对话没有仍在生成的回答。 */
    private fun settle(id: String) {
        settleJob?.cancel()
        settleJob = viewModelScope.launch {
            for (i in 1..90) {
                kotlinx.coroutines.delay((i * 1500L).coerceAtMost(10_000))
                val s = _state.value
                if (s.chatId != id || s.busy) return@launch
                val c = fetch(id) ?: continue
                applyServer(id, c)
                if (!ChatSync.generating(c.messages)) return@launch
            }
        }
    }

    private suspend fun fetch(id: String): app.lunaris.net.ChatDetail? = try {
        kotlinx.coroutines.withTimeoutOrNull(8000) { api.chat(id) }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        null
    }

    private fun applyServer(id: String, c: app.lunaris.net.ChatDetail) = _state.update {
        if (it.chatId != id) it
        else it.copy(chatTitle = c.title, threadStatus = c.threadStatus, msgs = ChatSync.mergeServer(it.msgs, c.messages), leaf = c.currentLeafId ?: c.messages.lastOrNull()?.id)
    }

    /**
     * 一次发送结束（正常、停止或出错）：不再显示“思考中”；服务端没有收到的，把文字和附件退回给用户。
     * [cause] 为空且 [stopped] 为假表示正常结束。
     */
    private suspend fun closeOut(id: String, s0: ChatUiState, back: Returned?, started: Boolean, stopped: Boolean, cause: Throwable?, broken: Boolean) {
        val why = if (cause is app.lunaris.net.ApiException) cause.userMessage() else tr("连接中断，回答可能不完整")
        _state.update { if (it.chatId == id) it.copy(msgs = ChatSync.endStreaming(it.msgs, stopped, why)) else it }
        // 明确没有送达（连不上，或服务端拒绝）：马上退回，不用再问服务端
        val refused = !started && (cause is app.lunaris.net.ApiException || cause is java.net.ConnectException || cause is java.net.UnknownHostException)
        val server = if (refused) null else fetch(id)
        val received = started || (server != null && ChatSync.hasNew(server.messages, s0.msgs.mapTo(HashSet()) { it.id }))
        if (server != null && received) applyServer(id, server)
        if (!received) _state.update {
            if (it.chatId != id) it
            else it.copy(msgs = ChatSync.dropTemp(it.msgs), leaf = s0.leaf, files = if (back != null && back.editId == null) s0.files + it.files else it.files,
                preset = back?.preset ?: it.preset,
                returned = back, error = cause?.userMessage() ?: if (broken) tr("连接中断，请重试") else null)
        }
        if (server == null || ChatSync.generating(server.messages)) settle(id)
    }

    fun newChat(keepTemporary: Boolean = false) {
        stop()
        pollJob?.cancel()
        pollJob = null
        openJob?.cancel()
        openJob = null
        _state.update { it.copy(chatCode = null, gitOutput = null, chatId = null, chatTitle = "", chatMine = true, chatShared = false, chatInTeam = false, threadStatus = null, msgs = emptyList(), leaf = null, error = null, files = emptyList(), preset = null, temporary = keepTemporary && it.temporary, projectId = null, assistantId = null, deviceId = null, sandbox = false, research = false, searchOverride = null, personaMode = "inherit", personaPreset = null, personaName = "") }
    }

    fun stop() {
        job?.cancel()
        job = null
        val cid = _state.value.chatId
        if (!cid.isNullOrBlank()) {
            viewModelScope.launch {
                runCatching { api.client.call<Unit, Unit>("/chats/$cid/stop", io.ktor.http.HttpMethod.Post, null) }
            }
        }
    }

    fun attach(name: String, mime: String, bytes: ByteArray) {
        viewModelScope.launch {
            _state.update { it.copy(uploading = true, error = null) }
            try {
                val f = api.upload(name, mime, bytes)
                AttachmentPreviewCache.putBytes(f.id, f.name, f.mime, bytes)
                _state.update { it.copy(files = it.files + FileRef(f.id, f.name, f.mime)) }
            } catch (e: Exception) {
                _state.update { it.copy(error = e.userMessage()) }
            } finally {
                _state.update { it.copy(uploading = false) }
            }
        }
    }

    fun removeFile(id: String) = _state.update { it.copy(files = it.files.filterNot { f -> f.id == id }) }

    /** 新消息：parentId/root 都不传；编辑：parentId = 原消息的父节点（第一条消息用 root）；重新生成：text 为空、parentId = 用户消息。 */
    /** 打开 / 关闭“生成图片”模式；打开时默认选用户的默认图片模型。 */
    fun toggleImageMode() = _state.update { s ->
        val on = !s.img.on
        val model = s.img.model ?: s.imageModels.firstOrNull { !it.locked && it.id == s.defaults["image"]?.model }?.id ?: s.imageModels.firstOrNull { !it.locked }?.id
        s.copy(img = s.img.copy(on = on, model = model))
    }

    fun setImageOpts(o: app.lunaris.net.ImageGenOpts) = _state.update { it.copy(img = o) }

    /** 图库里的“用此提示词再生成”：打开生成图片模式，填入原来的模型与参数，提示词放进输入框，由用户自己发送。 */
    fun prefillImage(g: app.lunaris.net.Generation) {
        newChat()
        val p = g.params
        _state.update { it.copy(img = app.lunaris.net.ImageGenOpts(true, g.model.ifBlank { null }, p?.aspectRatio, p?.size, p?.quality, p?.n ?: 1), prefill = g.prompt, mode = "chat") }
    }

    /** 生成图片：没有对话时先建一个，再 POST /generations，结果卡片显示在对话里。 */
    fun sendImage(prompt: String) {
        val s0 = _state.value
        if (prompt.isBlank() || s0.busy) return
        // 参考图：“+”里加进来的图片随生成请求一起发出（只发图片，且模型要支持）
        val refs = s0.files.filter { it.mime.startsWith("image/") }
        val spec = s0.imageModels.firstOrNull { it.id == s0.img.model }?.media
        if (refs.isNotEmpty() && spec?.supportsRefImages != true) {
            _state.update { it.copy(error = tr("这个图片模型不支持参考图，请换一个模型，或先移除图片")) }
            return
        }
        if (refs.size > (spec?.maxRefImages ?: 0).coerceAtLeast(1)) {
            _state.update { it.copy(error = tr("这个模型最多支持 {0} 张参考图，请先移除多余的", spec?.maxRefImages ?: 1)) }
            return
        }
        viewModelScope.launch {
            _state.update { it.copy(busy = true, error = null) }
            try {
                val cid = s0.chatId ?: api.createChat(CreateChatReq(title = prompt.take(40), isTemporary = s0.temporary, projectId = s0.projectId))
                    .also { created -> _state.update { it.copy(chatId = created) } }
                val o = s0.img
                val r = api.createGeneration(
                    app.lunaris.net.GenReq(model = o.model, prompt = prompt, params = app.lunaris.net.GenParams(o.n, o.ratio, o.size, o.quality), chatId = cid, projectId = s0.projectId, referenceFileIds = refs.map { it.id })
                )
                _state.update { it.copy(files = emptyList()) }
                // 服务端会把这一轮（提示词 + 结果卡）写进对话，重新拉取即可；没写进去的旧服务端才用本地卡片兜底
                _state.update { it.copy(localGens = it.localGens + app.lunaris.net.LocalGen(cid, prompt, r.id)) }
                reload(cid)
                if (s0.chatId == null) loadChats()
            } catch (e: Exception) {
                _state.update { it.copy(error = e.userMessage()) }
            } finally {
                _state.update { it.copy(busy = false) }
            }
        }
    }

    fun send(text: String, parentId: String? = null, root: Boolean = false, branch: Boolean = false, editId: String? = null) {
        val s0 = _state.value
        if (s0.busy || s0.model.isEmpty()) return
        val sendFiles = if (branch || root) emptyList() else s0.files
        val activePreset = if (!branch && !root) s0.preset else null
        val regenerate = text.isEmpty() && sendFiles.isEmpty()
        if (regenerate && parentId == null) return
        val actualText = if (activePreset != null) {
            val prefix = activePreset.promptPrefix
            when {
                text.isBlank() -> prefix.trimEnd()
                prefix.endsWith("\n") || prefix.endsWith("：") || prefix.endsWith(": ") -> prefix + text
                else -> "$prefix\n$text"
            }
        } else text
        val back = if (regenerate) null else Returned(text, editId, activePreset)

        settleJob?.cancel()
        // 同步置 busy=true，确保 LiveVoiceOverlay 等观察者在首帧不会把尚在排队的请求误判为已结束
        _state.update { it.copy(busy = true, error = null, preset = if (activePreset != null) null else it.preset) }
        job = viewModelScope.launch {
            var chatId = s0.chatId
            var started = false
            var ended = false
            try {
                val cid: String = chatId ?: api.createChat(
                    CreateChatReq(
                        isTemporary = s0.temporary, projectId = s0.projectId, assistantId = s0.assistantId,
                        mode = if (s0.mode == "code") "code" else null,
                        // 在项目里开的 Code 会话不传配置，服务端会沿用项目保存的 Code 环境
                        code = if (s0.mode == "code" && s0.projectId == null) {
                            if (s0.codeArchive != null) app.lunaris.net.CodeCfg("cloud", permission = s0.codePermission, archiveFileId = s0.codeArchive.id)
                            else app.lunaris.net.CodeCfg("cloud", s0.codeRepo.trim().ifBlank { null }, s0.codeBranch.trim().ifBlank { null }, s0.codePermission)
                        } else null,
                    )
                ).also { created -> _state.update { it.copy(chatId = created) } }
                chatId = cid
                // 新对话里先选了人格：对话创建后补一次保存
                if (s0.chatId == null && s0.personaMode != "inherit") runCatching {
                    api.patchChat(cid, app.lunaris.net.PatchChatReq(persona = app.lunaris.net.PersonaPatch(s0.personaMode, s0.personaPreset)))
                }
                // 乐观显示：先放临时消息，message.start 后换成真实 id
                val userParent = if (root) null else (if (branch) parentId else s0.leaf)
                val tmpU = Msg(ChatSync.TMP_U, userParent, "user", MsgContent(text = actualText, files = sendFiles))
                val tmpA = Msg(ChatSync.TMP_A, if (regenerate) parentId else ChatSync.TMP_U, "assistant", MsgContent(steps = emptyList(), citations = emptyList()), status = "streaming")
                _state.update { it.copy(msgs = ChatSync.dropTemp(it.msgs) + (if (regenerate) listOf(tmpA) else listOf(tmpU, tmpA)), leaf = ChatSync.TMP_A, files = if (sendFiles.isEmpty()) it.files else emptyList()) }

                val searchEffective = s0.searchOverride ?: s0.searchMode
                val tools = buildList {
                    if (searchEffective == "on") add("web_search")
                    if (s0.sandbox && s0.sandboxAvailable && s0.mode != "code") add("sandbox")
                    if (s0.img.on) add("generate_image")
                }
                val imgParamsReq = if (s0.img.on) {
                    app.lunaris.net.ImageParamsReq(
                        n = s0.img.n.takeIf { it > 1 },
                        size = s0.img.size,
                        aspectRatio = s0.img.ratio,
                        quality = s0.img.quality,
                    ).takeIf { it.n != null || it.size != null || it.aspectRatio != null || it.quality != null }
                } else null
                val req = SendReq(
                    text = actualText,
                    model = s0.model,
                    parentId = if (branch || regenerate) parentId else null,
                    root = root,
                    tools = tools,
                    fileIds = sendFiles.map { it.id },
                    mcpIds = s0.mcpIds.filter { id -> s0.connectors.any { it.id == id } },
                    effort = s0.currentModel?.effectiveEffort(s0.effort)?.takeIf { it.isNotEmpty() },
                    research = if (s0.research && s0.researchAvailable) true else null,
                    search = searchEffective,
                    deviceId = s0.deviceId,
                    imageModel = if (s0.img.on) s0.img.model?.takeIf { it.isNotBlank() } else s0.defaults["image"]?.takeIf { it.source == "user" }?.model?.takeIf { it.isNotBlank() },
                    imageParams = imgParamsReq,
                )
                var aId = ChatSync.TMP_A
                api.send(cid, req) { ev ->
                    if (ev.event == "message.start") started = true
                    if (ev.event == "message.end") ended = true
                    aId = handle(ev, aId)
                }
                closeOut(cid, s0, back, started, stopped = false, cause = null, broken = !ended)
            } catch (e: Exception) {
                val id = chatId
                if (e is CancellationException && !coroutineContext[Job]!!.isActive) {
                    // 用户点了停止或离开了这条对话：本协程已取消，用新协程收尾
                    if (id != null) viewModelScope.launch { closeOut(id, s0, back, started, stopped = true, cause = null, broken = false) }
                    else _state.update { if (it.chatId == null && it.returned == null) it.copy(returned = back) else it }
                    throw e
                }
                // 压缩包本身有问题时清掉来源，沙箱不可用则保留以便稍后重试
                val archiveBad = e is app.lunaris.net.ApiException && (e.code == "code.archive_invalid" || e.code == "code.archive_too_large" || e.code == "file.not_found")
                if (archiveBad) _state.update { it.copy(codeArchive = null) }
                if (id == null) _state.update { it.copy(error = e.userMessage(), returned = back) } // 创建会话就失败了
                else closeOut(id, s0, back, started, stopped = false, cause = e, broken = true)
            } finally {
                _state.update { it.copy(busy = false) }
                if (chatId != null && !s0.temporary) viewModelScope.launch { loadChats() }
            }
        }
    }

    private fun patch(aId: String, fn: (MsgContent) -> MsgContent) = _state.update { s ->
        s.copy(msgs = s.msgs.map { if (it.id == aId) it.copy(content = fn(it.content)) else it })
    }

    private fun JsonObject.str(k: String): String = (this[k] as? JsonPrimitive)?.contentOrNull.orEmpty()

    private fun handle(ev: SseEvent, aId: String): String {
        val d = ev.data
        when (ev.event) {
            "message.start" -> {
                val u = d.str("userMessageId")
                val a = d.str("assistantMessageId")
                _state.update { s ->
                    s.copy(
                        msgs = s.msgs.map {
                            when (it.id) {
                                ChatSync.TMP_U -> it.copy(id = u)
                                ChatSync.TMP_A -> it.copy(id = a, parentId = u)
                                else -> it
                            }
                        },
                        leaf = a,
                    )
                }
                return a
            }
            "delta.text" -> patch(aId) { it.copy(text = it.text + d.str("text")) }
            "media" -> patch(aId) { cur ->
                val id = d.str("generationId")
                if (id.isEmpty() || cur.media.orEmpty().any { it.generationId == id }) cur else cur.copy(media = cur.media.orEmpty() + app.lunaris.net.MediaRef(id, d.str("kind").ifEmpty { "image" }))
            }
            "file.created" -> {
                val id = d.str("id")
                if (id.isNotEmpty()) {
                    val ref = FileRef(
                        id = id,
                        name = d.str("name").ifEmpty { "file" },
                        mime = d.str("mime"),
                        size = (d["size"] as? JsonPrimitive)?.longOrNull,
                        kind = d.str("kind").ifEmpty { null },
                    )
                    patch(aId) { cur ->
                        cur.copy(files = cur.files.orEmpty().filterNot { it.id == id } + ref)
                    }
                }
            }
            "reasoning.info" -> patch(aId) {
                it.copy(reasoningInfo = ReasoningInfo(d.str("visibility"), (d["used"] as? JsonPrimitive)?.booleanOrNull ?: false, d.str("effort").ifEmpty { null }, (d["auto"] as? JsonPrimitive)?.booleanOrNull ?: false))
            }
            "delta.reasoning" -> patch(aId) { it.copy(reasoning = it.reasoning.orEmpty() + d.str("text")) }
            "device.status" -> if ((d["online"] as? JsonPrimitive)?.booleanOrNull == false) _state.update { it.copy(error = tr("电脑已断开连接，这次操作是否已执行无法确认，请先检查状态再重试")) }
            "tool.call" -> patch(aId) {
                it.copy(steps = it.steps.orEmpty() + Step(id = d.str("id"), name = d.str("name"), args = d["args"], remote = (d["remote"] as? JsonPrimitive)?.booleanOrNull == true, auto = (d["auto"] as? JsonPrimitive)?.booleanOrNull == true, running = true))
            }
            "tool.confirm" -> patch(aId) { c ->
                c.copy(steps = c.steps.orEmpty().map { if (it.id == d.str("id")) it.copy(confirming = true, label = d.str("label")) else it })
            }
            "tool.result" -> patch(aId) { c ->
                c.copy(steps = c.steps.orEmpty().map {
                    if (it.id == d.str("id")) it.copy(summary = d.str("summary"), error = d.str("error").ifEmpty { null }, running = false, confirming = false) else it
                })
            }
            "citation" -> {
                val items = runCatching {
                    d["items"]!!.jsonArray.map { api.client.json.decodeFromJsonElement(Citation.serializer(), it) }
                }.getOrDefault(emptyList())
                patch(aId) { it.copy(citations = it.citations.orEmpty() + items) }
            }
            "usage" -> d["balance"]?.jsonPrimitive?.longOrNull?.let { _balance.tryEmit(it) }
            // 出错原因显示在这条回答下面，不再另外弹提示
            "error" -> if (aId == ChatSync.TMP_A) _state.update { it.copy(error = d.str("message")) } else patch(aId) { it.copy(error = d.str("message")) }
            "message.end" -> _state.update { s ->
                val end = d.str("status").ifEmpty { "done" }
                s.copy(msgs = s.msgs.map { if (it.id == aId) it.copy(status = end) else it })
            }
        }
        return aId
    }

    fun approve(callId: String, allow: Boolean) {
        val chatId = _state.value.chatId ?: return
        _state.update { s ->
            s.copy(msgs = s.msgs.map { m ->
                m.copy(content = m.content.copy(steps = m.content.steps?.map { if (it.id == callId) it.copy(confirming = false) else it }))
            })
        }
        viewModelScope.launch {
            runCatching { api.answerApproval(chatId, callId, allow) }
                .onFailure { e -> _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun switchVersion(m: Msg) {
        val s = _state.value
        val leaf = MessageTree.deepestLeaf(s.msgs, m)
        _state.update { it.copy(leaf = leaf) }
        val id = s.chatId ?: return
        viewModelScope.launch { runCatching { api.patchChat(id, PatchChatReq(currentLeafId = leaf)) } }
    }

    fun regenerate(assistant: Msg) {
        val parent = assistant.parentId ?: return
        send("", parentId = parent, branch = true)
    }

    fun edit(user: Msg, text: String) {
        val t = text.trim()
        if (t.isEmpty()) return
        if (user.parentId == null) send(t, root = true, editId = user.id) else send(t, parentId = user.parentId, branch = true, editId = user.id)
    }

    fun togglePin(c: ChatItem) = viewModelScope.launch {
        runCatching { api.patchChat(c.id, PatchChatReq(pinned = !c.pinned)) }
        loadChats()
    }

    /** 新建的对话还没有团队信息：打开菜单时补一次。 */
    fun loadShareState() {
        val id = _state.value.chatId ?: return
        viewModelScope.launch {
            runCatching { api.chat(id) }.onSuccess { c ->
                _state.update { if (it.chatId != id) it else it.copy(chatMine = c.mine, chatShared = c.teamShared, chatInTeam = c.team && c.mode == "chat" && c.kind == "chat") }
            }
        }
    }

    /** 共享给团队 / 收回。套餐未生效时由统一提示说明。 */
    fun setShared(on: Boolean) {
        val id = _state.value.chatId ?: return
        viewModelScope.launch {
            runCatching { api.setChatShared(id, on) }
                .onSuccess { _state.update { if (it.chatId != id) it else it.copy(chatShared = on, notice = if (on) tr("已共享给团队") else tr("已收回，只有你能看到")) } }
                .onFailure { e -> if ((e as? app.lunaris.net.ApiException)?.code != "team.plan_required") _state.update { it.copy(error = e.userMessage()) } }
        }
    }

    fun rename(c: ChatItem, title: String) = viewModelScope.launch {
        runCatching { api.patchChat(c.id, PatchChatReq(title = title.trim())) }
        loadChats()
    }

    fun delete(c: ChatItem) = viewModelScope.launch {
        runCatching { api.deleteChat(c.id) }
        if (_state.value.chatId == c.id) newChat()
        loadChats()
    }
}


/** 听写语言：把设置值（auto / zh / en 或完整语言标签）整理成服务端接受的短代码；取不到就返回空串（自动识别）。 */
internal fun voiceLanguageCode(setting: String): String {
    val raw = if (setting == "auto" || setting.isBlank()) {
        runCatching { java.util.Locale.getDefault().language }.getOrNull().orEmpty()
    } else setting.substringBefore('-').substringBefore('_')
    val code = raw.trim().lowercase()
    return if (Regex("[a-z]{2,3}").matches(code)) code else ""
}
