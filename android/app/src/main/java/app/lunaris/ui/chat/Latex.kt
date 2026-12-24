package app.lunaris.ui.chat

import android.graphics.Bitmap
import android.graphics.Canvas
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Mono
import com.mikepenz.markdown.compose.LocalMarkdownColors
import com.mikepenz.markdown.compose.LocalMarkdownTypography
import com.mikepenz.markdown.compose.components.MarkdownComponents
import com.mikepenz.markdown.compose.components.markdownComponents
import com.mikepenz.markdown.m3.Markdown
import com.mikepenz.markdown.model.MarkdownTypography
import com.mikepenz.markdown.utils.buildMarkdownAnnotatedString
import org.intellij.markdown.MarkdownElementTypes
import org.intellij.markdown.MarkdownTokenTypes
import org.intellij.markdown.ast.ASTNode
import org.intellij.markdown.ast.getTextInNode
import ru.noties.jlatexmath.JLatexMathAndroid
import ru.noties.jlatexmath.JLatexMathDrawable
import kotlin.math.roundToInt

/** 正文拆分结果：普通 Markdown 文字，或一条独立成行的公式（`$$…$$`、`\[…\]`）。 */
internal sealed interface MathPart {
    data class Text(val text: String) : MathPart
    data class Block(val latex: String) : MathPart
}

internal data class InlineFormula(val latex: String, val unicode: String)
internal data class PreparedMathMarkdown(val markdown: String, val formulas: Map<Int, InlineFormula>)

private val blockRe = Regex("""\$\$([\s\S]+?)\$\$|\\\[([\s\S]+?)\\\]""")
private val tokenRe = Regex("\uE000(\\d+)\uE001")

@Volatile
private var jlatexInitialized = false

private data class RenderedFormula(val bitmap: ImageBitmap, val widthPx: Int, val heightPx: Int)

private val formulaCache = object : LruCache<String, RenderedFormula>(256) {}

private fun ensureJLatexInit(context: android.content.Context) {
    if (!jlatexInitialized) {
        synchronized(formulaCache) {
            if (!jlatexInitialized) {
                runCatching { JLatexMathAndroid.init(context.applicationContext) }
                jlatexInitialized = true
            }
        }
    }
}

private fun containsCjk(s: String): Boolean = s.any { ch ->
    val c = ch.code
    c in 0x4E00..0x9FFF || c in 0x3400..0x4DBF || c in 0x3000..0x303F || c in 0xFF00..0xFFEF
}

/** 把国内中学数学 / KaTeX 常见别名规整为 JLatexMath 原生支持的命令。 */
internal fun normalizeLatexForJLatexMath(raw: String): String {
    var s = raw.trim()
    // 弧记号 \overarc{ACB} / \wideparen{ACB} / \arc{ACB} → \widehat{ACB}（使用 lambda 避免 Regex 替换串吞掉反斜杠）
    s = s.replace(Regex("""\\(?:overarc|wideparen|arc)\b""")) { """\widehat""" }
    // \degree → ^\circ（避免 90\degree 在 JLatexMath 中报错）
    s = s.replace(Regex("""\\degree\b""")) { """^\circ""" }
    // 常见 AMS / KaTeX 别名
    s = s.replace(Regex("""\\leqslant\b""")) { """\leq""" }
    s = s.replace(Regex("""\\geqslant\b""")) { """\geq""" }
    s = s.replace(Regex("""\\implies\b""")) { """\Rightarrow""" }
    s = s.replace(Regex("""\\iff\b""")) { """\Leftrightarrow""" }
    s = s.replace(Regex("""\\varnothing\b""")) { """\emptyset""" }
    s = s.replace(Regex("""\\dots\b""")) { """\ldots""" }
    s = s.replace(Regex("""\\bm\b""")) { """\boldsymbol""" }
    return s
}

private fun renderLatexBitmap(
    context: android.content.Context,
    latex: String,
    textPx: Float,
    colorInt: Int,
    paddingPx: Int,
): RenderedFormula? {
    val norm = normalizeLatexForJLatexMath(latex)
    if (norm.isEmpty()) return null
    val key = "$norm|$colorInt|${textPx.roundToInt()}|$paddingPx"
    synchronized(formulaCache) {
        formulaCache.get(key)?.let { return it }
    }
    ensureJLatexInit(context)
    val rendered = runCatching {
        val d = JLatexMathDrawable.builder(norm)
            .textSize(textPx)
            .color(colorInt)
            .padding(paddingPx)
            .build()
        val w = d.intrinsicWidth.coerceAtLeast(1)
        val h = d.intrinsicHeight.coerceAtLeast(1)
        val b = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
        d.setBounds(0, 0, w, h)
        d.draw(Canvas(b))
        RenderedFormula(b.asImageBitmap(), w, h)
    }.getOrNull() ?: return null
    synchronized(formulaCache) {
        formulaCache.put(key, rendered)
    }
    return rendered
}

/** 判断 `$...$` 中间内容是否确实是数学公式，而不是“$5 和 $10”这类货币误匹配。 */
internal fun isLikelyInlineMath(body: String, explicitParen: Boolean): Boolean {
    if (explicitParen) return true
    val t = body.trim()
    if (t.isEmpty()) return false
    // 以数字开头时：若不含数学运算符/命令/字母，或夹杂中文连接词且无运算符，则视为货币（如 "$5 和 $10"）
    val hasMathSyntax = t.any { it == '\\' || it == '^' || it == '_' || it == '=' || it == '+' || it == '-' || it == '*' || it == '/' || it == '<' || it == '>' || it == '(' || it == ')' || it == '{' || it == '}' }
    val hasLatin = t.any { it in 'a'..'z' || it in 'A'..'Z' }
    if (t[0].isDigit()) {
        if (containsCjk(t) && !hasMathSyntax) return false
        return hasMathSyntax || hasLatin
    }
    if (!hasMathSyntax && !hasLatin) return false
    // 排除前后两段价格误配成公式，例如 "$5 和 $10" 已因尾随空格被 inlineRe 挡掉，这里再兜底一次 "$5和$10"
    if (containsCjk(t) && !t.contains('\\') && !t.contains('=') && !t.contains('^') && !t.contains('_')) return false
    return true
}

/** 把正文按公式块拆开；块级公式（`$$…$$`、`\[…\]`）走 `MathPart.Block`，正文段保留原始行内公式供 `MathMarkdown` 排版。 */
internal fun splitMath(text: String): List<MathPart> {
    if ('$' !in text && "\\[" !in text && "\\(" !in text) return listOf(MathPart.Text(text))
    val out = mutableListOf<MathPart>()
    var last = 0
    for (m in blockRe.findAll(text)) {
        if (m.range.first > last) out += MathPart.Text(text.substring(last, m.range.first))
        out += MathPart.Block((m.groupValues[1].ifEmpty { m.groupValues[2] }).trim())
        last = m.range.last + 1
    }
    if (last < text.length) out += MathPart.Text(text.substring(last))
    return out
}

/** 提取行内公式（跳过行内代码 `` `…` ``），替换成私有区占位符供 `MathMarkdown` 用 `InlineTextContent` 精准排版。 */
internal fun extractInlineMath(text: String): PreparedMathMarkdown {
    if ('$' !in text && "\\(" !in text) return PreparedMathMarkdown(text, emptyMap())
    val formulas = LinkedHashMap<Int, InlineFormula>()
    var nextId = 0
    val parts = Regex("(`+[^`]*?`+)").splitKeepDelimiters(text)
    val sb = StringBuilder(text.length)
    for ((isCode, seg) in parts) {
        if (isCode) {
            sb.append(seg)
            continue
        }
        var i = 0
        while (i < seg.length) {
            // \( ... \) 显式行内公式
            if (seg[i] == '\\' && i + 1 < seg.length && seg[i + 1] == '(') {
                val nl = seg.indexOf('\n', i + 2)
                val close = seg.indexOf("\\)", i + 2)
                if (close > i + 2 && (nl < 0 || close < nl)) {
                    val body = seg.substring(i + 2, close).trim()
                    if (body.isNotEmpty()) {
                        val id = nextId++
                        formulas[id] = InlineFormula(latex = body, unicode = latexToUnicode(body))
                        sb.append('\uE000').append(id).append('\uE001')
                        i = close + 2
                        continue
                    }
                }
            }
            // 转义字符原样保留（如 \$）
            if (seg[i] == '\\' && i + 1 < seg.length) {
                sb.append(seg[i]).append(seg[i + 1])
                i += 2
                continue
            }
            // 单美元行内公式 $...$
            if (seg[i] == '$') {
                if (i + 1 < seg.length && seg[i + 1] == '$') {
                    sb.append("\\$\\$")
                    i += 2
                    continue
                }
                val prevOk = i == 0 || !seg[i - 1].let { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' || it == '_' }
                val nextOk = i + 1 < seg.length && !seg[i + 1].isWhitespace() && seg[i + 1] != '$'
                if (prevOk && nextOk) {
                    var close = -1
                    var j = i + 1
                    while (j < seg.length && seg[j] != '\n') {
                        if (seg[j] == '\\') { j += 2; continue }
                        if (seg[j] == '$') {
                            if (j + 1 < seg.length && seg[j + 1] == '$') break
                            if (!seg[j - 1].isWhitespace()) close = j
                            break
                        }
                        j++
                    }
                    if (close > i + 1) {
                        val body = seg.substring(i + 1, close)
                        if (isLikelyInlineMath(body, explicitParen = false)) {
                            val id = nextId++
                            formulas[id] = InlineFormula(latex = body.trim(), unicode = latexToUnicode(body))
                            sb.append('\uE000').append(id).append('\uE001')
                            i = close + 1
                            continue
                        }
                    }
                }
                // 普通美元符号（如金额 $5）转义给 Markdown，防止被误吞
                sb.append("\\$")
                i++
                continue
            }
            sb.append(seg[i])
            i++
        }
    }
    return PreparedMathMarkdown(sb.toString(), formulas)
}

/** 仅供纯文本 / 表格兜底：把行内公式直接转为完整 Unicode 数学符号。 */
internal fun replaceInlineMathToUnicode(text: String): String {
    val prep = extractInlineMath(text)
    if (prep.formulas.isEmpty()) return text
    return tokenRe.replace(prep.markdown) { m ->
        val id = m.groupValues[1].toIntOrNull()
        prep.formulas[id]?.unicode ?: ""
    }.replace("\\$", "$")
}

private fun Regex.splitKeepDelimiters(input: String): List<Pair<Boolean, String>> {
    val out = mutableListOf<Pair<Boolean, String>>()
    var last = 0
    for (m in findAll(input)) {
        if (m.range.first > last) out += false to input.substring(last, m.range.first)
        out += true to m.value
        last = m.range.last + 1
    }
    if (last < input.length) out += false to input.substring(last)
    return out
}

// ---------- 完整 LaTeX → Unicode 映射（用作无障碍/复制文本、含中文公式渲染与极少数不支持宏的兜底） ----------

private val mathSymbols = mapOf(
    // 希腊字母
    "alpha" to "α", "beta" to "β", "gamma" to "γ", "delta" to "δ", "epsilon" to "ε", "varepsilon" to "ε", "zeta" to "ζ", "eta" to "η",
    "theta" to "θ", "vartheta" to "ϑ", "iota" to "ι", "kappa" to "κ", "lambda" to "λ", "mu" to "μ", "nu" to "ν", "xi" to "ξ", "pi" to "π", "varpi" to "ϖ",
    "rho" to "ρ", "varrho" to "ϱ", "sigma" to "σ", "varsigma" to "ς", "tau" to "τ", "upsilon" to "υ", "phi" to "φ", "varphi" to "φ", "chi" to "χ", "psi" to "ψ", "omega" to "ω",
    "Gamma" to "Γ", "Delta" to "Δ", "Theta" to "Θ", "Lambda" to "Λ", "Xi" to "Ξ", "Pi" to "Π", "Sigma" to "Σ", "Upsilon" to "Υ", "Phi" to "Φ", "Psi" to "Ψ", "Omega" to "Ω",
    // 逻辑与几何核心符号（中学/大学数学高频）
    "because" to "∵", "therefore" to "∴", "angle" to "∠", "measuredangle" to "∡", "sphericalangle" to "∢",
    "triangle" to "△", "bigtriangleup" to "△", "triangledown" to "▽", "square" to "□", "Box" to "□", "diamond" to "◇", "lozenge" to "◊",
    "odot" to "⊙", "oplus" to "⊕", "otimes" to "⊗", "ominus" to "⊖", "oslash" to "⊘",
    "perp" to "⊥", "bot" to "⊥", "top" to "⊤", "parallel" to "∥", "nparallel" to "∦",
    "cong" to "≅", "ncong" to "≇", "sim" to "∽", "simeq" to "≃", "approx" to "≈", "asymp" to "≍", "equiv" to "≡", "propto" to "∝",
    "degree" to "°", "circ" to "∘", "prime" to "′", "ell" to "ℓ", "hbar" to "ℏ", "Re" to "ℜ", "Im" to "ℑ", "aleph" to "ℵ",
    // 运算符与比较
    "times" to "×", "cdot" to "·", "div" to "÷", "pm" to "±", "mp" to "∓", "ast" to "∗", "star" to "★", "bullet" to "•",
    "leq" to "≤", "le" to "≤", "leqslant" to "≤", "geq" to "≥", "ge" to "≥", "geqslant" to "≥", "neq" to "≠", "ne" to "≠",
    "ll" to "≪", "gg" to "≫", "prec" to "≺", "succ" to "≻",
    // 微积分与集合
    "infty" to "∞", "partial" to "∂", "nabla" to "∇", "sum" to "∑", "prod" to "∏", "coprod" to "∐",
    "int" to "∫", "iint" to "∬", "iiint" to "∭", "oint" to "∮",
    "in" to "∈", "notin" to "∉", "ni" to "∋", "subset" to "⊂", "supset" to "⊃", "subseteq" to "⊆", "supseteq" to "⊇",
    "nsubseteq" to "⊈", "subsetneq" to "⊊", "cup" to "∪", "cap" to "∩", "bigcup" to "⋃", "bigcap" to "⋂", "setminus" to "∖",
    "emptyset" to "∅", "varnothing" to "∅", "forall" to "∀", "exists" to "∃", "nexists" to "∄",
    "land" to "∧", "wedge" to "∧", "lor" to "∨", "vee" to "∨", "lnot" to "¬", "neg" to "¬", "vdash" to "⊢", "models" to "⊨",
    // 箭头
    "to" to "→", "rightarrow" to "→", "longrightarrow" to "⟶", "leftarrow" to "←", "longleftarrow" to "⟵",
    "Rightarrow" to "⇒", "Longrightarrow" to "⟹", "implies" to "⇒", "Leftarrow" to "⇐", "Longleftarrow" to "⟸",
    "leftrightarrow" to "↔", "longleftrightarrow" to "⟷", "Leftrightarrow" to "⇔", "Longleftrightarrow" to "⟺", "iff" to "⇔",
    "mapsto" to "↦", "uparrow" to "↑", "downarrow" to "↓", "updownarrow" to "↕", "nearrow" to "↗", "searrow" to "↘",
    // 省略号与函数名
    "ldots" to "…", "cdots" to "⋯", "dots" to "…", "vdots" to "⋮", "ddots" to "⋱",
    "sin" to "sin", "cos" to "cos", "tan" to "tan", "cot" to "cot", "sec" to "sec", "csc" to "csc",
    "arcsin" to "arcsin", "arccos" to "arccos", "arctan" to "arctan", "sinh" to "sinh", "cosh" to "cosh", "tanh" to "tanh",
    "log" to "log", "ln" to "ln", "lg" to "lg", "exp" to "exp", "lim" to "lim", "limsup" to "lim sup", "liminf" to "lim inf",
    "max" to "max", "min" to "min", "sup" to "sup", "inf" to "inf", "det" to "det", "gcd" to "gcd", "arg" to "arg", "deg" to "deg", "dim" to "dim", "ker" to "ker", "Pr" to "Pr",
    // 间距与定界符修饰
    "quad" to " ", "qquad" to "  ", "enspace" to " ", "thinspace" to " ", "space" to " ",
    "displaystyle" to "", "textstyle" to "", "scriptstyle" to "", "limits" to "", "nolimits" to "",
    "left" to "", "right" to "", "big" to "", "Big" to "", "bigg" to "", "Bigg" to "", "bigl" to "", "bigr" to "", "Bigl" to "", "Bigr" to "",
    "langle" to "⟨", "rangle" to "⟩", "lfloor" to "⌊", "rfloor" to "⌋", "lceil" to "⌈", "rceil" to "⌉", "lvert" to "|", "rvert" to "|", "lVert" to "‖", "rVert" to "‖", "Vert" to "‖", "vert" to "|", "mid" to "|",
    "," to " ", ";" to " ", ":" to " ", " " to " ", "!" to "", "{" to "{", "}" to "}", "%" to "%", "&" to "&", "#" to "#", "_" to "_",
)

private val blackboard = mapOf(
    "N" to "ℕ", "Z" to "ℤ", "Q" to "ℚ", "R" to "ℝ", "C" to "ℂ", "H" to "ℍ", "P" to "ℙ", "E" to "𝔼",
)

private const val SUP = "⁰¹²³⁴⁵⁶⁷⁸⁹⁺⁻⁼⁽⁾ⁿⁱ"
private const val SUB = "₀₁₂₃₄₅₆₇₈₉₊₋₌₍₎"

/** 完整 LaTeX → Unicode 转换：用于复制文本、无障碍朗读、含中文公式以及 JLatexMath 兜底。 */
internal fun latexToUnicode(src: String): String {
    var s = src.trim()
    // 先处理度数 90^\circ / 90^{\circ} → 90°（必须在 \circ → ∘ 之前！）
    s = s.replace(Regex("""\^\{\s*\\circ\s*\}|\^\\circ\b"""), "°")
    repeat(4) {
        s = s.replace(Regex("""\\(?:d|t)?frac\{([^{}]*)\}\{([^{}]*)\}""")) { "(${it.groupValues[1]})/(${it.groupValues[2]})" }
        s = s.replace(Regex("""\\binom\{([^{}]*)\}\{([^{}]*)\}""")) { "C(${it.groupValues[1]},${it.groupValues[2]})" }
        s = s.replace(Regex("""\\sqrt\[([^]]+)\]\{([^{}]*)\}""")) { "${it.groupValues[1]}√(${it.groupValues[2]})" }
        s = s.replace(Regex("""\\sqrt\{([^{}]*)\}""")) { "√(${it.groupValues[1]})" }
        // 弧记号：中文几何标准记法 ⌒ACB
        s = s.replace(Regex("""\\(?:widehat|overarc|wideparen|arc)\{([^{}]*)\}""")) { "⌒${it.groupValues[1]}" }
        s = s.replace(Regex("""\\overset\{\\frown\}\{([^{}]*)\}""")) { "⌒${it.groupValues[1]}" }
        // 向量 / 均值 / 上划线
        s = s.replace(Regex("""\\(?:vec|overrightarrow)\{([^{}]*)\}""")) { "${it.groupValues[1]}⃗" }
        s = s.replace(Regex("""\\(?:overline|bar)\{([^{}]*)\}""")) { m ->
            val v = m.groupValues[1]
            if (v.length == 1) "${v}\u0304" else v.map { "$it\u0305" }.joinToString("")
        }
        s = s.replace(Regex("""\\hat\{([^{}]*)\}""")) { "${it.groupValues[1]}\u0302" }
        s = s.replace(Regex("""\\tilde\{([^{}]*)\}""")) { "${it.groupValues[1]}\u0303" }
        s = s.replace(Regex("""\\dot\{([^{}]*)\}""")) { "${it.groupValues[1]}\u0307" }
        s = s.replace(Regex("""\\ddot\{([^{}]*)\}""")) { "${it.groupValues[1]}\u0308" }
        s = s.replace(Regex("""\\mathbb\{([^{}]*)\}""")) { m ->
            m.groupValues[1].map { blackboard[it.toString()] ?: it.toString() }.joinToString("")
        }
        s = s.replace(Regex("""\\(?:text|textrm|textbf|textit|mathrm|mathbf|mathit|mathsf|mathtt|mathcal|mathfrak|operatorname|boldsymbol|bm|boxed)\{([^{}]*)\}""")) {
            it.groupValues[1]
        }
    }
    s = s.replace(Regex("""\\([A-Za-z]+|[,;: !{}%&#_])""")) { mathSymbols[it.groupValues[1]] ?: it.groupValues[1] }
    fun conv(table: String, normal: String, raw: String): String? {
        if (raw.isEmpty()) return ""
        val sb = StringBuilder()
        for (ch in raw) {
            val i = normal.indexOf(ch)
            if (i < 0) return null
            sb.append(table[i])
        }
        return sb.toString()
    }
    s = s.replace(Regex("""\^\{([^{}]*)\}|\^([A-Za-z0-9])""")) {
        val raw = it.groupValues[1].ifEmpty { it.groupValues[2] }
        conv(SUP, "0123456789+-=()ni", raw) ?: "^($raw)"
    }
    s = s.replace(Regex("""_\{([^{}]*)\}|_([A-Za-z0-9])""")) {
        val raw = it.groupValues[1].ifEmpty { it.groupValues[2] }
        conv(SUB, "0123456789+-=()", raw) ?: "_$raw"
    }
    return s.replace("{", "").replace("}", "")
        // 去掉几何前缀符号后因 TeX 命令分隔产生的多余空格（如 "\angle DAF" → "∠DAF"、"\triangle CDE" → "△CDE"、"\odot O" → "⊙O"）
        .replace(Regex("""([∠∡∢△▽⊙□◇])\s+([A-Za-z])"""), "$1$2")
        .replace(Regex(" {2,}"), " ")
        .trim()
}

// ---------- Compose 渲染：块级 LatexBlock + 真正行内 JLatexMath 的 MathMarkdown ----------

/** 公式块：JLatexMath 排版成位图，宽于屏幕时可左右滑动；含中文或极少数不支持宏时优雅降级为完整 Unicode 数学符号。 */
@Composable
internal fun LatexBlock(latex: String) {
    val c = LunarisTheme.colors
    val context = LocalContext.current
    val density = LocalDensity.current
    val colorInt = c.text.toArgb()
    val textPx = with(density) { 19.dp.toPx() }
    val rendered = remember(latex, colorInt, textPx) {
        if (containsCjk(latex)) null else renderLatexBitmap(context, latex, textPx, colorInt, paddingPx = 6)
    }
    Box(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(vertical = 4.dp), contentAlignment = Alignment.Center) {
        if (rendered != null) {
            Image(
                rendered.bitmap,
                contentDescription = latexToUnicode(latex),
                modifier = Modifier.size(with(density) { rendered.widthPx.toDp() }, with(density) { rendered.heightPx.toDp() }),
            )
        } else {
            Text(latexToUnicode(latex), style = MaterialTheme.typography.bodyLarge, fontFamily = Mono, color = c.text)
        }
    }
}

/** 支持真正行内 LaTeX（JLatexMath + InlineTextContent）的 Markdown 渲染器，覆盖正文、标题、有序/无序列表与引用块。 */
@Composable
internal fun MathMarkdown(
    content: String,
    typography: MarkdownTypography,
    modifier: Modifier = Modifier,
) {
    val prep = remember(content) { extractInlineMath(content) }
    val comps = remember(prep.formulas) {
        if (prep.formulas.isEmpty()) null else buildMathMarkdownComponents(prep.formulas)
    }
    if (comps != null) {
        Markdown(content = prep.markdown, typography = typography, components = comps, modifier = modifier)
    } else {
        Markdown(content = prep.markdown, typography = typography, modifier = modifier)
    }
}

private fun buildMathMarkdownComponents(formulas: Map<Int, InlineFormula>): MarkdownComponents = markdownComponents(
    text = { m -> MathAnnotatedText(m.content, m.node, m.typography.text, formulas) },
    paragraph = { m -> MathAnnotatedText(m.content, m.node, m.typography.paragraph, formulas) },
    heading1 = { m -> MathHeaderNode(m.content, m.node, m.typography.h1, formulas) },
    heading2 = { m -> MathHeaderNode(m.content, m.node, m.typography.h2, formulas) },
    heading3 = { m -> MathHeaderNode(m.content, m.node, m.typography.h3, formulas) },
    heading4 = { m -> MathHeaderNode(m.content, m.node, m.typography.h4, formulas) },
    heading5 = { m -> MathHeaderNode(m.content, m.node, m.typography.h5, formulas) },
    heading6 = { m -> MathHeaderNode(m.content, m.node, m.typography.h6, formulas) },
    blockQuote = { m -> MathBlockQuoteNode(m.content, m.node, m.typography, formulas) },
    orderedList = { m -> MathListNode(m.content, m.node, m.typography, ordered = true, formulas = formulas, depth = 0) },
    unorderedList = { m -> MathListNode(m.content, m.node, m.typography, ordered = false, formulas = formulas, depth = 0) },
)

@Composable
private fun MathHeaderNode(content: String, node: ASTNode, style: TextStyle, formulas: Map<Int, InlineFormula>) {
    val inner = node.children.firstOrNull {
        it.type == MarkdownTokenTypes.ATX_CONTENT || it.type == MarkdownTokenTypes.SETEXT_CONTENT
    } ?: node
    MathAnnotatedText(content, inner, style, formulas, modifier = Modifier.padding(top = 6.dp, bottom = 2.dp))
}

@Composable
private fun MathBlockQuoteNode(content: String, node: ASTNode, typography: MarkdownTypography, formulas: Map<Int, InlineFormula>) {
    val barColor = LunarisTheme.colors.line
    Column(
        Modifier
            .fillMaxWidth()
            .drawBehind {
                drawLine(barColor, Offset(4.dp.toPx(), 2.dp.toPx()), Offset(4.dp.toPx(), size.height - 2.dp.toPx()), strokeWidth = 2.5.dp.toPx())
            }
            .padding(start = 14.dp, top = 2.dp, bottom = 2.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        val children = node.children.filter { it.type != MarkdownTokenTypes.BLOCK_QUOTE && it.type != MarkdownTokenTypes.EOL && it.type != MarkdownTokenTypes.WHITE_SPACE }
        if (children.isEmpty()) {
            MathAnnotatedText(content, node, typography.quote, formulas)
        } else {
            children.forEach { ch ->
                when (ch.type) {
                    MarkdownElementTypes.PARAGRAPH -> MathAnnotatedText(content, ch, typography.quote, formulas)
                    MarkdownElementTypes.ORDERED_LIST -> MathListNode(content, ch, typography, ordered = true, formulas = formulas, depth = 0)
                    MarkdownElementTypes.UNORDERED_LIST -> MathListNode(content, ch, typography, ordered = false, formulas = formulas, depth = 0)
                    else -> MathAnnotatedText(content, ch, typography.quote, formulas)
                }
            }
        }
    }
}

@Composable
private fun MathListNode(
    content: String,
    node: ASTNode,
    typography: MarkdownTypography,
    ordered: Boolean,
    formulas: Map<Int, InlineFormula>,
    depth: Int,
) {
    val c = LunarisTheme.colors
    val items = node.children.filter { it.type == MarkdownElementTypes.LIST_ITEM }
    Column(
        Modifier.fillMaxWidth().padding(start = if (depth > 0) 14.dp else 0.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        items.forEachIndexed { idx, item ->
            val rawMarker = item.children.firstOrNull {
                it.type == MarkdownTokenTypes.LIST_NUMBER || it.type == MarkdownTokenTypes.LIST_BULLET
            }?.getTextInNode(content)?.toString()?.trim()
            val marker = if (ordered) (rawMarker?.ifEmpty { "${idx + 1}." } ?: "${idx + 1}.") else "•"
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Top) {
                Text(
                    marker,
                    style = typography.list.copy(fontWeight = if (ordered) FontWeight.Medium else FontWeight.Normal),
                    color = c.text2,
                    modifier = Modifier.width(if (ordered) 24.dp else 16.dp),
                )
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    for (ch in item.children) {
                        when (ch.type) {
                            MarkdownTokenTypes.LIST_NUMBER, MarkdownTokenTypes.LIST_BULLET, MarkdownTokenTypes.WHITE_SPACE, MarkdownTokenTypes.EOL -> Unit
                            MarkdownElementTypes.PARAGRAPH -> MathAnnotatedText(content, ch, typography.list, formulas)
                            MarkdownElementTypes.ORDERED_LIST -> MathListNode(content, ch, typography, ordered = true, formulas = formulas, depth = depth + 1)
                            MarkdownElementTypes.UNORDERED_LIST -> MathListNode(content, ch, typography, ordered = false, formulas = formulas, depth = depth + 1)
                            MarkdownElementTypes.BLOCK_QUOTE -> MathBlockQuoteNode(content, ch, typography, formulas)
                            else -> MathAnnotatedText(content, ch, typography.list, formulas)
                        }
                    }
                }
            }
        }
    }
}

/**
 * 将 AST 文本节点构造成带样式的 `AnnotatedString`，把其中的 `\uE000id\uE001` 公式占位符替换为：
 * 1) 真实 `JLatexMathDrawable` 内联图片（`InlineTextContent`，精确按公式宽高排版并保持基线居中）；
 * 2) 含中文或极少数不支持宏时自动降级为完整 Unicode 数学符号，并完整保留粗体/链接等外层样式。
 */
@Composable
private fun MathAnnotatedText(
    content: String,
    node: ASTNode,
    style: TextStyle,
    formulas: Map<Int, InlineFormula>,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val density = LocalDensity.current
    val mdColors = LocalMarkdownColors.current
    val textColor = if (style.color != Color.Unspecified) style.color else mdColors.text
    val colorInt = textColor.toArgb()
    val fontSizeSp = if (style.fontSize.value > 0f) style.fontSize else 16.sp
    val formulaPx = with(density) { (fontSizeSp.value * 1.02f).sp.toPx() }

    val baseAnnotated = buildAnnotatedString {
        buildMarkdownAnnotatedString(content, node)
    }

    BoxWithConstraints(modifier.fillMaxWidth()) {
        val maxWpx = with(density) { maxWidth.toPx().coerceAtLeast(120f) }
        val (renderedText, inlineMap) = remember(baseAnnotated, formulas, colorInt, formulaPx, maxWpx) {
            expandMathTokens(baseAnnotated, formulas, context, density, colorInt, formulaPx, maxWpx)
        }
        Text(
            text = renderedText,
            style = style,
            color = textColor,
            inlineContent = inlineMap,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

private fun expandMathTokens(
    base: AnnotatedString,
    formulas: Map<Int, InlineFormula>,
    context: android.content.Context,
    density: androidx.compose.ui.unit.Density,
    colorInt: Int,
    formulaPx: Float,
    maxWidthPx: Float,
): Pair<AnnotatedString, Map<String, InlineTextContent>> {
    val raw = base.text
    if ('\uE000' !in raw) return base to emptyMap()

    val inlineMap = LinkedHashMap<String, InlineTextContent>()
    val offsetMap = IntArray(raw.length + 1)
    var slot = 0

    val out = buildAnnotatedString {
        var cursor = 0
        for (m in tokenRe.findAll(raw)) {
            if (m.range.first > cursor) {
                val segStart = length
                append(raw, cursor, m.range.first)
                for (i in cursor..m.range.first) offsetMap[i] = segStart + (i - cursor)
            }
            val tokenStart = length
            val id = m.groupValues[1].toIntOrNull()
            val formula = id?.let { formulas[it] }
            if (formula == null) {
                for (i in m.range.first..(m.range.last + 1)) offsetMap[i] = tokenStart
            } else {
                val rendered = if (containsCjk(formula.latex)) null else renderLatexBitmap(context, formula.latex, formulaPx, colorInt, paddingPx = 2)
                if (rendered != null) {
                    val scale = if (rendered.widthPx > maxWidthPx) maxWidthPx / rendered.widthPx.toFloat() else 1f
                    val drawW = (rendered.widthPx * scale).coerceAtLeast(1f)
                    val drawH = (rendered.heightPx * scale).coerceAtLeast(1f)
                    val wSp = with(density) { drawW.toSp() }
                    val hSp = with(density) { drawH.toSp() }
                    val inlineId = "lx_m_${id}_${slot++}"
                    val alt = formula.unicode.ifEmpty { " " }
                    appendInlineContent(inlineId, alt)
                    inlineMap[inlineId] = InlineTextContent(
                        placeholder = Placeholder(width = wSp, height = hSp, placeholderVerticalAlign = PlaceholderVerticalAlign.TextCenter),
                    ) {
                        Image(
                            bitmap = rendered.bitmap,
                            contentDescription = alt,
                            contentScale = ContentScale.Fit,
                            modifier = Modifier.fillMaxSize(),
                        )
                    }
                } else {
                    append(formula.unicode)
                }
                val tokenEnd = length
                offsetMap[m.range.first] = tokenStart
                for (i in (m.range.first + 1)..(m.range.last + 1)) offsetMap[i] = tokenEnd
            }
            cursor = m.range.last + 1
        }
        if (cursor <= raw.length) {
            val tailStart = length
            if (cursor < raw.length) append(raw, cursor, raw.length)
            for (i in cursor..raw.length) offsetMap[i] = tailStart + (i - cursor)
        }
        // 还原所有外层 SpanStyle（粗体、斜体、行内代码、删除线等）与链接注解
        for (sr in base.spanStyles) {
            val s = offsetMap[sr.start.coerceIn(0, raw.length)]
            val e = offsetMap[sr.end.coerceIn(0, raw.length)]
            if (e > s) addStyle(sr.item, s, e)
        }
        for (pr in base.paragraphStyles) {
            val s = offsetMap[pr.start.coerceIn(0, raw.length)]
            val e = offsetMap[pr.end.coerceIn(0, raw.length)]
            if (e > s) addStyle(pr.item, s, e)
        }
        for (an in base.getStringAnnotations(0, raw.length)) {
            val s = offsetMap[an.start.coerceIn(0, raw.length)]
            val e = offsetMap[an.end.coerceIn(0, raw.length)]
            if (e > s) addStringAnnotation(an.tag, an.item, s, e)
        }
        for (lk in base.getLinkAnnotations(0, raw.length)) {
            val s = offsetMap[lk.start.coerceIn(0, raw.length)]
            val e = offsetMap[lk.end.coerceIn(0, raw.length)]
            if (e > s) {
                when (val item = lk.item) {
                    is androidx.compose.ui.text.LinkAnnotation.Url -> addLink(item, s, e)
                    is androidx.compose.ui.text.LinkAnnotation.Clickable -> addLink(item, s, e)
                }
            }
        }
    }
    return out to inlineMap
}
