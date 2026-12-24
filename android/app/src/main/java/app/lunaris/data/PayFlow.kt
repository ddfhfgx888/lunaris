package app.lunaris.data

import app.lunaris.net.PayOrder
import kotlinx.coroutines.CancellationException
import java.time.Instant
import java.time.OffsetDateTime

/** 还在等付款：待支付，而且不在人工核对中。 */
val PayOrder.awaitingPay: Boolean get() = status == "pending" && !underReview

/** 还能继续付款的订单：在等付款且没有过期。列表按时间从新到旧。 */
fun List<PayOrder>.unpaid(now: Instant = Instant.now()): PayOrder? = firstOrNull { o ->
    o.awaitingPay && runCatching { OffsetDateTime.parse(o.expiresAt).toInstant().isAfter(now) }.getOrDefault(true)
}

/** 取消订单的结果：order 为空表示已取消；否则订单还在，要继续显示。error 不为空时告诉用户没有取消成功。 */
data class CancelResult(val order: PayOrder?, val error: Throwable?)

/** 只有服务端确认取消后才放下订单；失败时重新查一次，查不到就保留原来的订单。 */
suspend fun cancelPayOrder(o: PayOrder, cancel: suspend () -> Unit, load: suspend () -> PayOrder): CancelResult {
    try {
        cancel()
        return CancelResult(null, null)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Throwable) {
        val now = try { load() } catch (c: CancellationException) { throw c } catch (_: Throwable) { o }
        return CancelResult(now, e.takeIf { now.awaitingPay })
    }
}