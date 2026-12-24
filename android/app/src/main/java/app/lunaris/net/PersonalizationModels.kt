package app.lunaris.net

import kotlinx.serialization.Serializable

@Serializable
data class PersonalizationLimits(
    val customInstructions: Int = 2000,
    val nickname: Int = 30,
    val greetingName: Int = 30,
    val occupation: Int = 60,
)

/** `/me` preferences 里的轻量个性化摘要（用于首页问候语首帧即显示正确称呼）。 */
@Serializable
data class PersonalizationSummary(
    val nickname: String = "",
    val greetingName: String = "",
    val showGreetingName: Boolean = true,
    val personaName: String = "",
)

/** `GET /me/personalization`：用户的个性化配置（只影响表达方式，不改变模型身份与安全规则）。 */
@Serializable
data class Personalization(
    val enabled: Boolean = true,
    val emoji: String = "normal",
    val emotion: String = "balanced",
    val style: String = "default",
    val warmth: String = "default",
    val enthusiasm: String = "default",
    val visualAnswers: String = "default",
    val headersLists: String = "default",
    val nickname: String = "",
    val greetingName: String = "",
    val showGreetingName: Boolean = true,
    val occupation: String = "",
    val customInstructions: String = "",
    val presetId: String? = null,
    /** 当前账号人格（所有对话通用）；null = 没有。 */
    val persona: PersonaBody? = null,
    val personaLimits: PersonaLimitsCfg = PersonaLimitsCfg(),
    val platformEnabled: Boolean = true,
    val limits: PersonalizationLimits = PersonalizationLimits(),
    /** 仅 `POST /catalog/personas/{id}/install` 返回：追加时提示词被截断。 */
    val truncated: Boolean = false,
)

/** 部分更新：只发出现的字段。 */
@Serializable
data class PersonalizationPut(
    val enabled: Boolean? = null,
    val emoji: String? = null,
    val emotion: String? = null,
    val style: String? = null,
    val warmth: String? = null,
    val enthusiasm: String? = null,
    val visualAnswers: String? = null,
    val headersLists: String? = null,
    val nickname: String? = null,
    val greetingName: String? = null,
    val showGreetingName: Boolean? = null,
    val occupation: String? = null,
    val customInstructions: String? = null,
    /** 缺省不改；{} 清除；{presetId} 取市场人格；其它字段为自定义人格。 */
    val persona: kotlinx.serialization.json.JsonElement? = null,
)

/** 通用人格的内容：性格、说话方式、称呼（可含 {nickname}）、情绪表达、边界。 */
@Serializable
data class PersonaBody(
    val presetId: String? = null,
    val name: String = "",
    val traits: String = "",
    val speech: String = "",
    val address: String = "",
    val emotion: String = "",
    val boundaries: String? = null,
)

@Serializable
data class PersonaLimitsCfg(val name: Int = 30, val traits: Int = 400, val speech: Int = 400, val address: Int = 120, val emotion: Int = 300, val boundaries: Int = 300)

@Serializable
data class AssistantBody(val instructions: String = "")

/** 个性化市场里的人格或任务助手（`GET /catalog/personas|assistants`）。 */
@Serializable
data class PersonaItem(
    val id: String,
    val name: String = "",
    val description: String = "",
    val category: String = "general",
    val tags: List<String> = emptyList(),
    val author: String = "",
    val persona: PersonaBody? = null,
    val assistant: AssistantBody? = null,
    val sample: List<String> = emptyList(),
    val applied: Boolean = false,
    val installed: Boolean = false,
)

@Serializable
data class PersonaList(
    val data: List<PersonaItem> = emptyList(),
    val total: Int = 0,
    val page: Int = 1,
    val pageSize: Int = 24,
    val facets: CatalogFacets = CatalogFacets(),
)

@Serializable
data class InstallTargetReq(val target: String)

/** 任务助手“创建为我的助手”的结果。 */
@Serializable
data class AssistantInstallResp(val assistantId: String = "", val name: String = "", val existing: Boolean = false)

/** 会话级人格覆盖：inherit 跟随账号、off 本会话不用、preset 临时用某个通用人格。 */
@Serializable
data class PersonaOverride(val mode: String = "inherit", val presetId: String = "", val name: String = "")

@Serializable
data class PersonaPatch(val mode: String, val presetId: String? = null)
