package app.lunaris.ui.chat

private val sepRe = Regex("""^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$""")

private fun isRow(l: String) = l.contains('|') && l.isNotBlank()

/** 拆出 Markdown 表格（表头行 + `---` 分隔行 + 数据行）。返回 (是否表格, 内容)，其余正文原样保留。 */
internal fun splitTablesImpl(text: String): List<Pair<Boolean, String>> {
    if ('|' !in text) return listOf(false to text)
    val lines = text.split("\n")
    val out = mutableListOf<Pair<Boolean, String>>()
    val buf = StringBuilder()
    var i = 0
    while (i < lines.size) {
        if (isRow(lines[i]) && i + 1 < lines.size && '-' in lines[i + 1] && sepRe.matches(lines[i + 1])) {
            if (buf.isNotEmpty()) { out += false to buf.toString().trimEnd('\n'); buf.clear() }
            var j = i + 2
            while (j < lines.size && isRow(lines[j])) j++
            out += true to lines.subList(i, j).joinToString("\n")
            i = j
        } else {
            buf.append(lines[i]).append('\n')
            i++
        }
    }
    if (buf.isNotEmpty()) out += false to buf.toString().trimEnd('\n')
    return out
}
