package app.lunaris.data

import app.lunaris.net.Msg

/** 消息树：从叶子回溯得到当前分支；同一父节点下同角色的多个子节点即“版本”。 */
object MessageTree {
    fun pathTo(msgs: List<Msg>, leafId: String?): List<Msg> {
        val byId = msgs.associateBy { it.id }
        val out = ArrayList<Msg>()
        var cur = (leafId ?: msgs.lastOrNull()?.id)?.let(byId::get)
        val seen = HashSet<String>()
        while (cur != null && seen.add(cur.id)) {
            out += cur
            cur = cur.parentId?.let(byId::get)
        }
        return out.asReversed()
    }

    fun siblings(msgs: List<Msg>, m: Msg): List<Msg> =
        msgs.filter { it.parentId == m.parentId && it.role == m.role }

    /** 切换到某个版本后，沿最新的子节点一路走到叶子。 */
    fun deepestLeaf(msgs: List<Msg>, from: Msg): String {
        var cur = from
        val seen = hashSetOf(cur.id)
        while (true) {
            val next = msgs.lastOrNull { it.parentId == cur.id } ?: return cur.id
            if (!seen.add(next.id)) return cur.id
            cur = next
        }
    }
}
