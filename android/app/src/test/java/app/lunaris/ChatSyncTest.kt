package app.lunaris

import app.lunaris.data.ChatSync
import app.lunaris.data.MessageTree
import app.lunaris.net.Msg
import app.lunaris.net.MsgContent
import app.lunaris.net.Step
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ChatSyncTest {
    private val history = listOf(Msg("u1", null, "user"), Msg("a1", "u1", "assistant"))
    private val pending = history + Msg(ChatSync.TMP_U, "a1", "user", MsgContent("问题")) + Msg(ChatSync.TMP_A, ChatSync.TMP_U, "assistant", status = "streaming")

    @Test
    fun failedSendLeavesNoTrace() {
        assertEquals(history, ChatSync.dropTemp(pending))
        assertFalse(ChatSync.hasNew(history, setOf("u1", "a1")))
        assertTrue(ChatSync.hasNew(history + Msg("u2", "a1", "user"), setOf("u1", "a1")))
    }

    @Test
    fun brokenStreamStopsThinking() {
        val cut = Msg("a2", "u2", "assistant", MsgContent("写到一半", steps = listOf(Step("s", "web_search", running = true, confirming = true))), status = "streaming")
        val err = ChatSync.endStreaming(history + cut, stopped = false, error = "连接中断").last()
        assertEquals("error", err.status)
        assertEquals("连接中断", err.content.error)
        assertEquals("写到一半", err.content.text)
        assertFalse(err.content.steps!!.any { it.running || it.confirming })
        val stopped = ChatSync.endStreaming(listOf(cut), stopped = true, error = "连接中断").single()
        assertEquals("stopped", stopped.status)
        assertNull(stopped.content.error)
        assertEquals(history, ChatSync.endStreaming(history, false, "x"))
    }

    @Test
    fun serverResultWinsOnceSaved() {
        val local = listOf(Msg("a2", null, "assistant", MsgContent("已收到的较长内容"), status = "error"))
        assertEquals("已收到的较长内容", ChatSync.mergeServer(local, listOf(Msg("a2", null, "assistant", MsgContent("已收"), status = "streaming"))).single().content.text)
        assertEquals("已收", ChatSync.mergeServer(local, listOf(Msg("a2", null, "assistant", MsgContent("已收"), status = "stopped"))).single().content.text)
    }

    @Test
    fun returnedTextKeepsWhatWasTypedSince() {
        assertEquals("旧", ChatSync.giveBack("旧", " "))
        assertEquals("旧", ChatSync.giveBack("旧", "旧"))
        assertEquals("旧\n新", ChatSync.giveBack("旧", "新"))
    }

    @Test(timeout = 2000)
    fun loopInMessageTreeEnds() {
        val loop = listOf(Msg("a", "b", "user"), Msg("b", "a", "assistant"))
        MessageTree.deepestLeaf(loop, loop[0])
        assertEquals(2, MessageTree.pathTo(loop, "a").size)
    }
}
