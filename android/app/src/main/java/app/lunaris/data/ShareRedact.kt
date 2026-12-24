package app.lunaris.data

/** 分享前脱敏的逐条状态（与网页端 shareRedact.ts 一致）。只有纯函数。 */
object ShareRedact {
    /** 某条消息的替换文字；[clean] 是脱敏返回的结果，用户之后又改过就与 [text] 不同。 */
    data class Override(val text: String, val clean: String? = null)

    enum class State { Raw, Clean, Edited }

    fun state(original: String, o: Override?): State = when {
        o == null -> State.Raw
        o.clean != null && o.clean == o.text -> State.Clean
        o.clean == null && o.text == original -> State.Raw
        else -> State.Edited
    }

    /** 选中的每一条都经过脱敏且没有再改动，才能标为“已脱敏”。参数为 id → 原文。 */
    fun allClean(selected: Map<String, String>, o: Map<String, Override>): Boolean =
        selected.isNotEmpty() && selected.all { (id, text) -> state(text, o[id]) == State.Clean }

    /** 用过脱敏之后才选中的消息：还是原文，不能直接发布。 */
    fun untouched(selected: Map<String, String>, o: Map<String, Override>): Set<String> =
        selected.filter { (id, text) -> state(text, o[id]) == State.Raw }.keys

    /** 下一次脱敏要送出的消息：只送没处理过或改过的；都处理过则全部重做。 */
    fun toRedact(selected: Map<String, String>, o: Map<String, Override>): Set<String> =
        selected.filter { (id, text) -> state(text, o[id]) != State.Clean }.keys.ifEmpty { selected.keys }
}
