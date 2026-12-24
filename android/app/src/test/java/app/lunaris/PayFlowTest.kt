package app.lunaris

import app.lunaris.data.cancelPayOrder
import app.lunaris.data.unpaid
import app.lunaris.net.PayOrder
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import java.io.IOException
import java.time.Instant

class PayFlowTest {
    private val pending = PayOrder(id = "o1", status = "pending", expiresAt = "2026-12-24T10:00:00Z")

    @Test
    fun cancelClearsOrderOnlyAfterSuccess() = runBlocking {
        assertNull(cancelPayOrder(pending, {}, { error("不应查询") }).order)
        // 断网：订单保留并给出错误
        val off = cancelPayOrder(pending, { throw IOException("offline") }, { throw IOException("offline") })
        assertEquals("o1", off.order?.id)
        assertNotNull(off.error)
        // 服务端拒绝取消，因为刚好已经付款：显示已付款，不报错
        val paid = cancelPayOrder(pending, { throw IOException("409") }, { pending.copy(status = "paid") })
        assertEquals("paid", paid.order?.status)
        assertNull(paid.error)
        // 正在人工核对，不能取消：显示核对中，不报错
        val review = cancelPayOrder(pending, { throw IOException("409") }, { pending.copy(underReview = true) })
        assertEquals(true, review.order?.underReview)
        assertNull(review.error)
    }

    @Test
    fun findsOrderStillPayable() {
        val now = Instant.parse("2026-12-24T09:00:00Z")
        assertEquals("o1", listOf(PayOrder(id = "p", status = "paid"), pending).unpaid(now)?.id)
        assertNull(listOf(pending).unpaid(Instant.parse("2026-12-24T10:00:01Z")))
        assertNull(listOf(pending.copy(status = "closed")).unpaid(now))
        assertNull(listOf(pending.copy(underReview = true)).unpaid(now)) // 核对中的不能继续付款
    }
}