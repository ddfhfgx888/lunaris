package app.lunaris

import app.lunaris.data.Artifacts
import app.lunaris.data.MessageTree
import app.lunaris.data.Segment
import app.lunaris.net.ApiClient
import app.lunaris.net.Msg
import app.lunaris.net.SseParser
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class LogicTest {
    @Test
    fun sseParsesSplitChunks() {
        val p = SseParser()
        assertEquals(emptyList<Pair<String, String>>(), p.feed("event: delta.text\ndata: {\"te"))
        val out = p.feed("xt\":\"你好\"}\n\nevent: message.end\r\ndata: {}\r\n\r\n")
        assertEquals(listOf("delta.text" to "{\"text\":\"你好\"}", "message.end" to "{}"), out)
    }

    @Test
    fun sseIgnoresComments() {
        assertEquals(emptyList<Pair<String, String>>(), SseParser().feed(": ping\n\n"))
    }

    @Test
    fun artifactsSplitClosedAndPartial() {
        val text = "前言\n<artifact identifier=\"page\" type=\"html\" title=\"页面\">\n```html\n<p>hi</p>\n```\n</artifact>\n后记<artifact identifier='b' type='svg'>"
        val segs = Artifacts.split(text)
        assertEquals(4, segs.size)
        val a = (segs[1] as Segment.Art).artifact
        assertEquals("page", a.identifier)
        assertEquals("<p>hi</p>", a.content)
        assertEquals(false, a.partial)
        val b = (segs[3] as Segment.Art).artifact
        assertTrue(b.partial)
        assertEquals("b", b.title)
    }

    @Test
    fun treeFollowsBranches() {
        val msgs = listOf(
            Msg("u1", null, "user"),
            Msg("a1", "u1", "assistant"),
            Msg("a2", "u1", "assistant"),
            Msg("u2", "a2", "user"),
        )
        assertEquals(listOf("u1", "a1"), MessageTree.pathTo(msgs, "a1").map { it.id })
        assertEquals(2, MessageTree.siblings(msgs, msgs[1]).size)
        assertEquals("u2", MessageTree.deepestLeaf(msgs, msgs[2]))
    }

    @Test
    fun serverAddressIsNormalized() {
        assertEquals("https://ai.example.com", ApiClient.normalizeServer(" ai.example.com/ "))
        assertEquals("http://10.0.2.2:8080", ApiClient.normalizeServer("http://10.0.2.2:8080/api/v1"))
    }

    @Test
    fun downloadsResolveUrlAndSize() {
        assertEquals("https://a.com/downloads/x.exe", app.lunaris.data.Downloads.resolveUrl("https://a.com/", "/downloads/x.exe"))
        assertEquals("https://a.com/downloads/x.exe", app.lunaris.data.Downloads.resolveUrl("https://a.com", "downloads/x.exe"))
        assertEquals("https://cdn.io/x.exe", app.lunaris.data.Downloads.resolveUrl("https://a.com", "https://cdn.io/x.exe"))
        assertEquals("https://a.com/app/", app.lunaris.data.Downloads.webUrl("https://a.com/"))
        assertEquals("", app.lunaris.data.Downloads.formatSize(0))
        assertEquals("100.0 MB", app.lunaris.data.Downloads.formatSize(100L * 1048576))
    }

    @Test
    fun downloadsParseIgnoresUnknownAndMissing() {
        val json = kotlinx.serialization.json.Json { ignoreUnknownKeys = true }
        val r = json.decodeFromString(
            app.lunaris.data.DownloadsResp.serializer(),
            """{"clients":[{"platform":"windows","version":"1.2.0","url":"/d/w.exe","size":2048,"extra":1}]}""",
        )
        assertEquals("1.2.0", app.lunaris.data.Downloads.of(r.clients, "windows")?.version)
        assertEquals(null, app.lunaris.data.Downloads.of(r.clients, "android"))
    }
}
