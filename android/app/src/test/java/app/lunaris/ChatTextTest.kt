package app.lunaris

import app.lunaris.ui.chat.extractInlineMath
import app.lunaris.ui.chat.latexToUnicode
import app.lunaris.ui.chat.normalizeLatexForJLatexMath
import app.lunaris.ui.chat.replaceInlineMathToUnicode
import app.lunaris.ui.chat.splitFences
import app.lunaris.ui.screens.skillArchive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ChatTextTest {
    @Test
    fun fencedCodeIsSplitOut() {
        val parts = splitFences("说明\n```kotlin\nval a = 1\n```\n结尾")
        assertEquals(listOf(false, true, false), parts.map { it.first })
        assertEquals("val a = 1", parts[1].second)
    }

    @Test
    fun unclosedFenceRunsToEnd() {
        val parts = splitFences("前\n```\nline1\nline2")
        assertEquals("line1\nline2", parts.last().second)
        assertTrue(parts.last().first)
    }

    @Test
    fun plainMarkdownSkillIsZipped() {
        val (name, bytes) = skillArchive("SKILL.md", "---\nname: x\n---\n".toByteArray())
        assertEquals("SKILL.zip", name)
        assertEquals('P'.code.toByte(), bytes[0])
        val same = skillArchive("a.zip", byteArrayOf('P'.code.toByte(), 'K'.code.toByte(), 3, 4))
        assertEquals("a.zip", same.first)
    }

    @Test
    fun geometryProofInlineLatexExtractsAndConvertsCleanly() {
        val sample = """
            **证明：**
            ${'$'}\because D${'$'} 为优弧 ${'$'}\widehat{ACB}${'$'} 的中点，
            ${'$'}\therefore \widehat{AD} = \widehat{BCD}${'$'}，
            ${'$'}\therefore \angle DAF = \angle ACD${'$'}（等弧所对的圆周角相等）。

            ${'$'}\because AC${'$'} 为 ${'$'}\odot O${'$'} 的直径，
            ${'$'}\therefore \angle ADC = 90^\circ${'$'}，即 ${'$'}\angle ADF + \angle CDE = 90^\circ${'$'}。

            又 ${'$'}\because DF \perp AC${'$'}，
            ${'$'}\therefore \angle DEC = 90^\circ${'$'}，
            ${'$'}\therefore${'$'} 在 ${'$'}\text{Rt}\triangle CDE${'$'} 中，${'$'}\angle ACD + \angle CDE = 90^\circ${'$'}。

            1. **先搭前半座桥（证 ${'$'}AF = DF${'$'}）**：用“中点得等角” + “双垂直（直径所对圆周角 + ${'$'}DF \perp AC${'$'}）倒角”，凑出 ${'$'}\angle ADF = \angle DAF${'$'}。
        """.trimIndent()

        val prep = extractInlineMath(sample)
        assertEquals(16, prep.formulas.size)
        assertFalse("No unparsed $ should remain: ${prep.markdown}", prep.markdown.contains("$"))

        val rendered = replaceInlineMathToUnicode(sample)
        assertTrue(rendered.contains("∵ D"))
        assertTrue(rendered.contains("⌒ACB"))
        assertTrue(rendered.contains("∴ ⌒AD = ⌒BCD"))
        assertTrue(rendered.contains("⊙O"))
        assertTrue(rendered.contains("∠DAF = ∠ACD"))
        assertTrue(rendered.contains("90°"))
        assertTrue(rendered.contains("DF ⊥ AC"))
        assertTrue(rendered.contains("Rt△CDE"))
        for (bad in listOf("because", "therefore", "widehat", "odot", "perp", "triangle", "90^")) {
            assertFalse("Raw LaTeX word '$bad' leaked into: $rendered", rendered.contains(bad))
        }
    }

    @Test
    fun currencyAndNumberLeadingMathCoexistSafely() {
        val line = "价格是 ${'$'}5，公式是 ${'$'}1 + 2 = 3${'$'}，代码 `${'$'}x${'$'}`，再来 ${'$'}10。"
        val prep = extractInlineMath(line)
        assertEquals(1, prep.formulas.size)
        assertEquals("1 + 2 = 3", prep.formulas[0]?.latex)
        assertTrue(prep.markdown.contains("`${'$'}x${'$'}`"))
        assertEquals("价格是 ${'$'}5，公式是 1 + 2 = 3，代码 `${'$'}x${'$'}`，再来 ${'$'}10。", replaceInlineMathToUnicode(line))

        assertEquals("""\widehat{ACB}""", normalizeLatexForJLatexMath("""\overarc{ACB}"""))
        assertEquals("""90^\circ""", normalizeLatexForJLatexMath("""90\degree"""))
        assertEquals("⌒ACB", latexToUnicode("""\wideparen{ACB}"""))
    }
}
