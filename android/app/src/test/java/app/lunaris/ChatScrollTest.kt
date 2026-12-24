package app.lunaris

import app.lunaris.net.Device
import app.lunaris.net.planText
import app.lunaris.ui.chat.ScrollAnchor
import app.lunaris.ui.chat.isNearBottom
import org.junit.Assert.assertEquals
import org.junit.Test

class ChatScrollTest {
    @Test
    fun nearBottomIsUnknownBeforeLayout() {
        // 旋转后的第一帧还没有可见项：当成“在底部”会把翻看历史的用户拉回底部
        assertEquals(null, isNearBottom(null, 0, 8, 2000, 100f))
    }

    @Test
    fun nearBottomNeedsLastItemWithinThreshold() {
        assertEquals(true, isNearBottom(7, 2100, 8, 2000, 100f))
        assertEquals(false, isNearBottom(7, 2101, 8, 2000, 100f))
        assertEquals(false, isNearBottom(6, 1500, 8, 2000, 100f))
    }

    @Test
    fun anchorKeepsRelativePositionWhenHeightChanges() {
        val a = ScrollAnchor.of(3, 1200, 2400)
        assertEquals(3, a.index)
        assertEquals(700, a.offsetIn(1400))
        assertEquals(0, ScrollAnchor.of(0, 50, 0).offsetIn(900))
    }

    @Test
    fun planIsNotMentionedWithoutBilling() {
        assertEquals("plan", planText("plan", "admin", billingOn = true))
        assertEquals("admin", planText("plan", "admin", billingOn = false))
        app.lunaris.net.Billing.on = false
        try {
            assertEquals("管理员未开放远程控制", Device(id = "d", unavailableReason = "plan").reasonText)
        } finally {
            app.lunaris.net.Billing.on = true
        }
    }
}
