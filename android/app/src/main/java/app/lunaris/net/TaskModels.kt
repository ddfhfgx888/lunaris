package app.lunaris.net

import kotlinx.serialization.Serializable

// 定时任务：与 api/CHANGES.md 第 4 节一致。

@Serializable
data class Schedule(
    /** hourly / daily / weekdays / weekly */
    val kind: String = "daily",
    val time: String? = null,
    /** 0=周日 … 6=周六，仅 weekly 使用 */
    val dow: Int? = null,
    val tz: String? = null,
)

@Serializable
data class Task(
    val id: String,
    val name: String = "",
    val prompt: String = "",
    val model: String = "",
    val schedule: Schedule = Schedule(),
    val tools: List<String> = emptyList(),
    val enabled: Boolean = true,
    val lastRunAt: String? = null,
    val nextRunAt: String? = null,
    val lastStatus: String? = null,
    val deviceId: String? = null,
)

/** 创建与修改共用：修改时只传要改的字段。 */
@Serializable
data class TaskIn(
    val name: String? = null,
    val prompt: String? = null,
    val model: String? = null,
    val schedule: Schedule? = null,
    val tools: List<String>? = null,
    val enabled: Boolean? = null,
    val deviceId: String? = null,
)

@Serializable
data class TaskRun(
    val id: String,
    val status: String = "running",
    val chatId: String? = null,
    val startedAt: String = "",
    val finishedAt: String? = null,
    val error: String? = null,
)

@Serializable
data class TaskTemplate(
    val id: String,
    val name: String = "",
    val description: String = "",
    val prompt: String = "",
    val schedule: Schedule = Schedule(),
    val tools: List<String> = emptyList(),
)

@Serializable
data class RunStarted(val runId: String = "")

@Serializable
data class TranscribeResp(val text: String = "")
