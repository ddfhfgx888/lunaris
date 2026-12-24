package app.lunaris.ui.components

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp

/** Material 图标集里没有的几个图标（线条风格，2.0 线宽圆头）。 */
object LunarisIcons {
    /** 三条线、长度递减的菜单图标（侧栏入口）。 */
    val MenuShort: ImageVector by lazy {
        ImageVector.Builder("MenuShort", 24.dp, 24.dp, 24f, 24f).apply {
            path(fill = null, stroke = SolidColor(Color.Black), strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round) {
                moveTo(4f, 7f); lineTo(20f, 7f)
                moveTo(4f, 12f); lineTo(15f, 12f)
                moveTo(4f, 17f); lineTo(9.5f, 17f)
            }
        }.build()
    }

    /** 临时对话（不保存历史）：虚线圆环里一弯新月，安静、不留痕迹的意思。 */
    val Ghost: ImageVector by lazy {
        ImageVector.Builder("Incognito", 24.dp, 24.dp, 24f, 24f).apply {
            path(fill = null, stroke = SolidColor(Color.Black), strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round) {
                moveTo(20.91f, 13.25f); arcTo(9f, 9f, 0f, false, true, 19.09f, 17.54f)
                moveTo(17.42f, 19.19f); arcTo(9f, 9f, 0f, false, true, 13.10f, 20.93f)
                moveTo(10.75f, 20.91f); arcTo(9f, 9f, 0f, false, true, 6.46f, 19.09f)
                moveTo(4.81f, 17.42f); arcTo(9f, 9f, 0f, false, true, 3.07f, 13.10f)
                moveTo(3.09f, 10.75f); arcTo(9f, 9f, 0f, false, true, 4.91f, 6.46f)
                moveTo(6.58f, 4.81f); arcTo(9f, 9f, 0f, false, true, 10.90f, 3.07f)
                moveTo(13.25f, 3.09f); arcTo(9f, 9f, 0f, false, true, 17.54f, 4.91f)
                moveTo(19.19f, 6.58f); arcTo(9f, 9f, 0f, false, true, 20.93f, 10.90f)
            }
            path(fill = null, stroke = SolidColor(Color.Black), strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round) {
                moveTo(13.4f, 7.3f)
                arcTo(4.9f, 4.9f, 0f, true, false, 13.4f, 16.7f)
                arcTo(7f, 7f, 0f, false, true, 13.4f, 7.3f)
                close()
            }
        }.build()
    }
}
