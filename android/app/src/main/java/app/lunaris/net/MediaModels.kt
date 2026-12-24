package app.lunaris.net

import app.lunaris.i18n.tr
import kotlinx.serialization.Serializable

/** 图片 / 视频模型的参数范围（`GET /models?kind=image`）。 */
@Serializable
data class MediaSpec(
    val kind: String = "image",
    val sizes: List<String> = emptyList(),
    val aspectRatios: List<String> = emptyList(),
    val maxImages: Int = 1,
    val qualities: List<String> = emptyList(),
    val supportsRefImages: Boolean = false,
    val maxRefImages: Int = 0,
    val unitPrice: Double = 0.0,
)

@Serializable
data class MediaModel(
    val id: String,
    val displayName: String = "",
    val media: MediaSpec? = null,
    val locked: Boolean = false,
    val needTier: String? = null,
    val needPlan: NeedPlan? = null,
    val vendor: String = "",
    val vendorLabel: String = "",
    val featured: Boolean = false,
) {
    val label: String get() = displayName.ifBlank { id }
    val lockHint: String get() = lockHintOf(needTier, needPlan)
}

/** 锁定模型的提示：优先按档位写“Pro 档可用”，没有档位时用套餐名。 */
fun lockHintOf(needTier: String?, needPlan: NeedPlan?): String = when {
    !needTier.isNullOrBlank() -> needTier.replaceFirstChar { it.uppercase() } + tr(" 档可用")
    !needPlan?.name.isNullOrBlank() -> tr("升级到 {0} 后可用", needPlan!!.name)
    else -> tr("升级套餐后可用")
}

@Serializable
data class GenOutput(
    val idx: Int = 0,
    val mime: String = "",
    val width: Int = 0,
    val height: Int = 0,
    val url: String = "",
    val thumbUrl: String? = null,
)

/** 一条生成记录（`GET /generations`）。 */
@Serializable
data class Generation(
    val id: String,
    val kind: String = "image",
    val model: String = "",
    val modelName: String = "",
    val prompt: String = "",
    val status: String = "queued",
    val progress: Int = 0,
    val error: String? = null,
    val createdAt: String = "",
    val chatId: String? = null,
    val params: GenParams? = null,
    val outputs: List<GenOutput> = emptyList(),
) {
    val running: Boolean get() = status == "queued" || status == "running"
}

@Serializable
data class GenList(val data: List<Generation> = emptyList(), val nextCursor: String? = null)

@Serializable
data class GenParams(val n: Int = 1, val aspectRatio: String? = null, val size: String? = null, val quality: String? = null)

@Serializable
data class GenReq(val kind: String = "image", val model: String? = null, val prompt: String, val params: GenParams = GenParams(), val chatId: String? = null, val projectId: String? = null, val referenceFileIds: List<String> = emptyList())

@Serializable
data class GenCreated(val id: String = "", val status: String = "")

/** 助手消息里引用的生成任务（`content.media[]`）。 */
@Serializable
data class MediaRef(val generationId: String, val kind: String = "image")

/** 对话里“生成图片”模式的选项（“+”面板打开，输入栏上方调整）。 */
data class ImageGenOpts(
    val on: Boolean = false,
    val model: String? = null,
    val ratio: String? = null,
    val size: String? = null,
    val quality: String? = null,
    val n: Int = 1,
)

/** 本次会话里发出的生图请求（后端尚未把它们写回对话消息，先在本地显示）。 */
data class LocalGen(val chatId: String, val prompt: String, val generationId: String)
