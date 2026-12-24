package app.lunaris.ui.chat

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import kotlinx.coroutines.delay

/**
 * 流式输出平滑（与 Web 的 smoothStream 对齐，只在渲染层）：显示文本按 max(70, 积压量×3.5) 字符/秒追赶已收到的文本，
 * 50ms 提交一次；流自然结束后 1 秒内追平；`instant`（点了停止 / 出错）立刻显示全部；不拆开 emoji 代理对。
 * 不在流式中的消息（历史记录）直接显示全文。
 */
@Composable
internal fun rememberSmoothText(full: String, streaming: Boolean, instant: Boolean): String {
    var shown by remember { mutableIntStateOf(if (streaming) 0 else full.length) }
    val latest by rememberUpdatedState(full)
    LaunchedEffect(streaming, instant) {
        if (instant) { shown = latest.length; return@LaunchedEffect }
        if (!streaming && shown >= latest.length) return@LaunchedEffect
        var frac = 0f
        var last = System.nanoTime()
        val endedAt = last
        while (streaming || shown < latest.length) {
            delay(50)
            val now = System.nanoTime()
            val dt = (now - last) / 1e9f
            last = now
            val backlog = latest.length - shown
            if (backlog <= 0) continue
            var rate = maxOf(70f, backlog * 3.5f)
            if (!streaming) {
                val left = (1f - (now - endedAt) / 1e9f).coerceAtLeast(0.05f)
                rate = maxOf(rate, backlog / left)
            }
            frac += rate * dt
            val n = frac.toInt()
            frac -= n
            var next = minOf(latest.length, shown + n)
            if (next in 1 until latest.length && latest[next - 1].isHighSurrogate()) next++
            shown = minOf(latest.length, next)
        }
    }
    return if (shown >= full.length) full else full.substring(0, shown)
}
