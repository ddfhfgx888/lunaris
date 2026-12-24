package app.lunaris.data

import app.lunaris.net.Msg

/** 发送消息时本地临时消息与服务端结果的合并（与网页端 chatSync.ts 一致）。只有纯函数。 */
object ChatSync {
    const val TMP_U = "tmp-u"
    const val TMP_A = "tmp-a"

    private fun isTemp(id: String) = id == TMP_U || id == TMP_A

    /** 发送没有成功（服务端没收到或拒绝了）：去掉临时消息。 */
    fun dropTemp(msgs: List<Msg>): List<Msg> = msgs.filterNot { isTemp(it.id) }

    /** 服务端是否已经有发送之前没有的消息，即这次发送其实已经收到。 */
    fun hasNew(server: List<Msg>, before: Set<String>): Boolean = server.any { it.id !in before }

    fun generating(msgs: List<Msg>): Boolean = msgs.any { it.status == "streaming" }

    /** 不再有数据进来时，把仍显示为“生成中”的消息改成结束状态：用户点了停止是 stopped，连接断开是 error。 */
    fun endStreaming(msgs: List<Msg>, stopped: Boolean, error: String): List<Msg> = msgs.map { m ->
        if (m.status != "streaming") m
        else m.copy(
            status = if (stopped) "stopped" else "error",
            content = m.content.copy(
                error = if (stopped) m.content.error else error,
                steps = m.content.steps?.map { if (it.running || it.confirming) it.copy(running = false, confirming = false) else it },
            ),
        )
    }

    /** 用服务端的列表替换本地列表；服务端还没保存完的那条保留本地已经收到的内容。 */
    fun mergeServer(local: List<Msg>, server: List<Msg>): List<Msg> {
        val mine = local.associateBy { it.id }
        return server.map { m ->
            val l = if (m.status == "streaming") mine[m.id] else null
            if (l != null && l.content.text.length >= m.content.text.length) m.copy(content = l.content) else m
        }
    }

    /** 退回没发出的文字：用户这时已经输入了别的内容就接在后面，两段都保留。 */
    fun giveBack(returned: String, typed: String): String = if (typed.isBlank() || typed == returned) returned else returned + "\n" + typed
}
