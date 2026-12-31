package app.lunaris.ui.components

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import app.lunaris.ui.theme.LunarisTheme
import app.lunaris.ui.theme.Motion
import app.lunaris.ui.theme.Space

/** 主按钮：精致紧凑圆角矩形（高度 43dp、圆角 11dp、14sp Medium），对齐 Claude / Linear 精炼风格。 */
@Composable
fun PrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    loading: Boolean = false,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "primaryAlpha")
    val shape = RoundedCornerShape(11.dp)
    Box(
        modifier
            .defaultMinSize(minWidth = 108.dp)
            .height(43.dp)
            .pressable(enabled = enabled && !loading, onClick = onClick)
            .alpha(alpha)
            .clip(shape)
            .background(c.ink)
            .padding(horizontal = 18.dp)
            .semantics { role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        AnimatedContent(
            targetState = loading,
            transitionSpec = { fadeIn(tween(if (reduce) 0 else 130)) togetherWith fadeOut(tween(if (reduce) 0 else 100)) },
            label = "primaryLoad",
        ) { isLoading ->
            if (isLoading) {
                CircularProgressIndicator(Modifier.size(18.dp), color = c.onInk, strokeWidth = 2.dp)
            } else {
                Text(
                    text,
                    color = c.onInk,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                )
            }
        }
    }
}

/** 次级按钮：浅灰细边圆角矩形，支持 loading 状态。 */
@Composable
fun SecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    danger: Boolean = false,
    loading: Boolean = false,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "secondaryAlpha")
    val shape = RoundedCornerShape(11.dp)
    Box(
        modifier
            .defaultMinSize(minWidth = 108.dp)
            .height(43.dp)
            .pressable(enabled = enabled && !loading, onClick = onClick)
            .alpha(alpha)
            .clip(shape)
            .background(c.subtle)
            .padding(horizontal = 18.dp)
            .semantics { role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        AnimatedContent(
            targetState = loading,
            transitionSpec = { fadeIn(tween(if (reduce) 0 else 130)) togetherWith fadeOut(tween(if (reduce) 0 else 100)) },
            label = "secondaryLoad",
        ) { isLoading ->
            if (isLoading) {
                CircularProgressIndicator(Modifier.size(18.dp), color = if (danger) c.danger else c.text, strokeWidth = 2.dp)
            } else {
                Text(
                    text,
                    color = if (danger) c.danger else c.text,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
                )
            }
        }
    }
}

/** Claude 风格暖陶土放射星标矢量徽章（纯 Canvas 矢量，任意 DPR 锐利，不依赖位图）。 */
@Composable
fun ClaudeSparkMark(
    modifier: Modifier = Modifier,
    size: androidx.compose.ui.unit.Dp = 28.dp,
    tint: Color = LunarisTheme.colors.accent,
) {
    androidx.compose.foundation.Canvas(modifier.size(size)) {
        val cx = this.size.width / 2f
        val cy = this.size.height / 2f
        val rOuter = this.size.minDimension * 0.40f
        val rInner = this.size.minDimension * 0.14f
        val stroke = this.size.minDimension * 0.082f
        for (i in 0 until 8) {
            val angle = i * (Math.PI / 4.0)
            val cos = kotlin.math.cos(angle).toFloat()
            val sin = kotlin.math.sin(angle).toFloat()
            drawLine(
                color = tint,
                start = androidx.compose.ui.geometry.Offset(cx + cos * rInner, cy + sin * rInner),
                end = androidx.compose.ui.geometry.Offset(cx + cos * rOuter, cy + sin * rOuter),
                strokeWidth = stroke,
                cap = androidx.compose.ui.graphics.StrokeCap.Round,
            )
        }
        drawCircle(color = tint, radius = this.size.minDimension * 0.085f, center = androidx.compose.ui.geometry.Offset(cx, cy))
    }
}

/** Claude / Linear 纤细开关（42×24dp，无厚重外描边，纯白滑块带极轻投影，开启态采用深炭黑或克制陶土橙）。 */
@Composable
fun ClaudeSwitch(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val dur = if (reduce) 0 else 160
    val trackOn = if (c.isDark) c.accent else Color(0xFF141413)
    val trackOff = if (c.isDark) Color(0x2EFFFFFF) else Color(0x24141413)
    val trackColor by animateColorAsState(if (checked) trackOn else trackOff, tween(dur, easing = Motion.easeOut), label = "swTrack")
    val thumbOffset by animateFloatAsState(if (checked) 18f else 0f, tween(dur, easing = Motion.easeOut), label = "swThumb")
    val haptic = androidx.compose.ui.platform.LocalHapticFeedback.current
    val hapticsOn = LocalHaptics.current
    Box(
        modifier
            .alpha(if (enabled) 1f else 0.4f)
            .size(width = 42.dp, height = 24.dp)
            .clip(CircleShape)
            .background(trackColor)
            .clickable(enabled = enabled) {
                if (hapticsOn) haptic.performHapticFeedback(androidx.compose.ui.hapticfeedback.HapticFeedbackType.TextHandleMove)
                onCheckedChange(!checked)
            }
            .padding(2.dp)
            .semantics { role = Role.Switch },
        contentAlignment = Alignment.CenterStart,
    ) {
        Box(
            Modifier
                .padding(start = thumbOffset.dp)
                .size(20.dp)
                .clip(CircleShape)
                .background(Color.White),
        )
    }
}

/** 主色药丸（侧栏底部“新对话”）。 */
@Composable
fun AccentButton(text: String, icon: ImageVector?, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val c = LunarisTheme.colors
    Row(
        modifier
            .height(44.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .background(c.accent)
            .padding(horizontal = 20.dp)
            .semantics { role = Role.Button },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(19.dp), tint = c.onAccent)
        Text(text, color = c.onAccent, style = MaterialTheme.typography.labelLarge)
    }
}

/** 胶囊按钮（开关、选择器）。selected 时用主色淡底；pressable 在背景之前，保证整颗胶囊一起缩放。 */
@Composable
fun Pill(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    selected: Boolean = false,
    icon: ImageVector? = null,
    trailing: ImageVector? = null,
) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val dur = if (reduce) 0 else Motion.durFast
    val bg by animateColorAsState(if (selected) c.accent.copy(alpha = 0.14f) else c.subtle, tween(dur, easing = Motion.easeOut), label = "pillBg")
    val fg by animateColorAsState(if (selected) c.accent else c.text, tween(dur, easing = Motion.easeOut), label = "pillFg")
    val iconFg by animateColorAsState(if (selected) c.accent else c.text2, tween(dur, easing = Motion.easeOut), label = "pillIcon")
    Row(
        modifier
            .defaultMinSize(minHeight = 36.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .background(bg)
            .semantics { role = Role.Button }
            .padding(horizontal = 12.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(16.dp), tint = iconFg)
        Text(text, color = fg, style = MaterialTheme.typography.labelMedium, maxLines = 1)
        if (trailing != null) Icon(trailing, null, Modifier.size(15.dp), tint = if (selected) c.accent.copy(alpha = 0.78f) else c.text3)
    }
}

/** 顶栏圆形按钮：白底、细边框、轻投影（参照 ChatGPT 手机端）。 */
@Composable
fun CircleButton(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color? = null) {
    val c = LunarisTheme.colors
    Box(
        modifier
            .size(38.dp)
            .pressable(onClick = onClick)
            .card(CircleShape, elevation = 2.dp)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(19.dp), tint = tint ?: c.text)
    }
}

/** 无底的图标按钮，触控区域 48dp（Material 最小触控标准）。 */
@Composable
fun IconButton44(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color? = null, enabled: Boolean = true) {
    val c = LunarisTheme.colors
    val reduce = LocalReduceMotion.current
    val alpha by animateFloatAsState(if (enabled) 1f else 0.35f, tween(if (reduce) 0 else Motion.durFast, easing = Motion.easeOut), label = "iconAlpha")
    Box(
        modifier
            .size(44.dp)
            .pressable(enabled = enabled, onClick = onClick)
            .clip(CircleShape)
            .alpha(alpha)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(20.dp), tint = tint ?: c.text2)
    }
}

/** 消息下方的小图标按钮（复制、重新生成），轻盈精巧。 */
@Composable
fun ActionIcon(icon: ImageVector, label: String, onClick: () -> Unit) {
    Box(
        Modifier
            .size(40.dp)
            .pressable(onClick = onClick)
            .clip(CircleShape)
            .semantics { contentDescription = label; role = Role.Button },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, Modifier.size(18.dp), tint = LunarisTheme.colors.text2)
    }
}

/** 扁平输入框：白底、细边框、圆角 14。 */
@Composable
fun Field(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    password: Boolean = false,
    keyboardType: KeyboardType = KeyboardType.Text,
    singleLine: Boolean = true,
) {
    val c = LunarisTheme.colors
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        singleLine = singleLine,
        textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.text),
        cursorBrush = SolidColor(c.accent),
        visualTransformation = if (password) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = KeyboardOptions(keyboardType = if (password) KeyboardType.Password else keyboardType),
        modifier = modifier.semantics { contentDescription = placeholder },
        decorationBox = { inner ->
            Box(
                Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .card(RoundedCornerShape(10.dp))
                    .padding(horizontal = 13.dp, vertical = 10.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (value.isEmpty()) Text(placeholder, color = c.text3, style = MaterialTheme.typography.bodyMedium)
                inner()
            }
        },
    )
}

@Composable
fun SectionLabel(text: String, modifier: Modifier = Modifier) {
    Text(
        text,
        modifier.padding(start = 4.dp, end = 4.dp, top = 4.dp, bottom = 0.dp),
        color = LunarisTheme.colors.text3,
        style = MaterialTheme.typography.labelSmall.copy(fontWeight = androidx.compose.ui.text.font.FontWeight.Medium),
    )
}

/** 设置页分组：白底卡片 + 极细 1dp 描边 + 细腻分割线（圆角 14dp，Claude / Linear 紧凑质感）。 */
@Composable
fun GroupCard(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val c = LunarisTheme.colors
    Column(
        modifier
            .fillMaxWidth()
            .card(RoundedCornerShape(14.dp))
            .background(c.line),
        verticalArrangement = Arrangement.spacedBy(0.5.dp),
        content = content,
    )
}

/** 分组里的自由内容块（如输入框 + 按钮），外观与 GroupRow 一致。 */
@Composable
fun GroupBlock(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.fillMaxWidth().background(LunarisTheme.colors.surface).padding(14.dp), content = content)
}

@Composable
fun GroupRow(
    label: String,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
    subtitle: String? = null,
    value: String? = null,
    onClick: (() -> Unit)? = null,
    danger: Boolean = false,
    @Suppress("UNUSED_PARAMETER") divider: Boolean = true,
    trailing: (@Composable () -> Unit)? = null,
) {
    val c = LunarisTheme.colors
    val tint = if (danger) c.danger else c.text
    val iconTint = if (danger) c.danger else c.text2
    val src = remember { androidx.compose.foundation.interaction.MutableInteractionSource() }
    val pressed by src.collectIsPressedAsState()
    val reduce = LocalReduceMotion.current
    val haptic = androidx.compose.ui.platform.LocalHapticFeedback.current
    val hapticsOn = LocalHaptics.current
    val bg by androidx.compose.animation.animateColorAsState(
        if (pressed && onClick != null) c.subtle else c.surface,
        androidx.compose.animation.core.tween(if (reduce) 0 else if (pressed) 60 else 180, easing = app.lunaris.ui.theme.Motion.easeOut),
        label = "rowPress",
    )
    Row(
        modifier
            .fillMaxWidth()
            .background(bg)
            .then(
                if (onClick != null) Modifier.clickable(interactionSource = src, indication = null) {
                    if (hapticsOn) haptic.performHapticFeedback(androidx.compose.ui.hapticfeedback.HapticFeedbackType.TextHandleMove)
                    onClick()
                } else Modifier
            )
            .defaultMinSize(minHeight = 49.dp)
            .padding(horizontal = 14.dp, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (icon != null) Icon(icon, null, Modifier.size(18.dp), tint = iconTint)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(label, color = tint, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = androidx.compose.ui.text.font.FontWeight.Medium), maxLines = 2)
            if (subtitle != null) Text(subtitle, color = c.text3, style = MaterialTheme.typography.labelSmall, maxLines = 2)
        }
        if (value != null) Text(
            value, Modifier.widthIn(max = 180.dp), color = c.text2,
            style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "tnum"),
            maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis, textAlign = androidx.compose.ui.text.style.TextAlign.End,
        )
        trailing?.invoke()
    }
}
