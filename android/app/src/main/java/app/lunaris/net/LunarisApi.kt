package app.lunaris.net

import io.ktor.client.request.setBody
import io.ktor.client.statement.bodyAsText
import io.ktor.http.ContentType
import io.ktor.http.HttpMethod
import io.ktor.http.contentType

/** 类型化的接口集合，路径与 server/internal/httpapi/router.go 一致。 */
class LunarisApi(val client: ApiClient) {
    suspend fun bootstrap(): Bootstrap = client.get<Bootstrap>("/bootstrap", auth = false).also { Billing.on = it.billing.enabled }

    suspend fun login(email: String, password: String, turnstile: String? = null, totpCode: String? = null): TokenPair =
        client.call("/auth/login", HttpMethod.Post, LoginReq(email, password, turnstile, totpCode?.trim()?.ifBlank { null }), auth = false)

    /** 待审核时后端返回 202 + 错误体，这里会以 ApiException(code = auth.pending_approval) 抛出。 */
    suspend fun register(email: String, password: String, invite: String?, emailCode: String? = null, turnstile: String? = null): TokenPair {
        val code = invite?.trim()?.ifBlank { null }
        // 短码是注册邀请码（§68），长串仍按组织邀请令牌发送
        val req = RegisterReq(email, password, inviteToken = code?.takeIf { it.length > 16 }, inviteCode = code?.takeIf { it.length <= 16 }, emailCode = emailCode?.ifBlank { null }, cfTurnstileToken = turnstile)
        val r = client.send("/auth/register", HttpMethod.Post, auth = false) {
            contentType(ContentType.Application.Json)
            setBody(req)
        }
        if (r.status.value != 201) throw client.error(r)
        return client.json.decodeFromString(TokenPair.serializer(), r.bodyAsText())
    }

    suspend fun logout() {
        val rt = client.refreshToken ?: return
        runCatching { client.call<Unit, RefreshReq>("/auth/logout", HttpMethod.Post, RefreshReq(rt), auth = false) }
        client.setTokens(null)
    }

    suspend fun realtime(sdp: String): String {
        val response: Map<String,String> = client.call("/voice/realtime", HttpMethod.Post, mapOf("sdp" to sdp))
        return response.getValue("sdp")
    }
    suspend fun me(): Me = client.get("/me")

    suspend fun store(): StoreResp = client.get("/payments/store")
    suspend fun createOrder(itemId: String, method: String): PayOrder =
        client.call("/payments/orders", HttpMethod.Post, OrderReq(itemId, method), auth = true)
    suspend fun payOrders(): List<PayOrder> = client.get<PayOrders>("/payments/orders").data
    suspend fun payOrder(id: String): PayOrder = client.get("/payments/orders/$id")
    suspend fun cancelOrder(id: String) { client.call<Unit, Unit>("/payments/orders/$id/cancel", HttpMethod.Post, null) }
    suspend fun identities(): IdentitiesInfo = client.get("/me/identities")
    suspend fun sendMyEmailCode() { client.call<Unit, Unit>("/me/email/code", HttpMethod.Post, null) }
    suspend fun verifyMyEmail(code: String) { client.call<Unit, EmailVerifyReq>("/me/email/verify", HttpMethod.Post, EmailVerifyReq(code)) }
    suspend fun linkGoogle(): LinkTicket = client.call("/me/identities/google/link", HttpMethod.Post, LinkReq("/"))
    suspend fun unlinkGoogle() { client.call<Unit, Unit>("/me/identities/google", HttpMethod.Delete, null) }
    suspend fun myInvite(): InviteInfo = client.get("/me/invite")
    fun url(path: String) = client.url(path)

    suspend fun sendEmailCode(email: String, purpose: String, turnstile: String? = null): OkResp =
        client.call("/auth/email/code", HttpMethod.Post, EmailCodeReq(email, purpose, turnstile), auth = false)

    /** 验证码登录；待审核同样以 ApiException(code = auth.pending_approval) 抛出。 */
    suspend fun loginEmail(email: String, code: String, totpCode: String? = null): TokenPair {
        val r = client.send("/auth/login/email", HttpMethod.Post, auth = false) {
            contentType(ContentType.Application.Json)
            setBody(EmailLoginReq(email, code, totpCode?.trim()?.ifBlank { null }))
        }
        if (r.status.value != 200) throw client.error(r)
        return client.json.decodeFromString(TokenPair.serializer(), r.bodyAsText())
    }

    suspend fun forgotPassword(email: String, turnstile: String? = null): OkResp =
        client.call("/auth/password/forgot", HttpMethod.Post, ForgotReq(email, turnstile), auth = false)

    suspend fun resetPassword(email: String, code: String, newPassword: String): OkResp =
        client.call("/auth/password/reset", HttpMethod.Post, ResetReq(email, code, newPassword), auth = false)

    suspend fun oauthExchange(code: String, verifier: String, totpCode: String? = null): TokenPair =
        client.call("/auth/oauth/exchange", HttpMethod.Post, OAuthExchangeReq(code, verifier, totpCode?.trim()?.ifBlank { null }), auth = false)

    /** 改密成功后服务端让其它设备全部退出，只有当前设备拿到新令牌——必须马上换掉本地令牌。 */
    suspend fun changePassword(oldPassword: String, newPassword: String): TokenPair {
        val t: TokenPair = client.call("/me/password", HttpMethod.Post, ChangePasswordReq(oldPassword.ifEmpty { null }, newPassword))
        client.setTokens(t, sameUser = true)
        return t
    }
    suspend fun models(): List<ModelInfo> = client.get<DataList<ModelInfo>>("/models").data
    suspend fun announcements(platform: String = "android"): List<Announcement> =
        client.get<DataList<Announcement>>("/announcements?platform=$platform").data
    suspend fun dismissAnnouncement(id: String) {
        client.call<Unit, Unit>("/announcements/$id/dismiss", HttpMethod.Post, null)
    }
    suspend fun orgs(): List<OrgInfo> = client.get<DataList<OrgInfo>>("/orgs").data
    suspend fun createOrg(name: String, description: String = ""): CreateOrgResp =
        client.call("/orgs", HttpMethod.Post, CreateOrgReq(name.trim(), description.trim()))
    suspend fun acceptInvite(token: String): AcceptInviteResp =
        client.call("/invitations/accept", HttpMethod.Post, AcceptInviteReq(token.trim()))
    suspend fun leaveOrg(orgId: String): LeaveOrgResp =
        client.call("/orgs/$orgId/leave", HttpMethod.Post, Unit)
    suspend fun consoleOverview(): OrgOverviewResp = client.get("/console/overview")
    suspend fun consoleMembers(): List<OrgMemberItem> = client.get<DataList<OrgMemberItem>>("/console/members").data
    /** [confirm]：授予所有者时必须为 true，只在用户看过说明并确认后传。 */
    suspend fun consolePatchMember(userId: String, roleId: String? = null, status: String? = null, confirm: Boolean = false) =
        client.call<Unit, PatchOrgMemberReq>("/console/members/$userId", HttpMethod.Patch, PatchOrgMemberReq(roleId, status, confirm))
    suspend fun consoleRemoveMember(userId: String) =
        client.call<Unit, Unit>("/console/members/$userId", HttpMethod.Delete, null)
    suspend fun consoleRoles(): OrgRolesResp = client.get("/console/roles")
    suspend fun consoleCreateInvite(req: CreateOrgInviteReq): CreateOrgInviteResp =
        client.call("/console/invitations", HttpMethod.Post, req)
    suspend fun consolePatchOrg(req: PatchOrgReq) =
        client.call<Unit, PatchOrgReq>("/console/org", HttpMethod.Patch, req)
    suspend fun consoleDeleteOrg(confirmName: String): DeleteOrgResp =
        client.call("/console/org", HttpMethod.Delete, DeleteOrgReq(confirmName))
    /** 只在用户确认后调用：对方成为所有者，自己变成管理员。 */
    suspend fun consoleTransferOwner(targetUserId: String) =
        client.call<Unit, TransferOwnerReq>("/console/org/transfer-owner", HttpMethod.Post, TransferOwnerReq(targetUserId, demoteSelf = true, confirm = true))

    suspend fun importPreview(req: ImportReq): ImportPreviewResp =
        client.call("/import/preview", HttpMethod.Post, req)

    suspend fun importCommit(req: ImportReq): ImportCommitResp =
        client.call("/import/commit", HttpMethod.Post, req)

    suspend fun switchOrg(orgId: String) {
        val rt = client.refreshToken ?: return
        val t: TokenPair = client.call("/auth/switch-org", HttpMethod.Post, SwitchOrgReq(rt, orgId))
        client.setTokens(t)
    }

    suspend fun chats(): List<ChatItem> = client.get<DataList<ChatItem>>("/chats").data
    suspend fun chat(id: String): ChatDetail = client.get("/chats/$id")
    suspend fun createChat(req: CreateChatReq): String = client.call<IdResp, CreateChatReq>("/chats", HttpMethod.Post, req).id
    suspend fun patchChat(id: String, req: PatchChatReq) = client.call<Unit, PatchChatReq>("/chats/$id", HttpMethod.Patch, req)
    suspend fun deleteChat(id: String) = client.call<Unit, Unit>("/chats/$id", HttpMethod.Delete, null)

    suspend fun send(chatId: String, req: SendReq, onEvent: suspend (SseEvent) -> Unit) =
        client.stream("/chats/$chatId/messages", req, onEvent)

    suspend fun answerApproval(chatId: String, callId: String, allow: Boolean) =
        client.call<Unit, ApprovalReq>("/chats/$chatId/approvals", HttpMethod.Post, ApprovalReq(callId, allow))

    suspend fun upload(name: String, mime: String, bytes: ByteArray) = client.upload(name, mime, bytes)

    suspend fun redeem(code: String): RedeemResp = client.call("/redeem", HttpMethod.Post, RedeemReq(code.trim()))
    suspend fun usage(): UsageResp = client.get("/usage")

    suspend fun connectors(): List<Connector> =
        client.get<DataList<Connector>>("/mcp").data.filter { it.enabled && it.runMode == "remote" }

    /** 拼进地址里的值必须转义，否则含 &、#、空格、斜杠的内容会改变请求。 */
    private fun enc(v: String): String = java.net.URLEncoder.encode(v, "UTF-8").replace("+", "%20")

    suspend fun projects(): List<NamedItem> = client.get<DataList<NamedItem>>("/projects").data
    suspend fun assistants(): List<NamedItem> = client.get<DataList<NamedItem>>("/assistants").data

    suspend fun setToolApproval(mode: String) = client.call<Unit, Preferences>("/me/preferences", HttpMethod.Put, Preferences(toolApproval = mode))

    suspend fun transcribe(name: String, mime: String, bytes: ByteArray, language: String): String =
        client.json.decodeFromString(TranscribeResp.serializer(), client.uploadRaw("/transcribe", name, mime, bytes, mapOf("language" to language))).text

    // ---- 定时任务 ----
    suspend fun taskList(): List<Task> = client.get<DataList<Task>>("/tasks").data
    suspend fun taskTemplates(): List<TaskTemplate> = client.get<DataList<TaskTemplate>>("/tasks/templates").data
    suspend fun createTask(i: TaskIn): Task = client.call("/tasks", HttpMethod.Post, i)
    suspend fun patchTask(id: String, i: TaskIn): Task = client.call("/tasks/$id", HttpMethod.Patch, i)
    suspend fun deleteTask(id: String) = client.call<Unit, Unit>("/tasks/$id", HttpMethod.Delete, null)
    suspend fun runTask(id: String): RunStarted = client.call<RunStarted, Unit>("/tasks/$id/run", HttpMethod.Post, null)
    suspend fun taskRuns(id: String): List<TaskRun> = client.get<DataList<TaskRun>>("/tasks/$id/runs").data

    suspend fun setMemory(on: Boolean) = client.call<Unit, Preferences>("/me/preferences", HttpMethod.Put, Preferences(on))

    // ---- 项目 / 助手 / 记忆 / 连接器 / 技能 ----
    suspend fun projectChats(id: String): List<ChatItem> = client.get<DataList<ChatItem>>("/chats?projectId=$id").data
    suspend fun projectThreads(id: String): List<ProjectThread> = client.get<DataList<ProjectThread>>("/projects/$id/threads").data
    suspend fun resolveThread(chatId: String, resolved: Boolean) = client.call<ResolveResp, ResolveReq>("/chats/$chatId/resolve", HttpMethod.Post, ResolveReq(resolved))
    suspend fun projectLibrary(id: String): List<LibItem> = client.get<DataList<LibItem>>("/projects/$id/library").data
    suspend fun libraryArtifact(id: String, chatId: String, identifier: String): LibArtifact =
        client.get("/projects/$id/library/artifact?chatId=${enc(chatId)}&identifier=${enc(identifier)}")
    suspend fun billing(): BillingResp = client.get("/billing/history?limit=50")
    suspend fun renameMe(name: String) = client.call<ProfileResp, ProfileIn>("/me", HttpMethod.Patch, ProfileIn(name))
    suspend fun sharedArtifacts(): List<SharedArtifact> = client.get<DataList<SharedArtifact>>("/artifacts?scope=shared").data
    suspend fun plugins(): List<Plugin> = client.get<DataList<Plugin>>("/plugins").data
    suspend fun installPlugin(id: String) = client.call<kotlinx.serialization.json.JsonObject, Unit>("/plugins/$id/install", HttpMethod.Post, null)
    suspend fun uninstallPlugin(id: String) = client.call<Unit, Unit>("/plugins/$id/install", HttpMethod.Delete, null)
    suspend fun chatsByMode(mode: String): List<ChatItem> = client.get<DataList<ChatItem>>("/chats?mode=${enc(mode)}").data
    suspend fun usageSummary(days: Int, tz: String): UsageSummary = client.get("/usage/summary?days=$days&tz=${enc(tz)}")
    suspend fun exportMe(): ByteArray = client.download("/me/export")
    suspend fun exportMemories(): ByteArray = client.download("/memories/export")
    suspend fun deleteAccount(password: String) = client.call<Unit, PasswordReq>("/me", HttpMethod.Delete, PasswordReq(password))
    suspend fun setAvatar(fileId: String?) = client.call<ProfileResp, AvatarReq>("/me", HttpMethod.Patch, AvatarReq(fileId))
    suspend fun avatarBytes(url: String): ByteArray = client.download(url.removePrefix("/api/v1"))
    suspend fun clearChats(): Unit = client.call<kotlinx.serialization.json.JsonObject, Unit>("/chats?keepPinned=true&mode=all", HttpMethod.Delete, null).let { }
    suspend fun shareArtifact(chatId: String, identifier: String, email: String) =
        client.call<IdResp, ShareReq>("/artifacts/$chatId/${enc(identifier)}/share", HttpMethod.Post, ShareReq(email))
    suspend fun speech(text: String): ByteArray = client.download("/speech", HttpMethod.Post, SpeechReq(text))
    suspend fun reflect(period: String) = client.call<Reflection, ReflectReq>("/me/reflect", HttpMethod.Post, ReflectReq(period))
    suspend fun reflections(): List<Reflection> = client.get<DataList<Reflection>>("/me/reflections?limit=30").data
    suspend fun deleteReflection(id: String) = client.call<Unit, Unit>("/me/reflections/$id", HttpMethod.Delete, null)
    suspend fun putPrefs(body: kotlinx.serialization.json.JsonObject) = client.call<Unit, kotlinx.serialization.json.JsonObject>("/me/preferences", HttpMethod.Put, body)
    suspend fun defaultModels(): Map<String, DefaultModelItem> = client.get("/me/default-models")
    suspend fun importMemories(text: String) = client.call<MemoryImportResp, MemoryImportReq>("/memories/import", HttpMethod.Post, MemoryImportReq(text))
    suspend fun gitCfg(): GitCfg = client.get("/me/git")
    suspend fun putGit(i: GitIn) = client.call<Unit, GitIn>("/me/git", HttpMethod.Put, i)
    suspend fun git(chatId: String, r: GitReq) = client.call<GitResp, GitReq>("/chats/$chatId/git", HttpMethod.Post, r)
    suspend fun projectFile(id: String): ByteArray = client.download("/files/$id")
    suspend fun uploadProjectFile(projectId: String, name: String, mime: String, bytes: ByteArray) =
        client.uploadRaw("/projects/$projectId/files", name, mime, bytes)
    suspend fun modelsWithLocked(): List<ModelInfo> = client.get<DataList<ModelInfo>>("/models?includeLocked=1").data
    suspend fun setAllowExtraUsage(on: Boolean) = client.call<Unit, kotlinx.serialization.json.JsonObject>("/me/preferences", HttpMethod.Put, kotlinx.serialization.json.buildJsonObject { put("allowExtraUsage", kotlinx.serialization.json.JsonPrimitive(on)) })
    // ---- 图片生成 / 图库 ----
    suspend fun imageModels(): List<MediaModel> = client.get<DataList<MediaModel>>("/models?kind=image&includeLocked=1").data
    suspend fun generations(cursor: String? = null): GenList = client.get("/generations?kind=image&limit=60" + (cursor?.let { "&cursor=${enc(it)}" } ?: ""))
    suspend fun generation(id: String): Generation = client.get("/generations/$id")
    suspend fun createGeneration(req: GenReq): GenCreated = client.call("/generations", HttpMethod.Post, req)
    suspend fun retryGeneration(id: String): GenCreated = client.call<GenCreated, Map<String, String>>("/generations/$id/retry", HttpMethod.Post, emptyMap())
    suspend fun cancelGeneration(id: String) = client.call<Unit, Map<String, String>>("/generations/$id/cancel", HttpMethod.Post, emptyMap())
    suspend fun deleteGeneration(id: String) { client.download("/generations/$id", HttpMethod.Delete) }
    suspend fun mediaBytes(url: String): ByteArray = client.download(url.removePrefix("/api/v1"))
    // ---- 个性化 ----
    suspend fun personalization(): Personalization = client.get("/me/personalization")
    suspend fun putPersonalization(req: PersonalizationPut): Personalization = client.call("/me/personalization", HttpMethod.Put, req)
    suspend fun resetPersonalization(): Personalization {
        val raw = String(client.download("/me/personalization", HttpMethod.Delete))
        return client.json.decodeFromString(Personalization.serializer(), raw)
    }
    suspend fun personas(q: String, category: String?, page: Int, kind: String = "personas"): PersonaList {
        val enc = { s: String -> java.net.URLEncoder.encode(s, "UTF-8") }
        return client.get("/catalog/$kind?page=$page&pageSize=24" + (if (q.isNotBlank()) "&q=${enc(q)}" else "") + (category?.let { "&category=${enc(it)}" } ?: ""))
    }
    /** 设为我的人格（target=global）。 */
    suspend fun installPersona(id: String): Personalization = client.call("/catalog/personas/$id/install", HttpMethod.Post, InstallTargetReq("global"))
    /** 任务助手：创建为我的助手（target=assistant）。 */
    suspend fun installAssistant(id: String): AssistantInstallResp = client.call("/catalog/assistants/$id/install", HttpMethod.Post, InstallTargetReq("assistant"))

    // ---- 技能 / 连接器市场 ----
    suspend fun catalog(kind: String, q: String, category: String?, page: Int): CatalogList {
        val enc = { s: String -> java.net.URLEncoder.encode(s, "UTF-8") }
        return client.get("/catalog/$kind?page=$page&pageSize=24" + (if (q.isNotBlank()) "&q=${enc(q)}" else "") + (category?.let { "&category=${enc(it)}" } ?: ""))
    }
    suspend fun installSkill(id: String): SkillInstallResp = client.call("/catalog/skills/$id/install", HttpMethod.Post, emptyMap<String, String>())
    suspend fun installMcp(id: String, params: Map<String, String>, headers: Map<String, String>): McpInstallResp =
        client.call("/catalog/mcp/$id/install", HttpMethod.Post, McpInstallReq(params, headers))

    // ---- 远程控制：我的电脑 ----
    suspend fun devices(): DeviceList = client.get("/me/devices")
    suspend fun renameDevice(id: String, name: String) = client.call<Unit, RenameDeviceReq>("/me/devices/$id", HttpMethod.Patch, RenameDeviceReq(name))
    suspend fun deleteDevice(id: String) { client.download("/me/devices/$id", HttpMethod.Delete) }
    suspend fun remoteAudit(before: Long? = null): RemoteAuditList = client.get("/me/remote-audit?limit=50" + (before?.let { "&before=$it" } ?: ""))
    suspend fun plan(): PlanInfo = client.get("/me/plan")
    suspend fun projectList(): List<Project> = client.get<DataList<Project>>("/projects").data
    // ---- 托管站点 ----
    suspend fun hostedSites(scope: String = "all"): List<HostedSite> = client.get<DataList<HostedSite>>("/sites?scope=$scope").data
    suspend fun createHostedSite(req: HostedSiteCreateReq): HostedSite = client.call<HostedSiteResp, HostedSiteCreateReq>("/sites", HttpMethod.Post, req).site
    suspend fun patchHostedSite(id: String, req: HostedSitePatchReq): HostedSite = client.call<HostedSiteResp, HostedSitePatchReq>("/sites/$id", HttpMethod.Patch, req).site
    suspend fun deleteHostedSite(id: String) { client.download("/sites/$id", HttpMethod.Delete) }
    suspend fun createProject(i: ProjectIn) = client.call<IdResp, ProjectIn>("/projects", HttpMethod.Post, i)
    /** [clearCode]：明确传 code: null 取消关联；空字段默认不发送，服务端会当成“不改”。 */
    suspend fun patchProject(id: String, i: ProjectIn, clearCode: Boolean = false) {
        val body = client.json.encodeToJsonElement(ProjectIn.serializer(), i) as kotlinx.serialization.json.JsonObject
        client.call<Unit, kotlinx.serialization.json.JsonObject>("/projects/$id", HttpMethod.Patch, if (clearCode) withoutCode(body) else body)
    }
    suspend fun deleteProject(id: String) = client.call<Unit, Unit>("/projects/$id", HttpMethod.Delete, null)

    suspend fun assistantList(): List<Assistant> = client.get<DataList<Assistant>>("/assistants").data
    suspend fun createAssistant(i: AssistantIn) = client.call<IdResp, AssistantIn>("/assistants", HttpMethod.Post, i)
    suspend fun patchAssistant(id: String, i: AssistantIn) = client.call<Unit, AssistantIn>("/assistants/$id", HttpMethod.Patch, i)
    suspend fun deleteAssistant(id: String) = client.call<Unit, Unit>("/assistants/$id", HttpMethod.Delete, null)

    suspend fun memoryList(): MemoryList = client.get("/memories")
    suspend fun createMemory(content: String) = client.call<IdResp, MemoryIn>("/memories", HttpMethod.Post, MemoryIn(content))
    suspend fun patchMemory(id: String, content: String) = client.call<Unit, MemoryIn>("/memories/$id", HttpMethod.Patch, MemoryIn(content))
    suspend fun deleteMemory(id: String) = client.call<Unit, Unit>("/memories/$id", HttpMethod.Delete, null)
    suspend fun clearMemories() = client.call<Unit, Unit>("/memories", HttpMethod.Delete, null)

    suspend fun mcpList(): List<McpServer> = client.get<DataList<McpServer>>("/mcp").data
    suspend fun createMcp(i: McpIn): McpCreated = client.call("/mcp", HttpMethod.Post, i)
    suspend fun setMcpEnabled(id: String, on: Boolean) = client.call<Unit, McpPatch>("/mcp/$id", HttpMethod.Patch, McpPatch(enabled = on))
    suspend fun testMcp(id: String) = client.call<Unit, Unit>("/mcp/$id/test", HttpMethod.Post, null)
    suspend fun deleteMcp(id: String) = client.call<Unit, Unit>("/mcp/$id", HttpMethod.Delete, null)

    suspend fun skillList(): List<Skill> = client.get<DataList<Skill>>("/skills").data
    suspend fun setSkillEnabled(id: String, on: Boolean) = client.call<Unit, EnabledReq>("/skills/$id/enabled", HttpMethod.Put, EnabledReq(on))
    suspend fun deleteSkill(id: String) = client.call<Unit, Unit>("/skills/$id", HttpMethod.Delete, null)
    suspend fun uploadSkill(name: String, bytes: ByteArray) = client.uploadRaw("/skills", name, "application/zip", bytes)

    // ---- 对话概要总结 & 选择性分享 ----
    fun shareFullUrl(path: String): String =
        if (path.startsWith("http://") || path.startsWith("https://")) path
        else client.baseUrl.trimEnd('/') + (if (path.startsWith("/")) path else "/$path")

    suspend fun chatSummary(chatId: String): ChatSummaryResp = client.get("/chats/$chatId/summary")
    suspend fun generateChatSummary(chatId: String): ChatSummaryResp =
        client.call("/chats/$chatId/summary", HttpMethod.Post, emptyMap<String, String>())

    suspend fun redactChatShare(chatId: String, req: RedactReq): RedactResp =
        client.call("/chats/$chatId/share/redact", HttpMethod.Post, req)

    suspend fun createChatShare(chatId: String, req: CreateShareReq): ChatShareItem =
        client.call("/chats/$chatId/shares", HttpMethod.Post, req)

    suspend fun listChatShares(chatId: String? = null): List<ChatShareItem> =
        client.get<DataList<ChatShareItem>>(if (chatId.isNullOrBlank()) "/shares" else "/shares?chatId=$chatId").data

    suspend fun deleteChatShare(id: String) =
        client.call<Unit, Unit>("/shares/$id", HttpMethod.Delete, null)
}
