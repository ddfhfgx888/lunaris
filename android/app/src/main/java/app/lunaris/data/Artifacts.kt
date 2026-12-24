package app.lunaris.data

/**
 * 解析模型回复中的 `<artifact identifier="" type="" title="">…</artifact>`（格式见后端 chat_stream.go 的 artifactGuide）。
 * 流式过程中标签可能尚未闭合：此时 partial = true，内容取到当前为止。
 */
data class Artifact(
    val identifier: String,
    val type: String,
    val title: String,
    val content: String,
    val partial: Boolean,
)

sealed interface Segment {
    data class Text(val text: String) : Segment
    data class Art(val artifact: Artifact) : Segment
}

object Artifacts {
    private val open = Regex("""<artifact\s+([^>]*)>""", RegexOption.IGNORE_CASE)
    private const val CLOSE = "</artifact>"
    private val leadingFence = Regex("""^\s*```[a-zA-Z0-9]*\n""")
    private val trailingFence = Regex("""\n```\s*$""")

    private fun attr(attrs: String, name: String): String {
        val m = Regex("""$name\s*=\s*"([^"]*)"""", RegexOption.IGNORE_CASE).find(attrs)
            ?: Regex("""$name\s*=\s*'([^']*)'""", RegexOption.IGNORE_CASE).find(attrs)
        return m?.groupValues?.get(1).orEmpty()
    }

    fun split(text: String): List<Segment> {
        val out = ArrayList<Segment>()
        var rest = text
        while (true) {
            val m = open.find(rest)
            if (m == null) {
                if (rest.isNotEmpty()) out += Segment.Text(rest)
                break
            }
            if (m.range.first > 0) out += Segment.Text(rest.substring(0, m.range.first))
            val after = rest.substring(m.range.last + 1)
            val end = after.indexOf(CLOSE, ignoreCase = true)
            val partial = end < 0
            val content = (if (partial) after else after.substring(0, end))
                .replace(leadingFence, "")
                .replace(trailingFence, "")
                .trim('\n')
            val attrs = m.groupValues[1]
            val id = attr(attrs, "identifier").ifEmpty { attr(attrs, "id") }.ifEmpty { "artifact" }
            out += Segment.Art(
                Artifact(
                    identifier = id,
                    type = attr(attrs, "type").ifEmpty { "code" }.lowercase(),
                    title = attr(attrs, "title").ifEmpty { id },
                    content = content,
                    partial = partial,
                )
            )
            if (partial) break
            rest = after.substring(end + CLOSE.length)
        }
        return out
    }

    fun of(text: String): List<Artifact> = split(text).mapNotNull { (it as? Segment.Art)?.artifact }

    /** 可在 WebView 里预览的文档；其他类型（code、markdown）用原生组件显示。 */
    fun previewDoc(a: Artifact): String? = when (a.type) {
        "html" -> a.content
        "svg" -> "<!doctype html><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">" +
            "<body style=\"margin:0;display:grid;place-items:center;min-height:100vh;background:#fff\">${a.content}</body>"
        else -> null
    }
}
