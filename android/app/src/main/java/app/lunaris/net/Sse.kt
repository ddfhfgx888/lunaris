package app.lunaris.net

import kotlinx.serialization.json.JsonObject

/** 后端发出的一条 SSE 事件：event 名 + data（JSON 对象）。 */
data class SseEvent(val event: String, val data: JsonObject)

/**
 * 增量解析 text/event-stream。按块（空行分隔）产出事件；
 * 与后端 chat_stream.go 的 `event: x\ndata: {...}\n\n` 格式对应，也兼容 \r\n 与多行 data。
 */
class SseParser {
    private val buf = StringBuilder()

    fun feed(chunk: String): List<Pair<String, String>> {
        buf.append(chunk.replace("\r\n", "\n"))
        val out = mutableListOf<Pair<String, String>>()
        while (true) {
            val i = buf.indexOf("\n\n")
            if (i < 0) break
            val block = buf.substring(0, i)
            buf.delete(0, i + 2)
            var event = "message"
            val data = StringBuilder()
            for (line in block.split('\n')) {
                when {
                    line.startsWith(":") -> Unit // 注释/心跳
                    line.startsWith("event:") -> event = line.substring(6).trim()
                    line.startsWith("data:") -> {
                        if (data.isNotEmpty()) data.append('\n')
                        data.append(line.substring(5).removePrefix(" "))
                    }
                }
            }
            if (data.isNotEmpty()) out += event to data.toString()
        }
        return out
    }

    /** 流结束时冲洗尚未以空行结尾的末帧事件，防止 EOF 丢帧。 */
    fun flush(): List<Pair<String, String>> {
        if (buf.isBlank()) {
            buf.clear()
            return emptyList()
        }
        return feed("\n\n")
    }
}
