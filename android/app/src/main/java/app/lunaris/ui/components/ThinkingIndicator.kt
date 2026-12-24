package app.lunaris.ui.components

import app.lunaris.i18n.tr
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.PathOperation
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import app.lunaris.ui.theme.LunarisTheme
import kotlin.math.cos
import kotlin.math.sin

private val KeplerEasing = CubicBezierEasing(0.62f, 0.04f, 0.38f, 0.96f)
private val BreathEasing = CubicBezierEasing(0.45f, 0f, 0.55f, 1f)

/**
 * Lunaris 专属「月相双星轨」思考标识（与 Web / Desktop 几何与动效同源）：
 * - 外环微光轨道：柔和逆向慢旋并微幅呼吸
 * - 中央月牙内核：暖陶土月相轻缓起伏
 * - 双星伴月：主/伴星按变速缓动沿轨流转
 * - 减少动效模式下自动降级为温和静态月牙呼吸
 */
@Composable
fun ThinkingMark(
    modifier: Modifier = Modifier,
    size: Dp = 18.dp,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val inf = rememberInfiniteTransition(label = "lunarisOrbit")

    val satAngle by inf.animateFloat(
        initialValue = 0f,
        targetValue = 360f,
        animationSpec = infiniteRepeatable(tween(1850, easing = KeplerEasing), RepeatMode.Restart),
        label = "satAngle",
    )
    val ringAngle by inf.animateFloat(
        initialValue = 0f,
        targetValue = -360f,
        animationSpec = infiniteRepeatable(tween(5400, easing = LinearEasing), RepeatMode.Restart),
        label = "ringAngle",
    )
    val breath by inf.animateFloat(
        initialValue = 0f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(
            tween(if (reduce) 1400 else 1100, easing = BreathEasing),
            RepeatMode.Reverse,
        ),
        label = "breath",
    )

    val accent = c.accent
    Canvas(modifier.size(size)) {
        val unit = this.size.minDimension / 24f
        val cx = this.size.width / 2f
        val cy = this.size.height / 2f
        val center = Offset(cx, cy)

        // 1. 外环虚线微光轨道
        val ringScale = if (reduce) 1f else (0.95f + 0.08f * breath)
        val ringAlpha = if (reduce) 0.34f else (0.30f + 0.18f * breath)
        rotate(degrees = if (reduce) 0f else ringAngle, pivot = center) {
            scale(scale = ringScale, pivot = center) {
                drawCircle(
                    color = accent.copy(alpha = ringAlpha),
                    radius = 8.7f * unit,
                    center = center,
                    style = Stroke(
                        width = 1.4f * unit,
                        cap = StrokeCap.Round,
                        pathEffect = PathEffect.dashPathEffect(
                            floatArrayOf(14f * unit, 8f * unit, 4f * unit, 8f * unit),
                            0f,
                        ),
                    ),
                )
            }
        }

        // 2. 中央月相内核（两圆布尔差构造干净弯月）
        val outerR = 5.3f * unit
        val cutR = 4.15f * unit
        val outerPath = Path().apply {
            addOval(Rect(cx - outerR, cy - outerR, cx + outerR, cy + outerR))
        }
        val cutPath = Path().apply {
            val cutCx = cx + 2.5f * unit
            val cutCy = cy - 1.8f * unit
            addOval(Rect(cutCx - cutR, cutCy - cutR, cutCx + cutR, cutCy + cutR))
        }
        val crescent = Path.combine(PathOperation.Difference, outerPath, cutPath)

        val coreAlpha = if (reduce) (0.55f + 0.45f * breath) else (0.86f + 0.14f * breath)
        val coreScale = if (reduce) 1f else (0.93f + 0.11f * breath)
        val coreTilt = if (reduce) 0f else (-7f + 14f * breath)
        rotate(degrees = coreTilt, pivot = center) {
            scale(scale = coreScale, pivot = center) {
                drawPath(path = crescent, color = accent.copy(alpha = coreAlpha))
            }
        }

        // 3. 双星沿轨滑行
        val orbitR = 8.7f * unit
        val rad1 = Math.toRadians(((if (reduce) -90f else satAngle - 90f)).toDouble())
        val rad2 = Math.toRadians(((if (reduce) 52f else satAngle + 52f)).toDouble())
        val p1 = Offset(cx + (orbitR * cos(rad1)).toFloat(), cy + (orbitR * sin(rad1)).toFloat())
        val p2 = Offset(cx + (orbitR * cos(rad2)).toFloat(), cy + (orbitR * sin(rad2)).toFloat())
        drawCircle(color = accent.copy(alpha = if (reduce) coreAlpha else 1f), radius = 2.25f * unit, center = p1)
        drawCircle(color = accent.copy(alpha = if (reduce) 0.48f * coreAlpha else 0.56f), radius = 1.4f * unit, center = p2)
    }
}

/** 伴随思考态的克制单色月光扫掠文字；非思考态或减少动效时静态渲染。 */
@Composable
fun ThinkingLabel(
    text: String,
    active: Boolean = true,
    style: TextStyle = MaterialTheme.typography.labelMedium,
    modifier: Modifier = Modifier,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    if (!active || reduce) {
        Text(text, color = c.text2, style = style, modifier = modifier)
        return
    }
    val inf = rememberInfiniteTransition(label = "thinkShimmer")
    val shift by inf.animateFloat(
        initialValue = -180f,
        targetValue = 420f,
        animationSpec = infiniteRepeatable(tween(2100, easing = FastOutSlowInEasing), RepeatMode.Restart),
        label = "shimmerX",
    )
    val brush = Brush.linearGradient(
        colors = listOf(c.text2, c.text, c.text2),
        start = Offset(shift - 120f, 0f),
        end = Offset(shift + 120f, 40f),
    )
    Text(text, style = style.copy(brush = brush), modifier = modifier)
}

/** 等待首字输出时的 Lunaris 专属组合指示器。 */
@Composable
fun ThinkingIndicator(
    label: String = tr("思考中…"),
    size: Dp = 18.dp,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier
            .padding(vertical = 4.dp)
            .semantics { contentDescription = label },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        ThinkingMark(size = size)
        ThinkingLabel(text = label, active = true)
    }
}
