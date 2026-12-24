package app.lunaris.net

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

@Serializable
data class CatalogSource(val repo: String = "", val path: String = "", val ref: String = "", val url: String = "")

@Serializable
data class CatalogParam(val key: String = "", val label: String = "", val description: String = "", val required: Boolean = false)

@Serializable
data class CatalogHeader(val name: String = "", val label: String = "", val template: String = "", val required: Boolean = false, val secret: Boolean = false)

@Serializable
data class CatalogInstall(
    val type: String = "",
    val transport: String = "",
    val url: String = "",
    val auth: String = "",
    val params: List<CatalogParam> = emptyList(),
    val headers: List<CatalogHeader> = emptyList(),
    val command: String = "",
    val args: List<String> = emptyList(),
    val requires: List<String> = emptyList(),
)

/** 技能 / 连接器市场目录里的一项（`GET /catalog/skills|mcp`）。 */
@Serializable
data class CatalogItem(
    val id: String,
    val kind: String = "skill",
    val name: String = "",
    val description: String = "",
    val category: String = "other",
    val tags: List<String> = emptyList(),
    val author: String = "",
    val homepage: String = "",
    val license: String = "",
    val licenseNote: String = "",
    val source: CatalogSource = CatalogSource(),
    val install: CatalogInstall = CatalogInstall(),
    val installed: Boolean = false,
    val installable: Boolean = true,
    val unsupportedReason: String = "",
)

@Serializable
data class CatalogFacet(val id: String = "", val name: String = "", val count: Int = 0)

@Serializable
data class CatalogFacets(val categories: List<CatalogFacet> = emptyList())

@Serializable
data class CatalogList(
    val data: List<CatalogItem> = emptyList(),
    val total: Int = 0,
    val page: Int = 1,
    val pageSize: Int = 24,
    val facets: CatalogFacets = CatalogFacets(),
)

/** 技能安装结果：scan 里的 findings 是安全扫描提示，skipped 是被跳过的文件（符号链接、二进制）。 */
@Serializable
data class SkillInstallResp(
    val id: String = "",
    val name: String = "",
    val files: JsonElement? = null,
    val scan: JsonElement? = null,
    val skipped: JsonElement? = null,
)

@Serializable
data class McpInstallReq(val params: Map<String, String> = emptyMap(), val headers: Map<String, String> = emptyMap())

@Serializable
data class McpInstallResp(val id: String = "", val name: String = "", val warning: String? = null)
