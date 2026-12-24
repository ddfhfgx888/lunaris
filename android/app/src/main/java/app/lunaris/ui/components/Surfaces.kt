package app.lunaris.ui.components

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.isTraversalGroup
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.theme.Springs

/** 卡片面：白底 + 细边框；浅色模式下可加柔和投影（弹出层、输入框、顶栏圆形按钮）。 */
fun Modifier.card(
    shape: Shape = RoundedCornerShape(20.dp),
    fill: Color? = null,
    border: Boolean = true,
    elevation: Dp = 0.dp,
): Modifier = composed {
    val c = LunarisTheme.colors
    var m = this
    if (elevation > 0.dp && !c.isDark) {
        m = m.shadow(elevation, shape, ambientColor = Color(0x14000000), spotColor = Color(0x24000000))
    }
    m = m.clip(shape).background(fill ?: c.surface, shape)
    if (border) m = m.border(0.5.dp, c.line, shape)
    m
}

/** 设置里的“触感反馈”开关：开启时所有可按元素点击会有轻微震动。 */
val LocalHaptics = compositionLocalOf { true }

/** 设置里的“动效”（已融合系统动画缩放开关）：减少动效时按下不再缩放，降级为柔和透明度响应。 */
val LocalReduceMotion = compositionLocalOf { false }

/**
 * 统一按压反馈：按下即缩放到 0.97（120ms 临界阻尼弹簧），松开干脆回弹；
 * 减少动效时保留 0.78 轻透明度按压反馈（避免零反馈）；支持可选长按与分级触感。
 * 注意：请始终置于 .clip() / .background() 之前，确保整个表面一起缩放。
 */
@OptIn(ExperimentalFoundationApi::class)
fun Modifier.pressable(
    enabled: Boolean = true,
    haptic: Boolean = true,
    onLongClick: (() -> Unit)? = null,
    onLongClickLabel: String? = null,
    onClick: () -> Unit,
): Modifier = composed {
    val source = remember { MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    val reduce = LocalReduceMotion.current
    val scale by animateFloatAsState(
        targetValue = if (pressed && !reduce) Motion.pressScale else 1f,
        animationSpec = Springs.press(),
        label = "pressScale",
    )
    val pressAlpha by animateFloatAsState(
        targetValue = if (pressed && reduce) 0.76f else 1f,
        animationSpec = tween(if (pressed) 60 else 140),
        label = "pressAlpha",
    )
    val h = LocalHapticFeedback.current
    val hapticsOn = LocalHaptics.current && haptic
    val clickMod = if (onLongClick != null) {
        Modifier.combinedClickable(
            interactionSource = source,
            indication = null,
            enabled = enabled,
            onLongClickLabel = onLongClickLabel,
            onLongClick = {
                if (hapticsOn) h.performHapticFeedback(HapticFeedbackType.LongPress)
                onLongClick()
            },
            onClick = {
                if (hapticsOn) h.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                onClick()
            },
        )
    } else {
        Modifier.clickable(interactionSource = source, indication = null, enabled = enabled) {
            if (hapticsOn) h.performHapticFeedback(HapticFeedbackType.TextHandleMove)
            onClick()
        }
    }
    this
        .graphicsLayer {
            scaleX = scale
            scaleY = scale
            alpha = pressAlpha
        }
        .then(clickMod)
}

/** 页面底色并拦截底层手势穿透与语义焦点泄漏（用于二级路由覆盖层）。 */
@Composable
fun Backdrop(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    Box(
        modifier
            .background(LunarisTheme.colors.bg)
            .semantics(mergeDescendants = false) { isTraversalGroup = true }
            .pointerInput(Unit) {},
        content = content,
    )
}
