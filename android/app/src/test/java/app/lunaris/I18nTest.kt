package app.lunaris

import app.lunaris.i18n.I18n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class I18nTest {
    @Test
    fun followsSystemUnlessChosen() {
        assertEquals("zh", I18n.resolve("system", "zh"))
        assertEquals("en", I18n.resolve("system", "fr"))
        assertEquals("zh", I18n.resolve("zh", "en"))
    }

    @Test
    fun translatesWithArguments() {
        assertEquals("Version 2", I18n.translate("版本 {0}", true, arrayOf(2)))
        assertEquals("版本 2", I18n.translate("版本 {0}", false, arrayOf(2)))
    }

    @Test
    fun singularForOne() {
        assertEquals(" · 1 person", I18n.translate(" · {0} 人", true, arrayOf(1)))
        assertEquals(" · 2 people", I18n.translate(" · {0} 人", true, arrayOf(2)))
        assertEquals("1 connector", I18n.translate("{0} 个连接器", true, arrayOf(1)))
        assertEquals("3 documents · 1 linked chat", I18n.translate("{0} 个文档 · {1} 条关联对话", true, arrayOf(3, 1)))
        assertEquals("11 tools", I18n.translate("{0} 个工具", true, arrayOf(11)))
    }

    @Test
    fun stepSummaryHidesRawData() {
        assertEquals("找到 5 条结果", app.lunaris.ui.chat.stepSummary("找到 5 条结果"))
        assertEquals("", app.lunaris.ui.chat.stepSummary(" {\"ok\":true}"))
        assertEquals("退出码 0", app.lunaris.ui.chat.stepSummary("退出码 0"))
    }

    @Test
    fun clearingCodeSendsNull() {
        val json = kotlinx.serialization.json.Json { explicitNulls = false }
        val o = app.lunaris.net.withoutCode(kotlinx.serialization.json.JsonObject(mapOf("name" to kotlinx.serialization.json.JsonPrimitive("a"))))
        assertEquals("""{"name":"a","code":null}""", json.encodeToString(kotlinx.serialization.json.JsonObject.serializer(), o))
    }

    @Test
    fun importReportsWhatItSkips() {
        val big = ByteArray(17 * 1024 * 1024) { 'a'.code.toByte() }
        val zip = java.io.ByteArrayOutputStream().also { b ->
            java.util.zip.ZipOutputStream(b).use { z ->
                z.putNextEntry(java.util.zip.ZipEntry("big.json")); z.write(big)
                z.putNextEntry(java.util.zip.ZipEntry("ok.md")); z.write("hi".toByteArray())
                z.putNextEntry(java.util.zip.ZipEntry("photo.png")); z.write(1)
            }
        }.toByteArray()
        val (files, skipped) = app.lunaris.ui.screens.extractImportFiles(listOf(Triple("a.zip", "", zip), Triple("b.json", "", "{}".toByteArray())))
        assertEquals(listOf("ok.md", "b.json"), files.map { it.path })
        assertEquals(1, skipped)
    }

    /** 源码里每个 tr("…") 都要有英文，占位符要一致。 */
    @Test
    fun everyKeyHasEnglish() {
        val call = Regex("""\btr\("((?:[^"\\$]|\\.|\$(?![A-Za-z_{]))*)"""")
        val holder = Regex("""\{\d+\}""")
        val missing = mutableListOf<String>()
        File("src/main/java").walk().filter { it.extension == "kt" }.forEach { f ->
            call.findAll(f.readText()).forEach { m ->
                val key = m.groupValues[1].replace("\\n", "\n").replace("\\\"", "\"").replace("\\\\", "\\").replace("\\$", "$")
                val en = I18n.en[key]
                if (en == null) missing += "${f.name}: $key"
                else if (holder.findAll(key).map { it.value }.sorted().toList() != holder.findAll(en).map { it.value }.sorted().toList()) missing += "${f.name} (placeholders): $key"
            }
        }
        assertTrue(missing.joinToString("\n"), missing.isEmpty())
    }
}
