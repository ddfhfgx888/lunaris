package app.lunaris.ui.chat

import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.saveable.Saver

/** 是否在底部附近（距末尾不超过 [nearPx]）；列表还没量出来（没有可见项）时返回 null，不能当成“在底部”。 */
internal fun isNearBottom(lastVisible: Int?, lastEnd: Int, total: Int, viewportEnd: Int, nearPx: Float): Boolean? =
    lastVisible?.let { it == total - 1 && lastEnd - viewportEnd <= nearPx }

/** 阅读位置：第几条消息、滚过了这条消息的多少（0–1）。旋转后每条消息的高度会变，按像素恢复会落到别的段落。 */
internal data class ScrollAnchor(val index: Int, val fraction: Float) {
    fun offsetIn(itemSize: Int): Int = (itemSize * fraction).toInt()

    companion object {
        /** 没有保存过位置 */
        val NONE = ScrollAnchor(-1, 0f)

        fun of(index: Int, offset: Int, itemSize: Int) = ScrollAnchor(index, if (itemSize > 0) (offset.toFloat() / itemSize).coerceIn(0f, 1f) else 0f)

        /** 保存时（旋转、进后台）才从 [list] 读取当前位置。 */
        fun saver(list: LazyListState): Saver<ScrollAnchor, Any> = Saver(
            save = {
                val i = list.firstVisibleItemIndex
                val a = of(i, list.firstVisibleItemScrollOffset, list.layoutInfo.visibleItemsInfo.firstOrNull { it.index == i }?.size ?: 0)
                listOf(a.index, a.fraction)
            },
            restore = { v -> (v as List<*>).let { ScrollAnchor(it[0] as Int, it[1] as Float) } },
        )
    }
}
