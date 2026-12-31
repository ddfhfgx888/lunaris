package app.lunaris.ui.screens

import app.lunaris.i18n.tr
import androidx.lifecycle.ViewModel
import app.lunaris.data.Artifact
import app.lunaris.data.Artifacts
import app.lunaris.data.MessageTree
import androidx.lifecycle.viewModelScope
import app.lunaris.net.Assistant
import app.lunaris.net.AssistantIn
import app.lunaris.net.LunarisApi
import app.lunaris.net.McpIn
import app.lunaris.net.McpServer
import app.lunaris.net.Memory
import app.lunaris.net.Project
import app.lunaris.net.ProjectIn
import app.lunaris.net.Skill
import app.lunaris.net.userMessage
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** 某个对话里的一个 artifact（取当前分支里最新的一版）。 */
data class ArtifactEntry(val chatId: String, val chatTitle: String, val artifact: Artifact, val updatedAt: String = "")

data class LibraryState(
    val projects: List<Project>? = null,
    val assistants: List<Assistant>? = null,
    val servers: List<McpServer>? = null,
    val skills: List<Skill>? = null,
    val memories: List<Memory>? = null,
    val artifacts: List<ArtifactEntry>? = null,
    val memoryOn: Boolean = true,
    val shared: List<app.lunaris.net.SharedArtifact>? = null,
    val sites: List<app.lunaris.net.HostedSite>? = null,
    val plugins: List<app.lunaris.net.Plugin>? = null,
    val busy: Boolean = false,
)

/** 侧栏里各功能页（项目、助手、连接器、技能、记忆）共用的数据与操作。 */
class LibraryViewModel(private val api: LunarisApi) : ViewModel() {
    private val _state = MutableStateFlow(LibraryState())
    val state: StateFlow<LibraryState> = _state.asStateFlow()

    private val _toast = MutableSharedFlow<String>(extraBufferCapacity = 8)
    val toast: SharedFlow<String> = _toast.asSharedFlow()

    private fun run(busy: Boolean = false, block: suspend () -> Unit) = viewModelScope.launch {
        if (busy) _state.update { it.copy(busy = true) }
        try {
            block()
        } catch (e: Exception) {
            _toast.tryEmit(e.userMessage())
        } finally {
            if (busy) _state.update { it.copy(busy = false) }
        }
    }

    // ---- 项目 ----
    fun loadProjects() = run { _state.update { it.copy(projects = api.projectList()) } }
    fun saveProject(id: String?, name: String, instructions: String) = run(true) {
        val body = ProjectIn(name.trim(), instructions)
        if (id == null) api.createProject(body) else api.patchProject(id, body)
        _state.update { it.copy(projects = api.projectList()) }
    }
    fun createProject(name: String, goal: String, context: String, onCreated: (String) -> Unit) = run(true) {
        val r = api.createProject(ProjectIn(name.trim(), context, goal.ifBlank { null }))
        _state.update { it.copy(projects = api.projectList()) }
        onCreated(r.id)
    }
    fun deleteProject(id: String) = run { api.deleteProject(id); _state.update { it.copy(projects = api.projectList()) } }

    // ---- 助手 ----
    fun loadAssistants() = run { _state.update { it.copy(assistants = api.assistantList()) } }
    fun saveAssistant(id: String?, name: String, description: String, instructions: String, shared: Boolean) = run(true) {
        val body = AssistantIn(name.trim(), description, instructions, if (shared) "org" else "private")
        if (id == null) api.createAssistant(body) else api.patchAssistant(id, body)
        _state.update { it.copy(assistants = api.assistantList()) }
    }
    fun deleteAssistant(id: String) = run { api.deleteAssistant(id); _state.update { it.copy(assistants = api.assistantList()) } }

    // ---- 连接器（MCP） ----
    fun loadServers() = run { _state.update { it.copy(servers = api.mcpList()) } }
    fun addServer(name: String, url: String, headersText: String) = run(true) {
        val headers = headersText.lines().mapNotNull { line ->
            val i = line.indexOf(':')
            if (i > 0) line.substring(0, i).trim() to line.substring(i + 1).trim() else null
        }.toMap()
        val r = api.createMcp(McpIn(name.trim(), url.trim(), headers))
        r.warning?.let { _toast.tryEmit(it) }
        _state.update { it.copy(servers = api.mcpList()) }
    }
    fun setServerEnabled(id: String, on: Boolean) = run {
        api.setMcpEnabled(id, on)
        _state.update { it.copy(servers = api.mcpList()) }
    }
    fun refreshServer(id: String) = run(true) {
        api.testMcp(id)
        _state.update { it.copy(servers = api.mcpList()) }
        _toast.tryEmit(tr("已刷新工具列表"))
    }
    fun deleteServer(id: String) = run { api.deleteMcp(id); _state.update { it.copy(servers = api.mcpList()) } }

    // ---- Artifacts 总览：汇总最近 20 个对话里的 artifact ----
    fun loadShared() = run { _state.update { it.copy(shared = api.sharedArtifacts()) } }
    fun loadSites() = run { _state.update { it.copy(sites = api.hostedSites("all")) } }
    fun toggleSitePublished(site: app.lunaris.net.HostedSite) = run(true) {
        api.patchHostedSite(site.id, app.lunaris.net.HostedSitePatchReq(published = !site.published))
        _state.update { it.copy(sites = api.hostedSites("all")) }
        _toast.tryEmit(if (!site.published) tr("站点已上线") else tr("站点已下线"))
    }
    fun updateSiteSharing(site: app.lunaris.net.HostedSite, visibility: String, emails: List<String>) = run(true) {
        val shares = emails.map { it.trim().lowercase() }.filter { it.contains("@") }.distinct()
            .map { app.lunaris.net.HostedSiteShare(targetType = "email", targetValue = it, role = "viewer") }
        api.patchHostedSite(site.id, app.lunaris.net.HostedSitePatchReq(visibility = visibility, shares = shares))
        _state.update { it.copy(sites = api.hostedSites("all")) }
        _toast.tryEmit(tr("站点分享设置已保存"))
    }
    fun deleteSite(id: String) = run(true) {
        api.deleteHostedSite(id)
        _state.update { it.copy(sites = api.hostedSites("all")) }
        _toast.tryEmit(tr("已删除站点"))
    }
    fun publishArtifactSite(entry: ArtifactEntry, visibility: String = "link", onPublished: (app.lunaris.net.HostedSite) -> Unit = {}) = run(true) {
        val rt = when (entry.artifact.type.lowercase()) {
            "svg", "markdown", "html" -> entry.artifact.type.lowercase()
            else -> "html"
        }
        val site = api.createHostedSite(
            app.lunaris.net.HostedSiteCreateReq(
                chatId = entry.chatId,
                artifactIdentifier = entry.artifact.identifier,
                title = entry.artifact.title.ifBlank { tr("未命名站点") },
                runtime = rt,
                content = entry.artifact.content,
                visibility = visibility,
                published = true,
            ),
        )
        _state.update { it.copy(sites = api.hostedSites("all")) }
        _toast.tryEmit(tr("站点已发布：{0}", site.url))
        onPublished(site)
    }
    fun loadPlugins() = run { _state.update { it.copy(plugins = api.plugins()) } }
    fun setPlugin(id: String, on: Boolean) = run(true) {
        if (on) api.installPlugin(id) else api.uninstallPlugin(id)
        _state.update { it.copy(plugins = api.plugins()) }
    }
    fun loadArtifacts() = run {
        val chats = api.chats().take(20)
        val entries = coroutineScope {
            chats.map { c ->
                async {
                    val d = runCatching { api.chat(c.id) }.getOrNull() ?: return@async emptyList<ArtifactEntry>()
                    val latest = LinkedHashMap<String, Artifact>()
                    for (m in MessageTree.pathTo(d.messages, d.currentLeafId)) {
                        if (m.role == "assistant") for (a in Artifacts.of(m.content.text)) latest[a.identifier] = a
                    }
                    latest.values.map { ArtifactEntry(c.id, c.title, it, c.updatedAt) }
                }
            }.awaitAll().flatten()
        }
        _state.update { it.copy(artifacts = entries) }
    }

    // ---- 技能 ----
    fun loadSkills() = run { _state.update { it.copy(skills = api.skillList()) } }
    fun setSkillEnabled(id: String, on: Boolean) = run {
        _state.update { s -> s.copy(skills = s.skills?.map { if (it.id == id) it.copy(enabled = on) else it }) }
        api.setSkillEnabled(id, on)
    }
    fun deleteSkill(id: String) = run { api.deleteSkill(id); _state.update { it.copy(skills = api.skillList()) } }
    fun uploadSkill(name: String, bytes: ByteArray) = run(true) {
        api.uploadSkill(name, bytes)
        _toast.tryEmit(tr("已安装技能"))
        _state.update { it.copy(skills = api.skillList()) }
    }

    // ---- 记忆 ----
    fun loadMemories() = run {
        val m = api.memoryList()
        _state.update { it.copy(memories = m.data, memoryOn = m.enabled) }
    }
    fun addMemory(text: String) = run {
        api.createMemory(text.trim())
        loadMemoriesNow()
    }
    fun editMemory(id: String, text: String) = run { api.patchMemory(id, text.trim()); loadMemoriesNow() }
    fun deleteMemory(id: String) = run { api.deleteMemory(id); loadMemoriesNow() }
    fun clearMemories() = run { api.clearMemories(); loadMemoriesNow() }
    fun setMemoryOn(on: Boolean) = run {
        _state.update { it.copy(memoryOn = on) }
        api.setMemory(on)
    }

    private suspend fun loadMemoriesNow() {
        val m = api.memoryList()
        _state.update { it.copy(memories = m.data, memoryOn = m.enabled) }
    }
}
