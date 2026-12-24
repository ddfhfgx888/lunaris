package app.lunaris.ui

import app.lunaris.i18n.tr
import android.content.Context
import android.widget.Toast
import androidx.compose.runtime.compositionLocalOf
import app.lunaris.net.PlanInfo
import app.lunaris.net.planText

/** 币种符号（来自 bootstrap.billing）。 */
val LocalCurrencySymbol = compositionLocalOf { "¥" }

/** 平台是否启用套餐与计费（bootstrap.billing.enabled）。 */
val LocalBillingOn = compositionLocalOf { true }

/** 金额显示：符号 + 数字（≥1 保留两位，更小的保留到 4 位，去掉多余的 0）。 */
fun money(symbol: String, v: Double): String {
    val digits = if (kotlin.math.abs(v) >= 1 || v == 0.0) 2 else 4
    val s = "%.${digits}f".format(java.util.Locale.US, v).trimEnd('0').trimEnd('.')
    return symbol + (if (s.isEmpty() || s == "-") "0" else s)
}

/** 当前套餐：登录后由根界面提供，各页据此隐藏 / 置灰被关闭的功能、在达到数量上限时禁用“新建”。 */
val LocalPlan = compositionLocalOf { PlanInfo() }

val NO_PLAN: String get() = planText(tr("当前套餐不包含此功能"), tr("管理员未开放此功能"))

fun PlanInfo.projectsFull(): Boolean = limits.maxProjects > 0 && usage.projects >= limits.maxProjects
fun PlanInfo.tasksFull(): Boolean = limits.maxScheduledTasks > 0 && usage.scheduledTasks >= limits.maxScheduledTasks

/** 单个文件大小上限（MB）：套餐没限制时按服务端硬上限 20MB。 */
fun PlanInfo.fileLimitMb(): Int = limits.maxFileMB.takeIf { it > 0 } ?: 20

fun toast(context: Context, text: String) = Toast.makeText(context, text, Toast.LENGTH_SHORT).show()
