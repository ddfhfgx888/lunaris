package app.lunaris.net

import app.lunaris.i18n.tr
import kotlinx.serialization.Serializable

@Serializable
data class DeviceRoot(val id: String = "", val label: String = "")

/** `GET /me/devices` 里的一台电脑。 */
@Serializable
data class Device(
    val id: String = "",
    val name: String = "",
    val platform: String = "",
    val legacy: Boolean = false,
    val online: Boolean = false,
    val busy: Boolean = false,
    val remoteEnabled: Boolean = false,
    val remoteMode: String = "",
    val roots: List<DeviceRoot> = emptyList(),
    val selectable: Boolean = false,
    val unavailableReason: String? = null,
    val lastSeenAt: String? = null,
) {
    /** 不可选时的原因（服务端给的是代码，这里换成中文）。 */
    val reasonText: String? get() = when (unavailableReason) {
        "plan" -> planText(tr("当前套餐不含远程控制"), tr("管理员未开放远程控制"))
        "offline" -> tr("不在线") + (lastSeenAt?.takeIf { it.isNotBlank() }?.let { tr("（最近在线 {0}）", it.take(16).replace('T', ' ')) } ?: "")
        "remote_disabled" -> tr("电脑上未开启远程控制")
        "no_roots" -> tr("电脑上未勾选允许远程访问的文件夹")
        "busy" -> tr("正在执行另一个远程任务")
        "legacy" -> tr("客户端版本过旧，请在电脑上升级")
        else -> null
    }
}

@Serializable
data class RemoteInfo(val level: String = "off", val maxDevices: Int = 0, val remoteCallsPerDay: Int = 0, val remoteCallsToday: Int = 0)

@Serializable
data class DeviceList(val data: List<Device> = emptyList(), val remote: RemoteInfo = RemoteInfo())

@Serializable
data class RenameDeviceReq(val name: String)

/** `GET /me/remote-audit` 的一条：远程操作记录（不含文件内容）。 */
@Serializable
data class RemoteAuditItem(
    val id: Long = 0,
    val deviceName: String = "",
    val tool: String = "",
    val argsSummary: String = "",
    val resultSummary: String = "",
    val result: String = "",
    val client: String = "",
    val createdAt: String = "",
)

@Serializable
data class RemoteAuditList(val data: List<RemoteAuditItem> = emptyList(), val nextBefore: Long? = null)
