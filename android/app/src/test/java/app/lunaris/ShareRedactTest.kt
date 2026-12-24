package app.lunaris

import app.lunaris.data.ShareRedact
import app.lunaris.data.ShareRedact.Override
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ShareRedactTest {
    private val sel = mapOf("a" to "电话 13812345678", "b" to "密码 hunter22")
    private val done = mapOf("a" to Override("电话 [已脱敏]", "电话 [已脱敏]"))

    @Test
    fun selectingMoreAfterRedactionIsNotRedacted() {
        assertTrue(ShareRedact.allClean(sel - "b", done))
        assertFalse(ShareRedact.allClean(sel, done))
        assertEquals(setOf("b"), ShareRedact.untouched(sel, done))
        assertEquals(setOf("b"), ShareRedact.toRedact(sel, done))
    }

    @Test
    fun oneManualEditDoesNotMarkEverythingRedacted() {
        val o = mapOf("a" to Override("改过"))
        assertFalse(ShareRedact.allClean(sel, o))
        assertFalse(ShareRedact.allClean(sel - "b", o))
        assertEquals(ShareRedact.State.Edited, ShareRedact.state(sel.getValue("a"), Override(sel.getValue("a"), "电话 [已脱敏]")))
        assertEquals(sel.keys - "b", ShareRedact.toRedact(sel - "b", done))
    }
}
